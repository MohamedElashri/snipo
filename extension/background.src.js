import { SnipoClient } from '@snipo/api-client';

chrome.runtime.onInstalled.addListener(() => {
    chrome.contextMenus.create({
        id: "save-to-snipo",
        title: "Save to Snipo",
        contexts: ["selection"]
    });
});

chrome.contextMenus.onClicked.addListener(async (info, tab) => {
    if (info.menuItemId === "save-to-snipo" && info.selectionText) {
        try {
            // Content scripts are already present on supported pages. Reinjecting
            // the script redeclares its globals and breaks interactive saves.
            await chrome.tabs.sendMessage(tab.id, {
                action: "contextMenuSave", code: info.selectionText, title: tab.title
            });
        } catch (error) {
            try {
                // Firefox already grants scripting access. Use it only when the
                // page has no receiver; never reinject an existing content script.
                if (!chrome.scripting) throw error;
                await chrome.scripting.insertCSS({ target: { tabId: tab.id }, files: ["styles.css"] });
                await chrome.scripting.executeScript({ target: { tabId: tab.id }, files: ["content.js"] });
                await chrome.tabs.sendMessage(tab.id, {
                    action: "contextMenuSave", code: info.selectionText, title: tab.title
                });
            } catch (injectionError) {
                console.warn("Could not open the save dialog.", injectionError);
                const { interactiveMode } = await chrome.storage.sync.get(['interactiveMode']);
                if (interactiveMode) {
                    await openSaveDialog({ code: info.selectionText, language: 'plaintext', title: Array.from(tab.title || '').slice(0, 200).join('') }, tab);
                } else {
                    await saveSnippet(info.selectionText, tab, "plaintext", tab.title);
                }
            }
        }
    }
});

// Pending drafts stay in trusted, browser-session storage, never website DOM or sync.
const draftPrefix = 'snipoSaveDraft:';
const savePage = () => chrome.runtime.getURL('save/save.html');
const extensionPage = sender => sender.id === chrome.runtime.id && sender.url?.startsWith(chrome.runtime.getURL(''));
let openingDialog = Promise.resolve();

function openSaveDialog(data, tab) {
    // Serialize opens so repeated user clicks cannot create duplicate windows.
    const opened = openingDialog.then(async () => {
        const records = await chrome.storage.session.get(null);
        for (const [key, record] of Object.entries(records)) {
            if (!key.startsWith(draftPrefix) || record.tab.id !== tab.id) continue;
            try {
                if (record.dialogTabId !== undefined) {
                    await chrome.tabs.update(record.dialogTabId, { active: true });
                } else {
                    await chrome.windows.update(record.windowId, { focused: true });
                }
                return;
            } catch (_) { await chrome.storage.session.remove(key); }
        }
        const id = crypto.randomUUID();
        const key = draftPrefix + id;
        const url = savePage() + '?draft=' + id;
        const record = { url, tab, data: { ...data, sourceURL: sanitizeSourceURL(tab.url) || 'unknown', pageTitle: tab.title || '' } };
        await chrome.storage.session.set({ [key]: record });
        try {
            try {
                if (!chrome.windows?.create) throw new Error('Popup windows unavailable');
                const popup = await chrome.windows.create({ url, type: 'popup', width: 560, height: 720 });
                record.windowId = popup.id;
            } catch (_) {
                // Mobile browsers may only support tabs. Keep the same origin boundary.
                const dialogTab = await chrome.tabs.create({ url });
                record.dialogTabId = dialogTab.id;
            }
            await chrome.storage.session.set({ [key]: record });
        } catch (error) {
            await chrome.storage.session.remove(key);
            throw error;
        }
    });
    openingDialog = opened.catch(() => {});
    return opened;
}

async function getSaveDraft(request, sender) {
    if (!extensionPage(sender) || typeof request.draftId !== 'string') throw new Error('Save window required');
    const key = draftPrefix + request.draftId;
    const { [key]: record } = await chrome.storage.session.get(key);
    if (!record || sender.url !== record.url) throw new Error('Save window expired');
    return record;
}

async function removeSaveDrafts(matches) {
    // A close event can arrive before create() returns the new window/tab ID.
    // Wait for that ID to be persisted so cleanup cannot leave an orphan draft.
    await openingDialog;
    const records = await chrome.storage.session.get(null);
    for (const [key, record] of Object.entries(records)) {
        if (key.startsWith(draftPrefix) && matches(record)) {
            await chrome.storage.session.remove(key);
            chrome.tabs.sendMessage(record.tab.id, { action: 'saveDialogClosed' }).catch(() => {});
        }
    }
}
chrome.windows?.onRemoved.addListener(windowId => removeSaveDrafts(record => record.windowId === windowId));
chrome.tabs.onRemoved?.addListener(tabId => removeSaveDrafts(record => record.dialogTabId === tabId));

chrome.runtime.onMessage.addListener((request, sender, sendResponse) => {
    if (request.action === 'getConfigurationStatus') {
        if (sender.id !== chrome.runtime.id) return;
        chrome.storage.sync.get(['instanceUrl', 'apiKey'])
            .then(config => sendResponse({ configured: Boolean(config.instanceUrl?.trim() && config.apiKey?.trim()) }))
            .catch(() => sendResponse({ configured: false }));
        return true;
    }
    if (request.action === 'openSaveDialog') {
        if (sender.id !== chrome.runtime.id || !sender.tab) return;
        openSaveDialog({ code: request.code, language: request.language, title: request.title }, sender.tab)
            .then(() => sendResponse({ success: true }))
            .catch(() => sendResponse({ success: false, error: 'Unable to open save window' }));
        return true;
    }
    const draftActions = ['getSaveDraft', 'saveDraftSnippet', 'listDraftNoteTargets', 'appendDraftToNote',
        'listCaptureTemplates', 'getCaptureTemplate',
        'renderCaptureTemplate', 'saveCaptureTemplate'];
    if (draftActions.includes(request.action)) {
        getSaveDraft(request, sender).then(async record => {
            switch (request.action) {
            case 'getSaveDraft':
                return record.data;
            case 'listDraftNoteTargets':
                return withClient(client => client.getNoteTargets(request.query, request.page, request.kind));
            case 'appendDraftToNote': {
                const language = ['markdown', 'plaintext'].includes(request.language) ? request.language : undefined;
                const requestID = language && request.draftId + ':' + (request.fileId || 0);
                return withClient(client => client.appendNote(request.snippetId, formatNoteCapture(record.data, language),
                    request.fileId, language, requestID));
            }
            case 'saveDraftSnippet':
                if (request.kind === 'note') {
                    const format = request.language === 'plaintext' ? 'plaintext' : 'markdown';
                    const capture = {
                        ...record.data,
                        code: request.noteText ?? record.data.code,
                        sourceURL: request.includeSource === false ? undefined : record.data.sourceURL,
                    };
                    return withClient(client => client.createSnippet({
                        kind: 'note', title: request.title || 'Captured note', language: format,
                        content: formatNoteCapture(capture, format), folder_id: request.folder_id ? Number(request.folder_id) : undefined,
                        tags: request.tags, is_public: false,
                    }));
                }
                await saveSnippet(record.data.code, record.tab, request.language, request.title,
                    request.folder_id, request.tags, request.description, request.filename, sendResponse);
                return;
            case 'listCaptureTemplates':
                return withClient(client => client.listTemplates());
            case 'getCaptureTemplate':
                return withClient(client => client.getTemplate(request.id, request.revision));
            case 'renderCaptureTemplate':
                return withClient(client => client.renderTemplate(request.id, request.revision, request.values));
            case 'saveCaptureTemplate': {
                const data = await withClient(client => client.createSnippet({ ...request.snippet, is_public: false }));
                notifyTab(record.tab.id, { success: true });
                return data;
            }
            }
        }).then(data => {
            if (request.action !== 'saveDraftSnippet' || request.kind === 'note') sendResponse({ success: true, data });
        }).catch(error => {
            const detail = error.response?.data?.error;
            const message = detail?.details?.map(field => field.message).join(' · ') || detail?.message || error.message;
            sendResponse({ success: false, error: message });
        });
        return true;
    }
    if (['fetchTags', 'fetchFolders', 'createTag', 'createFolder'].includes(request.action) && !extensionPage(sender)) {
        sendResponse({ success: false, error: 'Extension page required' });
        return;
    }
    if (request.action === "saveSnippet") {
        saveSnippet(request.code, sender.tab, request.language, request.title, request.folder_id, request.tags, request.description, request.filename, sendResponse);
        return true;
    }
    if (request.action === "fetchTags") {
        withClient(client => client.getTags())
            .then(data => sendResponse({ success: true, data }))
            .catch(err => sendResponse({ success: false, error: err.message }));
        return true;
    }
    if (request.action === "fetchFolders") {
        withClient(client => client.getFolders())
            .then(data => sendResponse({ success: true, data }))
            .catch(err => sendResponse({ success: false, error: err.message }));
        return true;
    }
    if (request.action === "createTag") {
        withClient(client => client.client.post("/api/v1/tags", { name: request.name }))
            .then(response => sendResponse({ success: true, data: response.data.data || response.data }))
            .catch(err => sendResponse({ success: false, error: err.message }));
        return true;
    }
    if (request.action === "createFolder") {
        withClient(client => client.client.post("/api/v1/folders", { name: request.name }))
            .then(response => sendResponse({ success: true, data: response.data.data || response.data }))
            .catch(err => sendResponse({ success: false, error: err.message }));
        return true;
    }
});

async function getClient() {
    const config = await chrome.storage.sync.get(['instanceUrl', 'apiKey']);
    const instanceUrl = config.instanceUrl?.trim();
    const apiKey = config.apiKey?.trim();
    if (!instanceUrl || !apiKey) {
        throw new Error("Configuration missing");
    }
    return new SnipoClient({
        baseURL: instanceUrl,
        token: apiKey
    });
}

async function withClient(action) {
    try {
        const client = await getClient();
        return await action(client);
    } catch (e) {
        let msg = e.message;
        if (e.response && e.response.data && e.response.data.error) {
            msg = e.response.data.error.message || msg;
        }
        throw new Error(msg);
    }
}

function sanitizeSourceURL(rawURL) {
    let source;
    try { source = new URL(rawURL); } catch { return ''; }
    if (!['http:', 'https:'].includes(source.protocol)) return '';
    source.username = '';
    source.password = '';
    return source.href;
}

function formatNoteCapture({ code, language, sourceURL }, format = 'markdown') {
    if (typeof code !== 'string' || !code.trim()) throw new Error('Capture text cannot be empty');
    let capture = code;
    if (format === 'markdown' && language !== 'plaintext' && /^[a-z0-9+-]+$/i.test(language || '')) {
        const runs = code.match(/~+/g) || [];
        const length = runs.reduce((longest, run) => Math.max(longest, run.length + 1), 3);
        const fence = '~'.repeat(length);
        capture = fence + language + '\n' + code + (code.endsWith('\n') ? '' : '\n') + fence;
    }
    const safeSource = sanitizeSourceURL(sourceURL);
    if (!safeSource) return capture;
    const link = safeSource.replaceAll('<', '%3C').replaceAll('>', '%3E');
    return capture + (format === 'markdown' ? '\n\n[Source](<' + link + '>)' : '\n\nSource: ' + link);
}

function getDefaultFilename(language) {
    const extMap = {
        'cuda': 'cu', 'tex': 'tex', 'bibtex': 'bib',
            'plaintext': 'txt', 'javascript': 'js', 'typescript': 'ts', 'python': 'py',
        'go': 'go', 'rust': 'rs', 'java': 'java', 'c': 'c', 'cpp': 'cpp',
        'csharp': 'cs', 'php': 'php', 'ruby': 'rb', 'swift': 'swift',
        'kotlin': 'kt', 'scala': 'scala', 'html': 'html', 'css': 'css',
        'scss': 'scss', 'json': 'json', 'yaml': 'yaml', 'xml': 'xml',
        'markdown': 'md', 'sql': 'sql', 'bash': 'sh', 'shell': 'sh',
        'powershell': 'ps1', 'dockerfile': 'dockerfile'
    };
    const ext = extMap[language] || 'txt';
    const timestamp = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19);
    return `snippet_${timestamp}.${ext}`;
}

async function saveSnippet(code, tab, language = "plaintext", title = null, folder_id = null, tags = [], description = null, filename = null, sendResponse = null) {
    try {
        const client = await getClient();

        const safeUrl = tab && tab.url ? sanitizeSourceURL(tab.url) : '';
        const urlStr = safeUrl || "unknown";
        let hostStr = "unknown";
        try { if (safeUrl) hostStr = new URL(safeUrl).hostname; } catch(e) {}

        const finalTitle = title || `Snippet from ${hostStr}`;
        const finalDesc = description ?? `Saved from ${urlStr}`;
        const finalFilename = filename || getDefaultFilename(language);

        const payload = {
            title: finalTitle,
            description: finalDesc,
            is_public: false,
            tags: tags,
            files: [
                {
                    filename: finalFilename,
                    content: code,
                    language: language
                }
            ]
        };

        if (folder_id) {
            payload.folder_id = parseInt(folder_id);
        }

        const data = await client.createSnippet(payload);
        if (sendResponse) sendResponse({ success: true, data });
        if (tab && tab.id) notifyTab(tab.id, { success: true });
    } catch (error) {
        let msg = error.message;
        if (error.response && error.response.data && error.response.data.error) {
            msg = error.response.data.error.message || msg;
        }
        console.error("Snipo Error:", error);
        if (sendResponse) sendResponse({ success: false, error: msg });
        if (tab && tab.id) notifyTab(tab.id, { success: false, error: msg });
    }
}

function notifyTab(tabId, message) {
    chrome.tabs.sendMessage(tabId, { action: "showToast", ...message }).catch(err => {
        console.warn("Could not notify tab:", err);
    });
}
