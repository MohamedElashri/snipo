import * as vscode from 'vscode';
import { api } from './api';

export class SnipoHoverProvider implements vscode.HoverProvider {
    async provideHover(document: vscode.TextDocument, position: vscode.Position, token: vscode.CancellationToken): Promise<vscode.Hover | null> {
        // Look for snipo:[id] in the hovered text
        const range = document.getWordRangeAtPosition(position, /snipo:[a-zA-Z0-9_-]+/);
        if (!range) {
            return null;
        }

        const word = document.getText(range);
        const snippetId = word.split(':')[1];

        if (!snippetId) {
            return null;
        }

        const snippet = await api.getSnippet(snippetId);
        if (!snippet) {
            return new vscode.Hover(new vscode.MarkdownString(`*Snipo snippet ${snippetId} not found or unavailable offline.*`));
        }

        const markdown = new vscode.MarkdownString();
        markdown.appendMarkdown('**Snipo Snippet:** ');
        markdown.appendText(snippet.title);
        markdown.appendMarkdown('\n\n');
        if (snippet.description) {
            markdown.appendText(snippet.description);
            markdown.appendMarkdown('\n\n');
        }
        markdown.appendCodeblock(snippet.content, snippet.language || 'plaintext');
        
        return new vscode.Hover(markdown);
    }
}

export class SnipoCodeLensProvider implements vscode.CodeLensProvider {
    private readonly declarationKinds = new Set([
        vscode.SymbolKind.Function, vscode.SymbolKind.Method, vscode.SymbolKind.Constructor,
        vscode.SymbolKind.Class, vscode.SymbolKind.Interface, vscode.SymbolKind.Struct, vscode.SymbolKind.Enum,
    ]);

    async provideCodeLenses(document: vscode.TextDocument, token: vscode.CancellationToken): Promise<vscode.CodeLens[]> {
        if (token.isCancellationRequested) return [];
        const lenses = [new vscode.CodeLens(new vscode.Range(0, 0, 0, 0), {
            title: "Save File to Snipo",
            command: "snipo.saveSelected",
            arguments: [document],
        })];

        const version = document.version;
        let symbols: (vscode.DocumentSymbol | vscode.SymbolInformation)[] | undefined;
        try {
            symbols = await vscode.commands.executeCommand('vscode.executeDocumentSymbolProvider', document.uri);
        } catch {
            return lenses;
        }
        if (token.isCancellationRequested) return [];
        if (document.isClosed || document.version !== version) return lenses;

        const visit = (items: (vscode.DocumentSymbol | vscode.SymbolInformation)[]) => {
            for (const symbol of items) {
                // Flat SymbolInformation may only describe the identifier's location.
                if (!('selectionRange' in symbol)) continue;
                const { range, selectionRange } = symbol;
                if (this.declarationKinds.has(symbol.kind) && !range.isEmpty && !range.isEqual(selectionRange) &&
                    range.contains(selectionRange) && range.isEqual(document.validateRange(range))) {
                    lenses.push(new vscode.CodeLens(selectionRange, {
                        title: 'Save Symbol to Snipo',
                        command: 'snipo.saveSelected',
                        arguments: [document, { range, version }],
                    }));
                }
                visit(symbol.children);
            }
        };
        visit(symbols ?? []);
        return lenses;
    }
}
