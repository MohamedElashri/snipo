import * as assert from 'assert';
import * as vscode from 'vscode';
import * as sinon from 'sinon';
import { SettingsViewProvider } from '../settingsView';
import { api } from '../api';

suite('SettingsView Test Suite', () => {
    test('Provider renders HTML', () => {
        const mockContext: any = {
            secrets: { store: () => Promise.resolve() }
        };
        const mockUri: any = vscode.Uri.parse('file:///tmp');
        
        const provider = new SettingsViewProvider(mockUri, mockContext);
        
        const mockWebview: any = {
            cspSource: 'https://vscode-webview.net',
            options: {},
            html: '',
            onDidReceiveMessage: () => {},
            postMessage: () => Promise.resolve(true)
        };
        const mockWebviewView: any = {
            webview: mockWebview,
            onDidChangeVisibility: () => {}
        };

        provider.resolveWebviewView(mockWebviewView, {} as any, {} as any);

        assert.strictEqual(typeof mockWebview.html, 'string');
        assert.ok(mockWebview.html.includes('<html lang="en">'));
        assert.ok(mockWebview.html.includes('id="apiUrl"'));
        assert.ok(mockWebview.html.includes('id="apiToken"'));
    });
    test('dashboard link normalizes a scheme-less server URL', async () => {
        let receive: (message: any) => Promise<void> = async () => {};
        const provider=new SettingsViewProvider(vscode.Uri.file('/tmp'),{} as any);
        const view:any={webview:{cspSource:'test',onDidReceiveMessage:(fn:any)=>{receive=fn},postMessage:async()=>true},onDidChangeVisibility(){}};
        const get=sinon.stub(vscode.workspace,'getConfiguration').returns({inspect:()=>({globalValue:' localhost:9288/snipo/ '})} as any);
        const open=sinon.stub(vscode.env,'openExternal').resolves(true);
        try {
            provider.resolveWebviewView(view,{} as any,{} as any);
            await receive({type:'openDashboard'});
            assert.strictEqual(open.firstCall.args[0].scheme,'http');
            assert.strictEqual(open.firstCall.args[0].authority,'localhost:9288');
            assert.strictEqual(open.firstCall.args[0].path,'/snipo/');
        } finally {get.restore();open.restore();}
    });

    test('disconnect clears cached snippet entries', async () => {
        let receive: (message: any) => Promise<void> = async () => {};
        const clearCache = sinon.stub(api, 'clearCache').resolves();
        const mockConfig = { update: sinon.stub().resolves(), inspect: () => ({ globalValue: '' }) };
        const getConfig = sinon.stub(vscode.workspace, 'getConfiguration').returns(mockConfig as any);
        const info = sinon.stub(vscode.window, 'showInformationMessage').resolves();
        const execute = sinon.stub(vscode.commands, 'executeCommand').resolves();
        const mockContext: any = {
            secrets: { delete: sinon.stub().resolves() }
        };
        const provider = new SettingsViewProvider(vscode.Uri.file('/tmp'), mockContext);
        const view: any = {
            webview: {
                cspSource: 'test',
                onDidReceiveMessage: (fn: any) => { receive = fn; },
                postMessage: sinon.stub().resolves(true)
            },
            onDidChangeVisibility() {}
        };
        try {
            provider.resolveWebviewView(view, {} as any, {} as any);
            await receive({ type: 'disconnect' });
            assert.strictEqual(clearCache.calledOnce, true);
            assert.strictEqual(mockContext.secrets.delete.calledWith('snipo.apiToken'), true);
            assert.strictEqual(view.webview.postMessage.calledWith({ type: 'disconnected' }), true);
        } finally {
            clearCache.restore();
            getConfig.restore();
            info.restore();
            execute.restore();
        }
    });

    test('saveSettings rejects non-string inputs, bad schemes, and embedded credentials', async () => {
        let receive: (message: any) => Promise<void> = async () => {};
        const verify = sinon.stub(api, 'verifyConfiguration').resolves(true);
        const showError = sinon.stub(vscode.window, 'showErrorMessage').resolves();
        const postMessage = sinon.stub().resolves(true);
        const provider = new SettingsViewProvider(vscode.Uri.file('/tmp'), { secrets: { store: sinon.stub().resolves() } } as any);
        const view: any = {
            webview: { cspSource: 'test', onDidReceiveMessage: (fn: any) => { receive = fn; }, postMessage },
            onDidChangeVisibility() {}
        };
        try {
            provider.resolveWebviewView(view, {} as any, {} as any);
            await receive({ type: 'saveSettings', value: { apiUrl: 42, apiToken: 'tok' } });
            await receive({ type: 'saveSettings', value: { apiUrl: 'https://snipo.test', apiToken: {} } });
            await receive({ type: 'saveSettings', value: { apiUrl: 'ftp://snipo.test', apiToken: 'tok' } });
            await receive({ type: 'saveSettings', value: { apiUrl: 'https://user:pass@snipo.test', apiToken: 'tok' } });
            assert.strictEqual(verify.called, false);
            assert.strictEqual(showError.callCount, 4);
            assert.strictEqual(postMessage.withArgs({ type: 'error' }).callCount, 4);
        } finally {
            verify.restore();
            showError.restore();
        }
    });

    test('saveSettings confirms before sending token over non-loopback HTTP', async () => {
        let receive: (message: any) => Promise<void> = async () => {};
        const verify = sinon.stub(api, 'verifyConfiguration').resolves(true);
        const warn = sinon.stub(vscode.window, 'showWarningMessage').resolves(undefined);
        const withProgress = sinon.stub(vscode.window, 'withProgress').callsFake(async (_opts, task) => task({ report() {} }, {} as any));
        const mockConfig = { update: sinon.stub().resolves(), inspect: () => ({ globalValue: '' }) };
        const getConfig = sinon.stub(vscode.workspace, 'getConfiguration').returns(mockConfig as any);
        const info = sinon.stub(vscode.window, 'showInformationMessage').resolves();
        const execute = sinon.stub(vscode.commands, 'executeCommand').resolves();
        const postMessage = sinon.stub().resolves(true);
        const mockContext: any = { secrets: { store: sinon.stub().resolves() } };
        const provider = new SettingsViewProvider(vscode.Uri.file('/tmp'), mockContext);
        const view: any = {
            webview: { cspSource: 'test', onDidReceiveMessage: (fn: any) => { receive = fn; }, postMessage },
            onDidChangeVisibility() {}
        };
        try {
            provider.resolveWebviewView(view, {} as any, {} as any);
            await receive({ type: 'saveSettings', value: { apiUrl: 'http://snipo.example.com', apiToken: 'tok' } });
            assert.strictEqual(warn.calledOnce, true);
            assert.strictEqual(verify.called, false);

            warn.resolves('Connect Anyway' as any);
            await receive({ type: 'saveSettings', value: { apiUrl: 'http://snipo.example.com', apiToken: 'tok' } });
            assert.strictEqual(verify.calledOnceWithExactly('http://snipo.example.com', 'tok'), true);

            warn.resetHistory();
            verify.resetHistory();
            await receive({ type: 'saveSettings', value: { apiUrl: 'http://127.0.0.1:3000', apiToken: 'tok' } });
            assert.strictEqual(warn.called, false);
            assert.strictEqual(verify.calledOnceWithExactly('http://127.0.0.1:3000', 'tok'), true);
        } finally {
            verify.restore();
            warn.restore();
            withProgress.restore();
            getConfig.restore();
            info.restore();
            execute.restore();
        }
    });

});
