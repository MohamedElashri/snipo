import * as assert from 'assert';
import * as vscode from 'vscode';
import * as sinon from 'sinon';
import { api, NoteConflictError, SnipoAPI, Snippet } from '../api';

suite('SnipoAPI Test Suite', () => {
    vscode.window.showInformationMessage('Start all API tests.');

    const apiUrl = 'http://127.0.0.1:3000';
    const apiToken = 'test-token';

    let fetchStub: sinon.SinonStub;

    setup(async () => {
        const config = vscode.workspace.getConfiguration('snipo');
        await config.update('apiUrl', apiUrl, vscode.ConfigurationTarget.Global);
        
        const ext = vscode.extensions.getExtension('muhammadelashri.snipo');
        if (ext && !ext.isActive) {
            await ext.activate();
        }
        
        fetchStub = sinon.stub(global, 'fetch');
    });

    teardown(() => {
        sinon.restore();
    });

    test('settings command filters by the installed extension ID', async () => {
        const execute = sinon.stub(vscode.commands, 'executeCommand').callThrough();
        execute.withArgs('workbench.action.openSettings').resolves();
        await vscode.commands.executeCommand('snipo.openSettings');
        assert.strictEqual(execute.calledWith('workbench.action.openSettings',
            '@ext:muhammadelashri.snipo'), true);
    });

    test('verifyConfiguration - success', async () => {
        fetchStub.resolves({ ok: true, status: 200, json: async () => ({ data: [] }) });

        const isValid = await api.verifyConfiguration(apiUrl, apiToken);
        assert.strictEqual(isValid, true);
        assert.strictEqual(fetchStub.called, true);
    });

    test('verifyConfiguration - accepts empty pagination response shape', async () => {
        fetchStub.resolves({
            ok: true,
            status: 200,
            json: async () => ({ data: null, pagination: { page: 1, limit: 1, total: 0 } })
        });

        assert.strictEqual(await api.verifyConfiguration(apiUrl, apiToken), true);
    });

    test('verifyConfiguration - rejects unexpected 200 JSON shapes', async () => {
        for (const body of [{}, { data: null }, { data: null, pagination: { page: 1, limit: 1, total: 5 } }, { ok: true }, null]) {
            fetchStub.resolves({ ok: true, status: 200, json: async () => body });
            assert.strictEqual(await api.verifyConfiguration(apiUrl, apiToken), false);
        }
    });

    test('verifyConfiguration - rejects invalid URLs and non-string inputs', async () => {
        assert.strictEqual(await api.verifyConfiguration(123 as any, apiToken), false);
        assert.strictEqual(await api.verifyConfiguration(apiUrl, 123 as any), false);
        assert.strictEqual(await api.verifyConfiguration('file:///etc/passwd', apiToken), false);
        assert.strictEqual(await api.verifyConfiguration('ftp://snipo.test', apiToken), false);
        assert.strictEqual(await api.verifyConfiguration('https://user:pass@snipo.test', apiToken), false);
        assert.strictEqual(await api.verifyConfiguration(apiUrl, '   '), false);
        assert.strictEqual(fetchStub.called, false);
    });

    test('verifyConfiguration - failure', async () => {
        fetchStub.rejects(new Error('Network error'));

        const isValid = await api.verifyConfiguration(apiUrl, apiToken);
        assert.strictEqual(isValid, false);
    });

    test('getSnippets - success', async () => {
        fetchStub.resolves({
            ok: true,
            status: 200,
            json: async () => ({
                data: [
                    { id: '1', title: 'Test Snippet 1', content: 'console.log("test")', language: 'javascript' }
                ]
            })
        });

        const snippets = await api.getSnippets();
        assert.strictEqual(snippets.length, 1);
        assert.strictEqual(snippets[0].title, 'Test Snippet 1');
    });

    test('searchSnippets - abort signal', async () => {
        const cancelError = new Error('Canceled');
        cancelError.name = 'AbortError';
        
        fetchStub.rejects(cancelError);

        const abortController = new AbortController();
        const searchPromise = api.searchSnippets('test', 1, abortController.signal);
        
        abortController.abort();
        
        assert.strictEqual(await searchPromise, null);
        assert.ok(fetchStub.firstCall.args[1].signal.aborted);
    });

    test('search requests a single paginated summary page with the requested kind', async () => {
        const hit = { id: 'later-match', is_summary: true, preview_filename: 'health.sh' };
        fetchStub.resolves({
            ok: true, status: 200, json: async () => ({ data: [hit], pagination: { totalPages: 3 } }),
        });
        assert.deepStrictEqual(await api.searchSnippets('health', 2, undefined, 'note'), { items: [hit], hasMore: true });
        assert.ok(fetchStub.calledOnce);
        const url = new URL(fetchStub.firstCall.args[0]);
        assert.strictEqual(url.pathname, '/api/v1/snippets');
        assert.deepStrictEqual(Object.fromEntries(url.searchParams), {
            q: 'health', kind: 'note', page: '2', limit: '20', view: 'summary',
        });
    });

    test('native fetch offline errors use the cached search results', async () => {
        const cached = [{ id: 'cached', title: 'Offline example', description: '', content: '', language: 'plaintext',
            files: [{ filename: 'second.txt', content: 'secondary file content' }] }];
        const state = (api as any).context.globalState;
        sinon.stub(state,'get').returns(cached);
        fetchStub.rejects(new TypeError('fetch failed'));
        const results = await api.searchSnippets('Offline secondary');
        assert.strictEqual(results?.items[0]?.id, 'cached');
    });

    test('detail reads can fall back to a selected file bundle only when offline', async () => {
        const selected: Snippet = {
            id: 'offline', title: 'Cached bundle', description: '', content: 'first', language: 'plaintext',
            is_public: false, is_favorite: false,
            files: [{ id: 1, filename: 'first.txt', content: 'first', language: 'plaintext' }],
        };
        fetchStub.rejects(new TypeError('fetch failed'));
        assert.deepStrictEqual(await api.getSnippet(selected.id, { offlineFallback: selected }), selected);
        assert.strictEqual(await api.getSnippet(selected.id, { offlineFallback: false }), null);
        fetchStub.resolves({ ok: false, status: 404, json: async () => ({}) });
        assert.strictEqual(await api.getSnippet(selected.id, { offlineFallback: selected }), null);
    });

    test('a summary never supplies a file body when detail is unavailable', async () => {
        const full: Snippet = {
            id: 'summary', kind: 'note', title: 'Cached note', description: '', content: 'Actual note body', language: 'markdown',
            is_public: false, is_favorite: false,
        };
        const summary = { ...full, is_summary: true, content: '', files: [{ id: 1, filename: 'note.md', content: '', language: 'markdown' }] };
        const cache = sinon.stub((api as any).context.globalState, 'get').returns(undefined);
        fetchStub.rejects(new TypeError('fetch failed'));
        assert.strictEqual(await api.getSnippet(summary.id, { offlineFallback: summary }), null);

        cache.callsFake(key => String(key).includes('note_snippets_all_undefined') ? [full] : undefined);
        assert.deepStrictEqual(await api.getSnippet(summary.id, { offlineFallback: summary }), full);
    });

    test('note revision conflicts reach the editor command', async () => {
        fetchStub.resolves({
            ok: false, status: 409, json: async () => ({ error: { code: 'NOTE_CONFLICT' } }),
        });
        const showError = sinon.stub(vscode.window, 'showErrorMessage');
        await assert.rejects(api.updateSnippet('changed', { kind: 'note', revision: 1 }), NoteConflictError);
        assert.ok(showError.notCalled);
    });

    test('a removed note keeps the draft open, and other validation still reaches the error message', async () => {
        const warning = sinon.stub(vscode.window, 'showWarningMessage');
        const showError = sinon.stub(vscode.window, 'showErrorMessage');
        fetchStub.onFirstCall().resolves({ ok: false, status: 404, json: async () => ({}) });
        fetchStub.onSecondCall().resolves({
            ok: false, status: 400,
            json: async () => ({ error: { code: 'VALIDATION_ERROR', details: [{ field: 'kind' }] } }),
        });
        fetchStub.onThirdCall().resolves({
            ok: false, status: 400,
            json: async () => ({ error: { code: 'VALIDATION_ERROR', details: [{ field: 'title', message: 'Enter a title' }] } }),
        });
        for (let attempt = 0; attempt < 3; attempt++) {
            assert.strictEqual(await api.updateSnippet('removed', { kind: 'note', revision: 1 }), null);
        }
        assert.strictEqual(warning.callCount, 2);
        assert.ok(warning.getCalls().every(call => String(call.args[0]).includes('draft is still open')));
        assert.ok(showError.calledOnce);
        assert.match(String(showError.firstCall.args[0]), /Enter a title/);
    });

    test('successful writes refresh all sidebar lists',async()=>{
        fetchStub.resolves({ok:true,status:200,json:async()=>({data:{id:'saved',title:'Saved',content:'code'}})});
        const execute=sinon.stub(vscode.commands,'executeCommand').resolves();
        for(const action of [()=>api.createSnippet({title:'Saved',content:'code'}),()=>api.updateSnippet('saved',{content:'updated'}),()=>api.deleteSnippet('saved')]){
            execute.resetHistory();await action();
            assert.ok(execute.calledWith('snipo.refreshTree'));
            assert.ok(execute.calledWith('snipo.refreshTagsTree'));
        }
    });

    test('offline lists never use another server cache and clear cache on switch',async()=>{
        let url='https://first.test';
        let token='token-a';
        sinon.stub(vscode.workspace,'getConfiguration').returns({inspect:()=>({globalValue:url})} as any);
        const cache=new Map<string,any>([['unrelated-key','keep']]);const subscriptions:any[]=[];
        const client=new SnipoAPI();
        await client.init({
            secrets:{get:async()=> token,onDidChange:()=>({dispose(){}})},
            subscriptions,
            globalState:{
                keys:()=>Array.from(cache.keys()),
                get:(key:string)=>cache.get(key),
                update:async(key:string,value:any)=>{if(value===undefined)cache.delete(key);else cache.set(key,value);}
            }
        } as any);
        try {
            fetchStub.resolves({ok:true,status:200,json:async()=>({data:[{id:'first',title:'First server',content:'code'}]})});
            assert.strictEqual((await client.getSnippets())[0].id,'first');
            assert.ok(Array.from(cache.keys()).some(key=>key.startsWith('["snipo-cache",')));
            assert.ok(!Array.from(cache.keys()).some(key=>key.includes(token)));
            url='https://second.test';await (client as any).updateConfig();
            assert.ok(!Array.from(cache.keys()).some(key=>key.startsWith('["snipo-cache",')));
            assert.strictEqual(cache.get('unrelated-key'),'keep');
            fetchStub.rejects(new TypeError('fetch failed'));
            assert.deepStrictEqual(await client.getSnippets(),[]);
            url='https://first.test';await (client as any).updateConfig();
            assert.deepStrictEqual(await client.getSnippets(),[]);
        }finally{subscriptions.forEach(s=>s.dispose())}
    });

    test('switching tokens on the same server isolates and clears cached snippets', async () => {
        const url = 'https://same.test';
        let token = 'secret-token-one';
        sinon.stub(vscode.workspace, 'getConfiguration').returns({ inspect: () => ({ globalValue: url }) } as any);
        const cache = new Map<string, any>();
        const subscriptions: any[] = [];
        const client = new SnipoAPI();
        await client.init({
            secrets: { get: async () => token, onDidChange: () => ({ dispose() {} }) },
            subscriptions,
            globalState: {
                keys: () => Array.from(cache.keys()),
                get: (key: string) => cache.get(key),
                update: async (key: string, value: any) => { if (value === undefined) cache.delete(key); else cache.set(key, value); }
            }
        } as any);
        try {
            fetchStub.resolves({ ok: true, status: 200, json: async () => ({ data: [{ id: 'tok1', title: 'Token 1', content: 'code' }] }) });
            assert.strictEqual((await client.getSnippets())[0].id, 'tok1');
            const keys = Array.from(cache.keys());
            assert.strictEqual(keys.length, 1);
            assert.ok(!keys[0].includes(token), 'cache key must not contain raw token');

            token = 'secret-token-two';
            await (client as any).updateConfig();
            assert.strictEqual(cache.size, 0, 'switching tokens must clear cached entries');
            fetchStub.rejects(new TypeError('fetch failed'));
            assert.deepStrictEqual(await client.getSnippets(), []);
        } finally {
            subscriptions.forEach(s => s.dispose());
        }
    });

});
