import * as vscode from 'vscode';
import { api, Snippet, PickerSnippet, NoteConflictError, configuredServerURL } from './api';

const ALLOWED_LANGUAGES = [
    "tex", "bibtex", "cuda", "plaintext", "javascript", "typescript", "python", "go", "rust", "java", "c", "cpp", "csharp",
    "php", "ruby", "swift", "kotlin", "scala", "html", "css", "scss", "json", "yaml", "xml", 
    "markdown", "sql", "bash", "shell", "powershell", "dockerfile", "nginx", "toml", "ini", 
    "makefile", "lua", "perl", "r", "haskell", "elixir", "clojure", "graphql", "protobuf", "terraform"
].sort();

function detectLanguage(vscodeLang: string): string {
    const lang = vscodeLang.toLowerCase();
    
    if (ALLOWED_LANGUAGES.includes(lang)) {
        return lang;
    }

    const mappings: Record<string, string> = {
        'latex': 'tex',
        'jsonc': 'json',
        'typescriptreact': 'typescript',
        'javascriptreact': 'javascript',
        'vue': 'html',
        'svelte': 'html',
        'less': 'css',
        'stylus': 'css',
        'yml': 'yaml',
        'sh': 'shell',
        'zsh': 'shell',
        'bat': 'powershell',
        'cmd': 'powershell',
        'jsx': 'javascript',
        'tsx': 'typescript',
        'tf': 'terraform'
    };

    return mappings[lang] || 'plaintext';
}

type SnippetPickerItem = vscode.QuickPickItem & { snippet?: PickerSnippet; nextPage?: number };

function pickerDetail(snippet: PickerSnippet, query: string): string {
    if (!query) return snippet.description;
    const terms = query.toLowerCase().split(/\s+/);
    const matchingFile = snippet.files?.find(file => terms.every(term => file.filename.toLowerCase().includes(term)));
    const filename = matchingFile?.filename ?? snippet.preview_filename;
    const preview = filename === snippet.preview_filename ? snippet.preview?.split(/\r?\n/, 1)[0]?.trim() : undefined;
    return [filename, preview].filter(Boolean).join(' - ') || snippet.description;
}

async function showDynamicSnippetPicker(placeHolder: string, kind?: 'note'): Promise<PickerSnippet | undefined> {
    return new Promise((resolve) => {
        let searchTimeout: NodeJS.Timeout | undefined;
        let searchAbortController: AbortController | undefined;
        let generation = 0;
        let disposed = false;
        let query = '';
        let shown: SnippetPickerItem[] = [];
        const quickPick = vscode.window.createQuickPick<SnippetPickerItem>();
        quickPick.placeholder = placeHolder;
        quickPick.matchOnDescription = true;
        quickPick.matchOnDetail = true;

        const icon = kind === 'note' ? 'note' : 'code';

        const loadPage = async (term: string, page: number, request: number) => {
            const controller = new AbortController();
            searchAbortController = controller;
            quickPick.busy = true;
            try {
                const result = term ? await api.searchSnippets(term, page, controller.signal, kind) : {
                    items: await api.getSnippets('', undefined, undefined, undefined, kind, controller.signal), hasMore: false,
                };
                if (!result || disposed || request !== generation) return;

                const existing = new Set(shown.map(item => item.snippet?.id));
                shown = shown.concat(result.items.filter(snippet => !existing.has(snippet.id)).map(snippet => ({
                    label: `$(${icon}) ${snippet.title}`,
                    description: snippet.language,
                    detail: pickerDetail(snippet, term),
                    alwaysShow: Boolean(term),
                    snippet,
                })));
                quickPick.items = result.hasMore
                    ? [...shown, { label: 'Load More Matches', alwaysShow: true, nextPage: page + 1 }]
                    : shown;
            } catch (error) {
                if (!disposed && request === generation) console.error('Failed to load snippets', error);
            } finally {
                if (!disposed && request === generation) quickPick.busy = false;
            }
        };

        quickPick.onDidChangeValue(value => {
            const request = ++generation;
            if (searchTimeout) clearTimeout(searchTimeout);
            searchAbortController?.abort();
            query = value.trim();
            shown = [];
            quickPick.items = [];
            quickPick.busy = true;
            searchTimeout = setTimeout(() => { void loadPage(query, 1, request); }, 300);
        });

        quickPick.onDidAccept(() => {
            if (quickPick.busy || disposed) return;
            const selected = quickPick.selectedItems[0];
            if (selected?.nextPage) {
                void loadPage(query, selected.nextPage, generation);
                return;
            }
            if (!selected?.snippet) return;
            resolve(selected.snippet);
            quickPick.hide();
        });

        quickPick.onDidHide(() => {
            disposed = true;
            generation++;
            if (searchTimeout) clearTimeout(searchTimeout);
            searchAbortController?.abort();
            resolve(undefined);
            quickPick.dispose();
        });

        void loadPage('', 1, generation);
        quickPick.show();
    });
}

async function selectSavedFile(snippet: Snippet, placeHolder: string): Promise<{ id?: number; language: string; content: string } | undefined> {
    const files = snippet.kind === 'note' ? [] : snippet.files ?? [];
    if (files.length === 0) return { content: snippet.content, language: snippet.language };
    if (files.length === 1) return files[0];

    const choice = await vscode.window.showQuickPick(files.map(file => ({
        label: file.filename, description: file.language, file,
    })), { placeHolder });
    return choice?.file;
}

async function insertSavedSnippet(snippet: Snippet, editor: vscode.TextEditor, server: string, selection?: vscode.Selection) {
    if (server !== configuredServerURL()) return;
    const current = await api.getSnippet(snippet.id, { offlineFallback: snippet });
    if (!current || current.deleted_at) {
        vscode.window.showErrorMessage('Could not load the snippet.');
        return;
    }
    const file = await selectSavedFile(current, 'Choose a saved file to insert');
    if (file && editor === vscode.window.activeTextEditor && server === configuredServerURL()) {
        await editor.insertSnippet(new vscode.SnippetString().appendText(file.content || ''), selection);
    }
}

export async function insertSnippetFromTree(arg?: Snippet | { snippet: Snippet }) {
    const snippet = arg && ('snippet' in arg ? arg.snippet : arg);
    const editor = vscode.window.activeTextEditor;
    if (snippet && snippet.kind !== 'note' && editor) {
        await insertSavedSnippet(snippet, editor, configuredServerURL());
    }
}

export async function searchAndInsertSnippet() {
    if (!(await api.isConfigured())) {
        vscode.window.showErrorMessage('Snipo is not configured. Please set apiUrl and apiToken in settings.');
        return;
    }

    const server = configuredServerURL();
    const snippet = await showDynamicSnippetPicker('Search and select a snippet to insert');
    const editor = vscode.window.activeTextEditor;
    if (snippet && editor) await insertSavedSnippet(snippet, editor, server);
}

export async function saveSelectedSnippet(document?: vscode.TextDocument, symbol?: { range: vscode.Range; version: number }) {
    if (!(await api.isConfigured())) {
        vscode.window.showErrorMessage('Snipo is not configured. Please set apiUrl and apiToken in settings.');
        return;
    }
    const symbolIsCurrent = () => document && !document.isClosed && document.version === symbol?.version;
    if (symbol && (!document || !symbolIsCurrent() || !(symbol.range instanceof vscode.Range) ||
        symbol.range.isEmpty || !symbol.range.isEqual(document.validateRange(symbol.range)))) {
        vscode.window.showWarningMessage('Choose Save Symbol to Snipo again from the current file.');
        return;
    }

    const editor = vscode.window.activeTextEditor;
    const sourceDocument = document || editor?.document;
    if (!sourceDocument) {
        vscode.window.showWarningMessage('No active editor to save snippet from.');
        return;
    }

    // CodeLens supplies its source document, while the palette uses the selection.
    let text = document ? document.getText(symbol?.range) : sourceDocument.getText(editor!.selection);

    if (symbol && !text.trim()) {
        vscode.window.showWarningMessage('The symbol is empty.');
        return;
    }
    if (!text) {
        // Fallback to entire document if no text is selected
        text = sourceDocument.getText();
        if (!text) {
            vscode.window.showWarningMessage('The current file is empty. Please select or write some code to save.');
            return;
        }
    }

    const titleInput = await vscode.window.showInputBox({ prompt: 'Enter snippet title' });
    const title = titleInput?.trim();
    if (!title) return; // User cancelled or empty

    const descInput = await vscode.window.showInputBox({ prompt: 'Enter snippet description (optional)' });
    if (descInput === undefined) return;
    const description = descInput.trim();
    
    const detected = detectLanguage(sourceDocument.languageId);
    
    const languageItems: vscode.QuickPickItem[] = ALLOWED_LANGUAGES.map(l => ({
        label: l,
        description: l === detected ? '(detected)' : undefined
    }));
    
    // Sort so detected is at the top
    languageItems.sort((a, b) => {
        if (a.label === detected) return -1;
        if (b.label === detected) return 1;
        return 0;
    });

    const languageSelection = await vscode.window.showQuickPick(languageItems, {
        placeHolder: 'Select snippet language',
        matchOnDescription: true
    });

    if (!languageSelection) return;
    if (symbol && !symbolIsCurrent()) {
        vscode.window.showWarningMessage('The file changed while saving. Choose Save Symbol to Snipo again.');
        return;
    }
    const language = languageSelection.label;

    await api.createSnippet({
        title,
        description,
        content: text,
        language,
        is_public: false
    });
}

export async function replaceWithTemplate() {
    if (!(await api.isConfigured())) {
        vscode.window.showErrorMessage('Snipo is not configured. Please set apiUrl and apiToken in settings.');
        return;
    }
    const editor = vscode.window.activeTextEditor;
    if (!editor) {
        vscode.window.showWarningMessage('No active editor to replace text in.');
        return;
    }

    const server = configuredServerURL();
    const snippet = await showDynamicSnippetPicker('Select a template to replace selection');
    if (!snippet) return;
    if (editor !== vscode.window.activeTextEditor) {
        vscode.window.showWarningMessage('Editor was closed or changed. Cannot replace text.');
        return;
    }
    await insertSavedSnippet(snippet, editor, server, editor.selection);
}

export async function openInSnipo(arg?: any) {
    if (!(await api.isConfigured())) {
        vscode.window.showErrorMessage('Snipo is not configured. Please set apiUrl and apiToken in settings.');
        return;
    }
    
    let snippetId: string | undefined;
    
    // Check if called from Tree View context menu
    if (arg && arg.snippet && typeof arg.snippet.id === 'string') {
        snippetId = arg.snippet.id;
    } else if (typeof arg === 'string') {
        snippetId = arg;
    }

    if (!snippetId) {
        const snippet = await showDynamicSnippetPicker('Select a snippet to open in Snipo');
        if (snippet) {
            snippetId = snippet.id;
        } else {
            return;
        }
    }

    if (snippetId) {
        const apiUrlString = configuredServerURL();
        try {
            const url = new URL(apiUrlString);
            if (url.protocol !== 'http:' && url.protocol !== 'https:') {
                vscode.window.showErrorMessage('Invalid Snipo URL protocol in settings. Must be http or https.');
                return;
            }
            url.searchParams.set('snippet', snippetId);
            vscode.env.openExternal(vscode.Uri.parse(url.toString()));
        } catch (e) {
            vscode.window.showErrorMessage('Invalid Snipo URL in settings.');
        }
    }
}

export async function updateSnippet() {
    if (!(await api.isConfigured())) {
        vscode.window.showErrorMessage('Snipo is not configured. Please set apiUrl and apiToken in settings.');
        return;
    }
    const editor = vscode.window.activeTextEditor;
    if (!editor) {
        vscode.window.showWarningMessage('No active editor.');
        return;
    }

    const selection = editor.selection;
    let text = editor.document.getText(selection);
    if (!text) {
        // Fallback to entire document if no text is selected
        text = editor.document.getText();
        if (!text) {
            vscode.window.showWarningMessage('The current file is empty. Nothing to update.');
            return;
        }
    }

    const server = configuredServerURL();
    const snippet = await showDynamicSnippetPicker('Select a snippet to update with selected text');
    if (snippet) {
        if (server !== configuredServerURL()) return;
        const selectedSnippet = await api.getSnippet(snippet.id, { offlineFallback: false });
        if (!selectedSnippet || selectedSnippet.deleted_at) {
            vscode.window.showErrorMessage('Could not load the snippet.');
            return;
        }
        const file = await selectSavedFile(selectedSnippet, 'Choose a saved file to update');
        if (!file) return;

        const detected = detectLanguage(editor.document.languageId);
        const languageItems: vscode.QuickPickItem[] = ALLOWED_LANGUAGES.map(l => ({
            label: l,
            description: l === detected ? '(detected)' : undefined
        }));
        
        // Sort so detected is at the top
        languageItems.sort((a, b) => {
            if (a.label === detected) return -1;
            if (b.label === detected) return 1;
            return 0;
        });

        const languageSelection = await vscode.window.showQuickPick(languageItems, {
            placeHolder: 'Select snippet language',
            matchOnDescription: true
        });

        if (!languageSelection) return;
        const finalLanguage = languageSelection.label;

        await vscode.window.withProgress({
            location: vscode.ProgressLocation.Notification,
            title: "Updating Snipo snippet...",
            cancellable: false
        }, async () => {
            // PUT replaces metadata, so use the latest complete snippet rather than
            // the picker snapshot and preserve fields this command does not edit.
            const current = await api.getSnippet(snippet.id, { offlineFallback: false });
            if (server !== configuredServerURL()) return;
            if (!current || current.deleted_at) {
                vscode.window.showErrorMessage('Could not load the snippet.');
                return;
            }
            const files = current.files ?? [];
            if (current.kind !== selectedSnippet.kind || (current.kind !== 'note' &&
                (file.id === undefined ? files.length > 0 : !files.some(item => item.id === file.id)))) {
                vscode.window.showWarningMessage('The saved snippet changed. Choose the file again to update it.');
                return;
            }
            const replaceBody = file.id === undefined || file.id === files[0]?.id;
            await api.updateSnippet(snippet.id, {
                title: current.title,
                description: current.description,
                is_public: current.is_public,
                is_archived: current.is_archived,
                expires_at: current.expires_at,
                folder_id: current.folders?.[0]?.id ?? current.folder_id,
                content: replaceBody ? text : current.content,
                language: replaceBody ? finalLanguage : current.language,
                files: current.files?.map(({ id, filename, content, language }) => ({
                    id, filename,
                    content: id === file.id ? text : content,
                    language: id === file.id ? finalLanguage : language,
                }))
            });
        });
    }
}

export async function deleteSnippetCommand(arg?: any) {
    if (!(await api.isConfigured())) {
        vscode.window.showErrorMessage('Snipo is not configured. Please set apiUrl and apiToken in settings.');
        return;
    }
    
    let snippet: Snippet | undefined;
    
    // Check if called from Tree View context menu
    if (arg && arg.snippet) {
        snippet = arg.snippet;
    } else if (arg && typeof arg.title === 'string') {
        snippet = arg;
    }

    if (!snippet) {
        snippet = await showDynamicSnippetPicker('Select a snippet to delete');
    }

    if (!snippet) return;

    const confirm = await vscode.window.showWarningMessage(
        `Are you sure you want to delete "${snippet.title}"?`,
        { modal: true },
        'Delete'
    );

    if (confirm === 'Delete') {
        const success = await api.deleteSnippet(snippet.id);
        if (success) {
            await vscode.commands.executeCommand('snipo.refreshTree');
        }
    }
}

export async function openInVSCode(arg?: any) {
    if (!(await api.isConfigured())) {
        vscode.window.showErrorMessage('Snipo is not configured. Please set apiUrl and apiToken in settings.');
        return;
    }
    
    const server = configuredServerURL();
    let snippet: Snippet | undefined;
    
    if (arg && arg.snippet) {
        snippet = arg.snippet;
    } else if (arg && typeof arg.title === 'string') {
        snippet = arg;
    }

    if (!snippet) {
        snippet = await showDynamicSnippetPicker('Select a snippet to open');
    }

    if (!snippet || server !== configuredServerURL()) return;
    const current = await api.getSnippet(snippet.id, { offlineFallback: snippet });
    if (!current || current.deleted_at) {
        vscode.window.showErrorMessage('Could not load the snippet.');
        return;
    }
    const file = await selectSavedFile(current, 'Choose a saved file to open');
    if (!file || server !== configuredServerURL()) return;
    const language = ['bash', 'shell'].includes(file.language) ? 'shellscript' : file.language || 'plaintext';
    const doc = await vscode.workspace.openTextDocument({ language, content: file.content || '' });
    if (current.kind === 'note') {
        noteDocuments.set(doc.uri.toString(), { note: current, server, saving: false });
    }
    await vscode.window.showTextDocument(doc);
}


interface NoteDocument {
    note?: Snippet;
    server: string;
    saving: boolean;
}

const noteDocuments = new Map<string, NoteDocument>();

export async function newNote() {
    if (!(await api.isConfigured())) {
        vscode.window.showErrorMessage('Configure Snipo to create a note.');
        return;
    }
    const server = configuredServerURL();
    const format = await vscode.window.showQuickPick([
        { label: 'Markdown', language: 'markdown' },
        { label: 'Plain text', language: 'plaintext' },
    ], { placeHolder: 'Choose a note format' });
    if (!format) return;
    const doc = await vscode.workspace.openTextDocument({ language: format.language, content: '' });
    noteDocuments.set(doc.uri.toString(), { server, saving: false });
    await vscode.window.showTextDocument(doc);
}

export async function previewOpenNote() {
    const doc = vscode.window.activeTextEditor?.document;
    if (!doc || !noteDocuments.has(doc.uri.toString()) || doc.languageId !== 'markdown') {
        vscode.window.showInformationMessage('Open a Markdown note to preview it.');
        return;
    }
    await vscode.commands.executeCommand('markdown.showPreviewToSide', doc.uri);
}

export async function browseNotes() {
    if (!(await api.isConfigured())) {
        vscode.window.showErrorMessage('Configure Snipo to browse notes.');
        return;
    }
    const server = configuredServerURL();
    const note = await showDynamicSnippetPicker('Search Snipo notes', 'note');
    if (note && server === configuredServerURL()) await openInVSCode(note);
}

export function forgetNoteDocument(document: vscode.TextDocument) {
    noteDocuments.delete(document.uri.toString());
}

async function reviewNoteConflict(doc: vscode.TextDocument, entry: NoteDocument, note: Snippet) {
    const stillOpen = () => noteDocuments.get(doc.uri.toString()) === entry && entry.server === configuredServerURL();
    const compare = 'Compare with Server';
    const action = await vscode.window.showWarningMessage('This note changed on the server. Your draft is still open.', compare);
    if (action !== compare || !stillOpen()) return;

    const latest = await api.getSnippet(note.id, { offlineFallback: false });
    if (!stillOpen()) return;
    if (!latest || latest.deleted_at || latest.kind !== 'note') {
        vscode.window.showWarningMessage('There is no current note to review. Your draft is still open.');
        return;
    }

    const remote = await vscode.workspace.openTextDocument({ content: latest.content, language: latest.language });
    await vscode.commands.executeCommand('vscode.diff', remote.uri, doc.uri, 'Snipo Note - Server and Draft');
    const useRevision = 'Use Reviewed Revision';
    const choice = await vscode.window.showWarningMessage(
        'Review the comparison and merge changes into your draft. Using this revision keeps the current server settings.',
        useRevision,
    );
    if (choice !== useRevision || !stillOpen()) return;

    if (latest.language !== note.language && latest.language !== doc.languageId) {
        const updated = await vscode.languages.setTextDocumentLanguage(doc, latest.language);
        if (updated.isClosed || entry.server !== configuredServerURL()) return;
        // VS Code closes and reopens the document when its language changes.
        noteDocuments.set(updated.uri.toString(), entry);
    }
    entry.note = latest;
    vscode.window.showInformationMessage('Reviewed revision selected. Save Note when your draft is ready.');
}

export async function saveOpenNote() {
    const doc = vscode.window.activeTextEditor?.document;
    const entry = doc && noteDocuments.get(doc.uri.toString());
    if (!doc || !entry || entry.server !== configuredServerURL()) {
        vscode.window.showErrorMessage('Open a note from the current Snipo server to save it here.');
        return;
    }
    if (entry.saving) return;
    const { note } = entry;
    const content = doc.getText();
    const language = doc.languageId;
    if (language !== 'markdown' && language !== 'plaintext') {
        vscode.window.showErrorMessage('Choose Markdown or Plain Text for this note.');
        return;
    }
    entry.saving = true;
    try {
        if (!note) {
            const firstLine = content.split(/\r?\n/).map(line => language === 'markdown' ? line.trim().replace(/^#{1,6}\s+/, '') : line.trim()).find(Boolean) || '';
            const title = await vscode.window.showInputBox({
                prompt: 'Title for the new note',
                value: [...firstLine].slice(0, 200).join(''),
                validateInput: value => !value.trim() || [...value.trim()].length > 200 ? 'Enter a title up to 200 characters.' : undefined,
            });
            if (!title?.trim() || entry.server !== configuredServerURL()) return;
            const created = await api.createSnippet({ kind: 'note', title: title.trim(), content, language, is_public: false });
            if (created) entry.note = created;
            return;
        }
        const saved = await api.updateSnippet(note.id, {
            kind: 'note', revision: note.revision, title: note.title, description: note.description,
            content, language, is_public: note.is_public, is_archived: note.is_archived, expires_at: note.expires_at,
            folder_id: note.folders?.[0]?.id, tags: note.tags?.map(tag => tag.name),
        });
        if (saved) entry.note = saved;
    } catch (error) {
        if (!(error instanceof NoteConflictError) || !note) throw error;
        await reviewNoteConflict(doc, entry, note);
    } finally {
        entry.saving = false;
    }
}
