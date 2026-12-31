import * as assert from 'assert';
import * as vscode from 'vscode';
import * as sinon from 'sinon';
import { useTemplate } from '../templates';
import { searchAndInsertSnippet, insertSnippetFromTree, saveSelectedSnippet, updateSnippet, openInSnipo, openInVSCode, newNote, previewOpenNote, saveOpenNote, forgetNoteDocument } from '../commands';
import { api, NoteConflictError, PickerSnippet, Snippet } from '../api';
import { SnipoCodeLensProvider } from '../providers';

suite('Commands Test Suite', () => {
    let showQuickPickStub: sinon.SinonStub;
    let showInputBoxStub: sinon.SinonStub;
    let insertSnippetStub: sinon.SinonStub;
    let isConfiguredStub: sinon.SinonStub;

    const savedBundle: Snippet = {
        id: 'bundle', title: 'Compose bundle', description: '', content: 'services: {}', language: 'yaml',
        is_public: false, is_favorite: false,
        files: [
            { id: 1, filename: 'compose.yaml', content: 'services: {}', language: 'yaml' },
            { id: 2, filename: 'health.sh', content: 'echo health', language: 'bash' },
        ],
    };

    function selectSnippet(snippet: Pick<Snippet, 'id' | 'title'>) {
        let accept: () => void = () => {};
        const picker = {
            selectedItems: [{ snippet }],
            onDidChangeValue: () => {}, onDidHide: () => {},
            onDidAccept: (fn: () => void) => { accept = fn; },
            show: () => queueMicrotask(accept), hide: () => {}, dispose: () => {}
        };
        sinon.stub(vscode.window, 'createQuickPick').returns(picker as any);
        sinon.stub(api, 'getSnippets').resolves([]);
    }

    setup(() => {
        showQuickPickStub = sinon.stub(vscode.window, 'showQuickPick');
        showInputBoxStub = sinon.stub(vscode.window, 'showInputBox');
        isConfiguredStub = sinon.stub(api, 'isConfigured').resolves(true);
        
        // Mock active editor
        insertSnippetStub = sinon.stub();
        const editor = {
            insertSnippet: insertSnippetStub,
            selection: new vscode.Selection(0, 0, 0, 0),
            document: {
                getText: () => 'const test = true;',
                languageId: 'typescript'
            }
        };
        sinon.stub(vscode.window, 'activeTextEditor').get(() => editor);
    });

    teardown(() => {
        sinon.restore();
    });

    test('saveSelectedSnippet - success path', async () => {
        const createSnippetStub = sinon.stub(api, 'createSnippet').resolves({
            id: '1', title: 'Test', description: '', content: 'const test = true;', language: 'typescript', is_favorite: false, is_public: false
        });

        // Mock the input box for title
        showInputBoxStub.onFirstCall().resolves('My Snippet');
        // Mock the input box for description
        showInputBoxStub.onSecondCall().resolves('A test snippet');
        // Mock the quick pick for language
        showQuickPickStub.resolves({ label: 'typescript' });

        await saveSelectedSnippet();

        assert.strictEqual(createSnippetStub.calledOnce, true);
        const args = createSnippetStub.firstCall.args[0];
        assert.strictEqual(args.title, 'My Snippet');
        assert.strictEqual(args.content, 'const test = true;');
        assert.strictEqual(args.language, 'typescript');
    });

    test('Save File CodeLens saves its whole document, not the active selection', async () => {
        const create = sinon.stub(api, 'createSnippet').resolves(null);
        const document = await vscode.workspace.openTextDocument({
            content: 'first line\nsecond line\n', language: 'python'
        });
        const cancellation = new vscode.CancellationTokenSource();
        const lenses = await new SnipoCodeLensProvider().provideCodeLenses(document, cancellation.token);
        const command = lenses![0].command!;
        assert.strictEqual(command.command, 'snipo.saveSelected');
        showInputBoxStub.onFirstCall().resolves('Whole file');
        showInputBoxStub.onSecondCall().resolves('');
        showQuickPickStub.callsFake(async items => items[0]);
        await saveSelectedSnippet(command.arguments![0]);
        assert.strictEqual(create.firstCall.args[0].content, document.getText());
        assert.strictEqual(create.firstCall.args[0].language, 'python');
        cancellation.dispose();
    });

    test('declaration CodeLens saves the complete symbol from its own document', async () => {
        const content = 'function chosen() {\n    return 1;\n}\nconst unrelated = 2;';
        const document = await vscode.workspace.openTextDocument({ content, language: 'javascript' });
        const range = new vscode.Range(0, 0, 2, 1);
        const selection = new vscode.Range(0, 9, 0, 15);
        const symbol = new vscode.DocumentSymbol('chosen', '', vscode.SymbolKind.Function, range, selection);
        const partial = new vscode.DocumentSymbol('partial', '', vscode.SymbolKind.Function, selection, selection);
        const flat = new vscode.SymbolInformation('other', vscode.SymbolKind.Function, '', new vscode.Location(document.uri, range));
        const getSymbols = sinon.stub(vscode.commands, 'executeCommand').callThrough();
        getSymbols.withArgs('vscode.executeDocumentSymbolProvider', document.uri).resolves([symbol, partial, flat]);
        const token = new vscode.CancellationTokenSource();
        try {
            const lenses = await new SnipoCodeLensProvider().provideCodeLenses(document, token.token);
            assert.strictEqual(lenses.length, 2);
            assert.ok(lenses[1].range.isEqual(selection));
            const command = lenses[1].command!;
            const create = sinon.stub(api, 'createSnippet').resolves(null);
            showInputBoxStub.onFirstCall().resolves('Chosen function');
            showInputBoxStub.onSecondCall().resolves('');
            showQuickPickStub.callsFake(async items => items[0]);
            await saveSelectedSnippet(command.arguments![0], command.arguments![1]);
            assert.strictEqual(create.firstCall.args[0].content, 'function chosen() {\n    return 1;\n}');
        } finally {
            token.dispose();
        }
    });

    test('a provider without usable symbols still exposes Save File', async () => {
        const document = await vscode.workspace.openTextDocument({ content: 'No declaration here', language: 'plaintext' });
        const symbols = sinon.stub(vscode.commands, 'executeCommand').withArgs('vscode.executeDocumentSymbolProvider').resolves(undefined);
        const token = new vscode.CancellationTokenSource();
        try {
            const lenses = await new SnipoCodeLensProvider().provideCodeLenses(document, token.token);
            assert.deepStrictEqual(lenses.map(lens => lens.command?.title), ['Save File to Snipo']);
            assert.ok(symbols.calledOnceWithExactly('vscode.executeDocumentSymbolProvider', document.uri));
        } finally {
            token.dispose();
        }
    });

    test('empty or stale symbol captures never fall back to the full file', async () => {
        const range = new vscode.Range(0, 0, 0, 1);
        const text = sinon.stub().withArgs(range).returns(' ');
        const document = {
            version: 1, languageId: 'javascript', validateRange: (value: vscode.Range) => value, getText: text,
        } as unknown as vscode.TextDocument;
        const create = sinon.stub(api, 'createSnippet');
        const warning = sinon.stub(vscode.window, 'showWarningMessage').resolves();
        await saveSelectedSnippet(document, { range, version: 0 });
        await saveSelectedSnippet(document, { range, version: 1 });
        assert.ok(text.calledOnceWithExactly(range));
        assert.ok(showInputBoxStub.notCalled);
        assert.ok(create.notCalled);
        assert.strictEqual(warning.callCount, 2);
    });

    test('a symbol edit during the save prompts cancels the write', async () => {
        const range = new vscode.Range(0, 0, 0, 1);
        const document = { version: 1, languageId: 'javascript', validateRange: () => range, getText: () => 'code' };
        const create = sinon.stub(api, 'createSnippet');
        const warning = sinon.stub(vscode.window, 'showWarningMessage').resolves();
        showInputBoxStub.onFirstCall().resolves('Title');
        showInputBoxStub.onSecondCall().resolves('');
        showQuickPickStub.callsFake(async () => {
            document.version++;
            return { label: 'javascript' };
        });
        await saveSelectedSnippet(document as unknown as vscode.TextDocument, { range, version: 1 });
        assert.ok(create.notCalled);
        assert.ok(warning.calledOnce);
    });

    for (const step of ['description', 'language']) {
        test(`saveSelectedSnippet - cancelling ${step} does not save`, async () => {
            const create = sinon.stub(api, 'createSnippet');
            showInputBoxStub.onFirstCall().resolves('Title');
            showInputBoxStub.onSecondCall().resolves(step === 'description' ? undefined : '');
            showQuickPickStub.resolves(step === 'language' ? undefined : { label: 'typescript' });
            await saveSelectedSnippet();
            assert.strictEqual(create.called, false);
        });
    }

    test('updateSnippet - cancelling language does not overwrite snippet', async () => {
        const update = sinon.stub(api, 'updateSnippet');
        const snippet = { ...savedBundle, files: [] };
        selectSnippet(snippet);
        sinon.stub(api, 'getSnippet').resolves(snippet);
        showQuickPickStub.resolves(undefined);
        await updateSnippet();
        assert.ok(showQuickPickStub.calledOnce);
        assert.strictEqual(update.called, false);
    });

    for (const { fileCount, selectedIndex } of [
        { fileCount: 0, selectedIndex: 0 }, { fileCount: 1, selectedIndex: 0 },
        { fileCount: 2, selectedIndex: 0 }, { fileCount: 2, selectedIndex: 1 },
    ]) {
        test(`update preserves metadata with ${fileCount} files and selection ${selectedIndex}`, async () => {
            const current: any = {
                id: 'existing', title: 'Latest title', description: 'Keep description',
                content: 'old', language: 'python', is_public: true, is_archived: true,
                expires_at: '2030-01-01T00:00:00Z', folders: [{ id: 7 }],
                files: Array.from({ length: fileCount }, (_, i) => ({
                    id: i + 1, filename: `file${i}.py`, content: `original ${i}`, language: 'python',
                    snippet_id: 'existing', sort_order: i,
                    created_at: '2026-01-01T00:00:00Z', updated_at: '2026-02-01T00:00:00Z',
                }))
            };
            const get = sinon.stub(api, 'getSnippet').resolves(current);
            const update = sinon.stub(api, 'updateSnippet').resolves(null);
            selectSnippet({ id: current.id, title: 'Stale title' });
            showQuickPickStub.callsFake(async items => items[0].file ? items[selectedIndex] : { label: 'typescript' });
            const latest = selectedIndex > 0 ? {
                ...current,
                description: 'Newer description',
                files: [{ ...current.files[0], content: 'Newer sibling' }, current.files[1]],
            } : current;
            get.onSecondCall().resolves(latest);
            await updateSnippet();
            assert.strictEqual(get.callCount, 2);
            assert.ok(get.alwaysCalledWithExactly('existing', { offlineFallback: false }));
            assert.strictEqual(showQuickPickStub.callCount, fileCount > 1 ? 2 : 1);
            const payload = update.firstCall.args[1];
            assert.deepStrictEqual(payload, {
                title: latest.title, description: latest.description,
                is_public: true, is_archived: true, expires_at: latest.expires_at,
                folder_id: 7, content: selectedIndex > 0 ? latest.content : 'const test = true;',
                language: selectedIndex > 0 ? latest.language : 'typescript',
                files: latest.files.map(({ id, filename, content, language }: any, i: number) => ({
                    id, filename,
                    content: i === selectedIndex ? 'const test = true;' : content,
                    language: i === selectedIndex ? 'typescript' : language,
                }))
            });
            // Failed reads must never fall back to overwriting from the picker.
            get.resolves(null);
            update.resetHistory();
            sinon.stub(vscode.window, 'showErrorMessage');
            await updateSnippet();
            assert.strictEqual(update.called, false);
        });
    }

    test('update stops if the selected saved file disappears', async () => {
        selectSnippet(savedBundle);
        const get = sinon.stub(api, 'getSnippet');
        get.onFirstCall().resolves(savedBundle);
        get.onSecondCall().resolves({ ...savedBundle, files: savedBundle.files!.slice(0, 1) });
        const update = sinon.stub(api, 'updateSnippet');
        const warning = sinon.stub(vscode.window, 'showWarningMessage').resolves();
        showQuickPickStub.callsFake(async items => items[0].file ? items[1] : { label: 'typescript' });
        await updateSnippet();
        assert.ok(update.notCalled);
        assert.ok(warning.calledOnce);
    });

    test('search, sidebar insertion, and editor opening can choose a second saved file', async () => {
        const summary = { ...savedBundle, files: undefined };
        selectSnippet(summary);
        const get = sinon.stub(api, 'getSnippet').resolves(savedBundle);
        showQuickPickStub.callsFake(async items => items[1]);
        await searchAndInsertSnippet();
        await insertSnippetFromTree({ snippet: savedBundle });
        const open = sinon.stub(vscode.workspace, 'openTextDocument').resolves({} as any);
        sinon.stub(vscode.window, 'showTextDocument').resolves({} as any);
        await openInVSCode(summary);

        assert.ok(get.firstCall.calledWithExactly(summary.id, { offlineFallback: summary }));
        assert.deepStrictEqual(showQuickPickStub.firstCall.args[0].map((item: vscode.QuickPickItem) => item.label), ['compose.yaml', 'health.sh']);
        assert.strictEqual(insertSnippetStub.callCount, 2);
        assert.ok(insertSnippetStub.getCalls().every(call => call.args[0].value === 'echo health'));
        assert.deepStrictEqual(open.firstCall.args[0], { language: 'shellscript', content: 'echo health' });
    });

    test('legacy sidebar insertion proceeds without a file picker, and cancelling a file leaves the editor alone', async () => {
        const legacy = { ...savedBundle, files: undefined, content: 'Legacy code' };
        const get = sinon.stub(api, 'getSnippet').resolves(legacy);
        await insertSnippetFromTree(legacy);
        assert.ok(showQuickPickStub.notCalled);
        assert.strictEqual(insertSnippetStub.firstCall.args[0].value, 'Legacy code');

        get.resolves(savedBundle);
        showQuickPickStub.resolves(undefined);
        await insertSnippetFromTree(savedBundle);
        assert.strictEqual(insertSnippetStub.callCount, 1);
    });

    test('saveSelectedSnippet - fails if unconfigured', async () => {
        isConfiguredStub.resolves(false);
        const errorMessageStub = sinon.stub(vscode.window, 'showErrorMessage');
        
        await saveSelectedSnippet();

        assert.strictEqual(errorMessageStub.calledOnce, true);
        assert.strictEqual(showInputBoxStub.called, false);
    });
    test('search picker ignores stale initial and search responses', async () => {
        const clock = sinon.useFakeTimers();
        let change: (value: string) => void = () => {};
        let hide: () => void = () => {};
        const picker: any = {
            items: [], selectedItems: [], busy: false,
            onDidChangeValue: (fn: typeof change) => { change = fn; },
            onDidAccept: () => {}, onDidHide: (fn: typeof hide) => { hide = fn; },
            show: () => {}, dispose: sinon.stub(), hide: () => hide()
        };
        sinon.stub(vscode.window, 'createQuickPick').returns(picker);
        let resolveInitial!: (items: any[]) => void;
        let resolveOld!: (value: { items: PickerSnippet[]; hasMore: boolean }) => void;
        const initial = sinon.stub(api, 'getSnippets').returns(new Promise(resolve => { resolveInitial = resolve; }));
        const search = sinon.stub(api, 'searchSnippets');
        search.onFirstCall().returns(new Promise(resolve => { resolveOld = resolve; }));
        search.onSecondCall().resolves({ items: [{ ...savedBundle, id: 'new', title: 'Newest' }], hasMore: false });
        const pending = searchAndInsertSnippet();
        await clock.tickAsync(0);
        change('old');
        await clock.tickAsync(300);
        change('new');
        await clock.tickAsync(300);
        assert.strictEqual(picker.items[0].snippet.id, 'new');
        resolveInitial([{ id: 'initial', title: 'Initial' }]);
        resolveOld({ items: [{ ...savedBundle, id: 'old', title: 'Old' }], hasMore: false });
        await clock.tickAsync(0);
        assert.strictEqual(picker.items[0].snippet.id, 'new');
        assert.strictEqual(picker.busy, false);
        assert.ok(initial.firstCall.args[5]?.aborted);
        assert.ok(search.firstCall.args[2]?.aborted);
        hide();
        await pending;
        assert.strictEqual(picker.dispose.calledOnce, true);
    });

    test('typed search shows named matches, loads a second page, and cancels an older continuation', async () => {
        const clock = sinon.useFakeTimers();
        let change: (value: string) => void = () => {};
        let accept: () => void = () => {};
        let hide: () => void = () => {};
        const picker: any = {
            items: [], selectedItems: [], busy: false,
            onDidChangeValue: (fn: typeof change) => { change = fn; },
            onDidAccept: (fn: typeof accept) => { accept = fn; },
            onDidHide: (fn: typeof hide) => { hide = fn; },
            show: () => {}, dispose: () => {}, hide: () => hide(),
        };
        sinon.stub(vscode.window, 'createQuickPick').returns(picker);
        sinon.stub(api, 'getSnippets').resolves([]);
        const match: PickerSnippet = { ...savedBundle, is_summary: true, preview_filename: 'compose.yaml', preview: 'services: {}' };
        const later = { ...match, id: 'later-match', title: 'Another bundle' };
        const search = sinon.stub(api, 'searchSnippets');
        search.onFirstCall().resolves({ items: [match], hasMore: true });
        search.onSecondCall().resolves({ items: [match, later], hasMore: true });
        let resolveThird!: (result: { items: PickerSnippet[]; hasMore: boolean }) => void;
        search.onThirdCall().returns(new Promise(resolve => { resolveThird = resolve; }));
        search.onCall(3).resolves({ items: [later], hasMore: false });
        const detail = sinon.stub(api, 'getSnippet').resolves({ ...savedBundle, files: [] });

        const pending = searchAndInsertSnippet();
        await clock.tickAsync(0);
        change('health.sh');
        await clock.tickAsync(300);
        assert.strictEqual(picker.items[0].detail, 'health.sh');
        assert.strictEqual(picker.items[0].alwaysShow, true);
        assert.strictEqual(picker.items[1].label, 'Load More Matches');
        picker.selectedItems = [picker.items[1]];
        accept();
        await clock.tickAsync(0);
        assert.deepStrictEqual(search.secondCall.args.slice(0, 2), ['health.sh', 2]);
        assert.deepStrictEqual(picker.items.map((item: any) => item.snippet?.id), [match.id, later.id, undefined]);
        assert.ok(detail.notCalled);

        picker.selectedItems = [picker.items[2]];
        accept();
        change('Another');
        await clock.tickAsync(300);
        assert.ok(search.thirdCall.args[2]?.aborted);
        resolveThird({ items: [match], hasMore: false });
        await clock.tickAsync(0);
        assert.deepStrictEqual(picker.items.map((item: any) => item.snippet?.id), [later.id]);
        picker.selectedItems = [picker.items[0]];
        accept();
        await pending;
        assert.ok(detail.calledOnceWithExactly(later.id, { offlineFallback: later }));
        assert.strictEqual(insertSnippetStub.firstCall.args[0].value, new vscode.SnippetString().appendText(savedBundle.content).value);
    });

    test('new editor languages are offered and LaTeX is detected', async () => {
        sinon.stub(api, 'createSnippet').resolves(null);
        showInputBoxStub.onFirstCall().resolves('TeX');showInputBoxStub.onSecondCall().resolves('');
        await saveSelectedSnippet({languageId:'latex',getText:()=> 'sample'} as any);
        const items=showQuickPickStub.firstCall.args[0] as vscode.QuickPickItem[];
        for(const lang of ['tex','bibtex','cuda']) assert.ok(items.some(i=>i.label===lang),lang+' missing');
        assert.strictEqual(items[0].label,'tex');
    });
    test('open browser accepts the same schemeless URL as the API', async () => {
        sinon.stub(vscode.workspace,'getConfiguration').returns({inspect:()=>({globalValue:'localhost:9288/snipo/'})} as any);
        const open=sinon.stub(vscode.env,'openExternal').resolves(true);
        await openInSnipo('example');
        assert.strictEqual(open.calledOnce,true);
        assert.strictEqual(open.firstCall.args[0].scheme,'http');
        assert.strictEqual(open.firstCall.args[0].authority,'localhost:9288');
        assert.strictEqual(open.firstCall.args[0].path,'/snipo/');
        assert.strictEqual(open.firstCall.args[0].query,'snippet=example');
    });

    test('opening a sidebar snippet fetches its current content', async () => {
        const fresh = {id:'current',title:'Current',content:'updated on server',language:'plaintext'} as any;
        const get = sinon.stub(api,'getSnippet').resolves(fresh);
        const open = sinon.stub(vscode.workspace,'openTextDocument').resolves({} as any);
        sinon.stub(vscode.window,'showTextDocument').resolves({} as any);
        await openInVSCode({...fresh,content:'stale sidebar content'});
        assert.strictEqual(get.calledWith('current'),true);
        assert.strictEqual((open.firstCall.args[0] as any).content,'updated on server');
    });

    test('opens the complete secondary file from a search summary', async () => {
        const summary = { ...savedBundle, is_summary: true, content: '', files: savedBundle.files?.map(file => ({ ...file, content: '' })) };
        const detail = sinon.stub(api, 'getSnippet').resolves(savedBundle);
        const open = sinon.stub(vscode.workspace, 'openTextDocument').resolves({} as any);
        sinon.stub(vscode.window, 'showTextDocument').resolves({} as any);
        showQuickPickStub.callsFake(async items => items[1]);

        await openInVSCode(summary);
        assert.ok(detail.calledOnceWithExactly(summary.id, { offlineFallback: summary }));
        assert.deepStrictEqual(open.firstCall.args[0], { language: 'shellscript', content: 'echo health' });
    });

    test('editing a note sends its current revision and preserves organization', async () => {
        const note = {
            id: 'runbook', kind: 'note' as const, revision: 8, title: 'Runbook', description: '',
            content: '# Runbook', language: 'markdown', is_favorite: false, is_public: false,
            folders: [{ id: 12, name: 'Deployment' }], tags: [{ id: 4, name: 'ops', color: '' }]
        };
        const doc = { uri: vscode.Uri.parse('untitled:Runbook'), getText: () => '# Edited', languageId: 'markdown' };
        sinon.stub(api, 'getSnippet').resolves(note);
        const update = sinon.stub(api, 'updateSnippet').resolves({ ...note, revision: 9 });
        sinon.stub(vscode.workspace, 'openTextDocument').resolves(doc as vscode.TextDocument);
        sinon.stub(vscode.window, 'showTextDocument').resolves({} as vscode.TextEditor);
        sinon.stub(vscode.window, 'activeTextEditor').get(() => ({ document: doc }));

        await openInVSCode(note);
        await saveOpenNote();
        assert.strictEqual(update.firstCall.args[0], note.id);
        assert.deepStrictEqual(update.firstCall.args[1], {
            kind: 'note', revision: 8, title: 'Runbook', description: '', content: '# Edited',
            language: 'markdown', is_public: false, is_archived: undefined, expires_at: undefined,
            folder_id: 12, tags: ['ops']
        });
    });

    test('reviewing repeated note conflicts keeps the draft and saves only on the next explicit command', async () => {
        const note: Snippet = {
            id: 'conflict', kind: 'note', revision: 1, title: 'Runbook', description: '',
            content: '# Old note', language: 'markdown', is_favorite: false, is_public: true,
        };
        const firstRevision: Snippet = {
            ...note, revision: 2, content: 'Changed upstream', language: 'plaintext', is_public: false,
            folders: [{ id: 8, name: 'New folder' }], tags: [{ id: 4, name: 'ops', color: '' }],
        };
        const nextRevision = { ...firstRevision, revision: 3, is_archived: true, expires_at: '2030-01-01T00:00:00Z' };
        const draft = { uri: vscode.Uri.parse('untitled:Conflict'), getText: () => 'Local draft', languageId: 'markdown' };
        const remote = { uri: vscode.Uri.parse('untitled:LatestNote') };
        const get = sinon.stub(api, 'getSnippet');
        get.onFirstCall().resolves(note);
        get.onSecondCall().resolves(firstRevision);
        get.onThirdCall().resolves(nextRevision);
        const update = sinon.stub(api, 'updateSnippet');
        update.onFirstCall().rejects(new NoteConflictError());
        update.onSecondCall().rejects(new NoteConflictError());
        update.onThirdCall().resolves({ ...nextRevision, revision: 4 });
        const open = sinon.stub(vscode.workspace, 'openTextDocument').resolves(remote as vscode.TextDocument);
        open.onFirstCall().resolves(draft as vscode.TextDocument);
        sinon.stub(vscode.window, 'showTextDocument').resolves({} as vscode.TextEditor);
        sinon.stub(vscode.window, 'activeTextEditor').get(() => ({ document: draft }));
        const diff = sinon.stub(vscode.commands, 'executeCommand').resolves();
        const warn = sinon.stub(vscode.window, 'showWarningMessage');
        warn.callsFake(async (_message, action) => action as any);
        sinon.stub(vscode.window, 'showInformationMessage').resolves();
        sinon.stub(vscode.languages, 'setTextDocumentLanguage').callsFake(async (document, language) => {
            forgetNoteDocument(document);
            draft.languageId = language;
            return draft as vscode.TextDocument;
        });

        await openInVSCode(note);
        await saveOpenNote();
        assert.strictEqual(update.callCount, 1);
        assert.ok(get.secondCall.calledWithExactly(note.id, { offlineFallback: false }));
        assert.deepStrictEqual(open.secondCall.args[0], { content: firstRevision.content, language: firstRevision.language });
        assert.ok(diff.firstCall.calledWith('vscode.diff', remote.uri, draft.uri));
        await saveOpenNote();
        assert.strictEqual(update.callCount, 2);
        assert.strictEqual(diff.callCount, 2);
        assert.strictEqual(update.secondCall.args[1].revision, 2);
        assert.strictEqual(update.secondCall.args[1].language, 'plaintext');
        assert.strictEqual(update.secondCall.args[1].is_public, false);

        await saveOpenNote();
        assert.deepStrictEqual(update.thirdCall.args[1], {
            kind: 'note', revision: 3, title: 'Runbook', description: '', content: 'Local draft',
            language: 'plaintext', is_public: false, is_archived: true, expires_at: nextRevision.expires_at,
            folder_id: 8, tags: ['ops'],
        });
    });

    for (const change of ['deleted', 'converted'] as const) {
        test(`a ${change} note cannot become the draft's save target`, async () => {
            const note: Snippet = {
                id: change, kind: 'note', revision: 1, title: 'Runbook', description: '',
                content: '# Old note', language: 'markdown', is_favorite: false, is_public: false,
            };
            const changed = change === 'deleted' ? { deleted_at: '2030-01-01T00:00:00Z' } : { kind: 'snippet' as const };
            const draft = { uri: vscode.Uri.parse(`untitled:${change}`), getText: () => 'Keep draft', languageId: 'markdown' };
            const get = sinon.stub(api, 'getSnippet').resolves({ ...note, revision: 2, ...changed });
            get.onFirstCall().resolves(note);
            const update = sinon.stub(api, 'updateSnippet').rejects(new NoteConflictError());
            const open = sinon.stub(vscode.workspace, 'openTextDocument').resolves(draft as vscode.TextDocument);
            sinon.stub(vscode.window, 'showTextDocument').resolves({} as vscode.TextEditor);
            sinon.stub(vscode.window, 'activeTextEditor').get(() => ({ document: draft }));
            const warn = sinon.stub(vscode.window, 'showWarningMessage');
            warn.callsFake(async (_message, action) => action as any);
            await openInVSCode(note);
            await saveOpenNote();
            assert.strictEqual(update.callCount, 1);
            assert.strictEqual(open.callCount, 1);
            assert.match(String(warn.secondCall.args[0]), /no current note/);
            assert.strictEqual(draft.getText(), 'Keep draft');
        });
    }

    test('creates a private Markdown note, previews its draft, and updates the newly saved revision', async () => {
        const doc = { uri: vscode.Uri.parse('untitled:NewNote'), getText: () => '# Release notes\n\nChanges', languageId: 'markdown' };
        const open = sinon.stub(vscode.workspace, 'openTextDocument').resolves(doc as vscode.TextDocument);
        sinon.stub(vscode.window, 'showTextDocument').resolves({} as vscode.TextEditor);
        sinon.stub(vscode.window, 'activeTextEditor').get(() => ({ document: doc }));
        const execute = sinon.stub(vscode.commands, 'executeCommand').resolves(undefined);
        const note = {
            id: 'new-note', kind: 'note' as const, revision: 1, title: 'Release notes', description: '',
            content: doc.getText(), language: 'markdown', is_favorite: false, is_public: false,
        };
        const create = sinon.stub(api, 'createSnippet').resolves(note);
        const update = sinon.stub(api, 'updateSnippet').resolves({ ...note, revision: 2 });
        showQuickPickStub.callsFake(async items => items[0]);

        await newNote();
        assert.deepStrictEqual(open.firstCall.args[0], { language: 'markdown', content: '' });
        await previewOpenNote();
        assert.ok(execute.calledWith('markdown.showPreviewToSide', doc.uri));
        showInputBoxStub.onFirstCall().resolves(undefined);
        await saveOpenNote();
        assert.ok(create.notCalled);
        showInputBoxStub.onSecondCall().resolves('Release notes');
        await saveOpenNote();
        assert.strictEqual(showInputBoxStub.secondCall.args[0].value, 'Release notes');
        assert.ok(create.calledOnceWithExactly({
            kind: 'note', title: 'Release notes', content: doc.getText(), language: 'markdown', is_public: false,
        }));
        await saveOpenNote();
        assert.strictEqual(update.firstCall.args[0], note.id);
        assert.strictEqual(update.firstCall.args[1].revision, 1);
    });

});

suite('Template Commands', () => {
    teardown(() => sinon.restore());

    test('reports a render error for a template without fields', async () => {
        const summary = { id: 'template-1', revision: 1, name: 'Blank note', purpose: '', filenames: ['note.md'], favorite: false };
        sinon.stub(api, 'isConfigured').resolves(true);
        sinon.stub(api, 'listTemplates').resolves([summary]);
        sinon.stub(api, 'getTemplate').resolves({ ...summary, definition: { name: summary.name, purpose: '', fields: [] } });
        sinon.stub(api, 'renderTemplate').rejects(new Error('Revision unavailable'));
        sinon.stub(vscode.window, 'showQuickPick').callsFake(async (items: any) => items[0]);
        const showError = sinon.stub(vscode.window, 'showErrorMessage').resolves();
        await useTemplate();
        assert.strictEqual(showError.callCount, 1);
        assert.deepStrictEqual(showError.firstCall.args, ['Revision unavailable']);
    });

    test('reviews all files and saves the edited secondary file', async () => {
        const origin = { id: 'bundle', revision: 2, name: 'Runbook bundle' };
        const files = [
            { filename: 'runbook.md', content: '# Runbook', language: 'markdown' },
            { filename: 'health.sh', content: 'echo health', language: 'bash' },
            { filename: '.env.example', content: 'PORT=8080', language: 'plaintext' }
        ];
        sinon.stub(api, 'isConfigured').resolves(true);
        sinon.stub(api, 'listTemplates').resolves([{ ...origin, purpose: 'Service files', filenames: files.map(file => file.filename), favorite: false }]);
        sinon.stub(api, 'getTemplate').resolves({ ...origin, definition: { name: origin.name, purpose: 'Service files', fields: [] } });
        const render = sinon.stub(api, 'renderTemplate').resolves({
            title: 'Running Redis', description: '', files, content: files[0].content, language: files[0].language,
            template_origin: origin, is_public: false
        });
        const create = sinon.stub(api, 'createSnippet').resolves({
            id: 'created', title: 'Running Redis', description: '', content: files[0].content, language: files[0].language,
            is_favorite: false, is_public: false
        });
        const choices = sinon.stub(vscode.window, 'showQuickPick');
        choices.onFirstCall().callsFake(async (items: any) => items[0]);
        choices.onSecondCall().callsFake(async (items: any) => items.find((item: any) => item.label === 'health.sh'));
        choices.onThirdCall().callsFake(async (items: any) => items.find((item: any) => item.action === 'save'));
        sinon.stub(vscode.window, 'showInformationMessage').callsFake(async () => {
            const editor = vscode.window.activeTextEditor!;
            assert.ok(editor.document.isUntitled);
            assert.ok(editor.document.uri.path.endsWith('/health.sh'));
            assert.strictEqual(editor.document.getText(), 'echo health');
            await editor.edit(edit => edit.insert(new vscode.Position(0, 0), '# Edited\n'));
            return 'Return to template actions' as any;
        });
        sinon.stub(vscode.window, 'showInputBox').resolves('Running Redis');
        try {
            await useTemplate();
            assert.ok(render.calledWith('bundle', 2));
            const saved = create.firstCall.args[0];
            assert.strictEqual(saved.files?.length, 3);
            assert.strictEqual(saved.files[1].content, '# Edited\necho health');
            assert.deepStrictEqual(saved.template_origin, origin);
        } finally {
            await vscode.commands.executeCommand('workbench.action.revertAndCloseActiveEditor');
        }
    });
});
