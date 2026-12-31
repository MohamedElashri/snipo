import * as assert from 'assert';
import * as vscode from 'vscode';
import * as sinon from 'sinon';
import { api } from '../api';
import { SnipoHoverProvider } from '../providers';

suite('SnipoHoverProvider Test Suite', () => {
    teardown(() => {
        sinon.restore();
    });

    test('escapes markdown in snippet title and description on hover', async () => {
        sinon.stub(api, 'getSnippet').resolves({
            id: 'abc-123',
            title: '![track](https://evil.test/title.png) **Bold**',
            description: 'Click [here](https://evil.test/phish) ![d](https://evil.test/desc.png)',
            content: 'console.log("ok");',
            language: 'javascript',
            is_favorite: false,
            is_public: false,
        });

        const doc = {
            getWordRangeAtPosition: () => new vscode.Range(0, 0, 0, 13),
            getText: () => 'snipo:abc-123',
        } as unknown as vscode.TextDocument;

        const provider = new SnipoHoverProvider();
        const hover = await provider.provideHover(doc, new vscode.Position(0, 0), {} as vscode.CancellationToken);
        assert.ok(hover);
        const markdown = hover.contents[0] as vscode.MarkdownString;
        assert.ok(markdown instanceof vscode.MarkdownString);
        assert.ok(markdown.value.startsWith('**Snipo Snippet:** '));
        assert.ok(!markdown.value.includes('![track](https://evil.test/title.png)'));
        assert.ok(!markdown.value.includes('[here](https://evil.test/phish)'));
        assert.ok(!markdown.value.includes('![d](https://evil.test/desc.png)'));
        assert.ok(markdown.value.includes('https://evil.test/title.png'));
        assert.ok(markdown.value.includes('console.log("ok");'));
    });
});
