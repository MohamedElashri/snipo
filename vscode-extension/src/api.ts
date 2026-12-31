import { createHash } from 'node:crypto';
import * as vscode from 'vscode';
import { SnipoClient, Snippet, SnippetWrite, Tag, Folder, TemplateDraft } from '@snipo/api-client';

export function normalizeServerURL(value: string): string {
    const url = value.trim();
    if (!url || /^[a-z][a-z\d+.-]*:\/\//i.test(url)) return url;
    const local = /^(localhost|127\.0\.0\.1|\[::1\])(:|\/|$)/i.test(url);
    return `${local ? 'http' : 'https'}://${url}`;
}

export function isLoopbackHostname(hostname: string): boolean {
    const host = hostname.toLowerCase();
    return host === 'localhost' || host === '127.0.0.1' || host === '::1' || host === '[::1]';
}

export function validateServerURL(value: string): { url: URL; normalized: string } {
    if (typeof value !== 'string') {
        throw new Error('Server URL must be a string.');
    }
    const normalized = normalizeServerURL(value);
    let url: URL;
    try {
        url = new URL(normalized);
    } catch {
        throw new Error('Invalid server URL.');
    }
    if (url.protocol !== 'http:' && url.protocol !== 'https:') {
        throw new Error('Server URL must use http:// or https://.');
    }
    if (url.username || url.password) {
        throw new Error('Server URL must not include embedded credentials.');
    }
    return { url, normalized };
}

function isSnippetListResponse(body: any): boolean {
    if (Array.isArray(body?.data)) return true;
    const pagination = body?.pagination;
    // The Snipo list API uses null for an empty library.
    return body?.data === null &&
        pagination?.page === 1 &&
        pagination?.limit === 1 &&
        pagination?.total === 0;
}

// Repository/workspace settings must never redirect a token from SecretStorage.
export function configuredServerURL(): string {
    const setting = vscode.workspace.getConfiguration('snipo').inspect<string>('apiUrl');
    return normalizeServerURL(setting?.globalValue ?? setting?.defaultValue ?? '');
}

function isNetworkError(error: any): boolean {
    return !error.response && (error instanceof TypeError || error.code === 'ECONNREFUSED' ||
        /Network Error|Failed to fetch|fetch failed|NetworkError/i.test(error.message || ''));
}

function refreshSidebar(): void {
    for (const command of ['snipo.refreshTree', 'snipo.refreshTagsTree']) {
        void vscode.commands.executeCommand(command).then(undefined, error => console.error('Sidebar refresh failed', error));
    }
}

// Extending types if necessary for VSCode specific properties, though we can cast
export interface VSTag extends Tag {
    snippet_count?: number;
}

export interface VSFolder extends Folder {
    icon?: string;
    snippet_count?: number;
    children?: VSFolder[];
}

type LoadedSnippet = Snippet & { deleted_at?: string | null };

export type PickerSnippet = Snippet & { is_summary?: boolean; preview?: string; preview_filename?: string };

const searchPageSize = 20;

export class NoteConflictError extends Error {}

function buildCacheScope(apiUrl: string, apiToken?: string): string {
    const normalizedUrl = (apiUrl || '').replace(/\/+$/, '');
    const tokenDigest = apiToken
        ? createHash('sha256').update(apiToken).digest('hex').slice(0, 16)
        : '';
    return JSON.stringify([normalizedUrl, tokenDigest]);
}

function isCacheKey(key: string): boolean {
    return key.startsWith('["snipo-cache",');
}

export class SnipoAPI {
    private client: SnipoClient;
    private context?: vscode.ExtensionContext;
    private cacheScope: string | null = null;

    private cacheKey(key: string): string {
        return JSON.stringify(['snipo-cache', this.cacheScope ?? '', key]);
    }

    async clearCache(): Promise<void> {
        if (!this.context || typeof this.context.globalState.keys !== 'function') return;
        for (const key of [...this.context.globalState.keys()]) {
            if (isCacheKey(key)) {
                await this.context.globalState.update(key, undefined);
            }
        }
    }

    constructor() {
        this.client = new SnipoClient({ baseURL: '' });
    }

    async init(context: vscode.ExtensionContext) {
        this.context = context;
        await this.updateConfig();

        context.subscriptions.push(vscode.workspace.onDidChangeConfiguration(async e => {
            if (e.affectsConfiguration('snipo.apiUrl')) {
                await this.updateConfig();
            }
        }));

        context.subscriptions.push(context.secrets.onDidChange(async e => {
            if (e.key === 'snipo.apiToken') {
                await this.updateConfig();
            }
        }));
    }

    private async updateConfig() {
        const apiUrl = configuredServerURL();
        let apiToken = undefined;
        
        if (this.context) {
            apiToken = await this.context.secrets.get('snipo.apiToken');
        }

        const previousScope = this.cacheScope;
        const nextScope = buildCacheScope(apiUrl, apiToken);
        this.cacheScope = nextScope;
        this.client.updateBaseURL(apiUrl || '');
        this.client.updateToken(apiToken);

        if (previousScope !== null && previousScope !== nextScope) {
            await this.clearCache();
        }
    }

    async isConfigured(): Promise<boolean> {
        const apiUrl = configuredServerURL();
        let apiToken = undefined;
        if (this.context) {
            apiToken = await this.context.secrets.get('snipo.apiToken');
        } else {
            console.warn('isConfigured called before SnipoAPI was initialized with a context.');
            return false;
        }
        return !!(apiUrl && apiToken);
    }

    async verifyConfiguration(apiUrl: string, apiToken: string): Promise<boolean> {
        if (typeof apiUrl !== 'string' || typeof apiToken !== 'string') {
            return false;
        }
        let normalized: string;
        try {
            normalized = validateServerURL(apiUrl).normalized;
        } catch {
            return false;
        }
        const trimmedToken = apiToken.trim();
        if (!trimmedToken) {
            return false;
        }
        try {
            const tempClient = new SnipoClient({
                baseURL: normalized,
                token: trimmedToken
            });
            // Try fetching a single snippet to verify the API token
            const response = await tempClient.client.get('/api/v1/snippets', { params: { limit: 1 }, timeout: 5000 });
            return response.status === 200 && isSnippetListResponse(response.data);
        } catch (error) {
            console.error('Configuration verification failed:', error);
            return false;
        }
    }

    async getSnippets(query: string = '', isFavorite?: boolean, tagId?: number, folderId?: number, kind?: 'note' | 'all', signal?: AbortSignal): Promise<Snippet[]> {
        let cacheKey = `snippets_all_${isFavorite}`;
        if (tagId) cacheKey = `snippets_tag_${tagId}`;
        if (folderId) cacheKey = `snippets_folder_${folderId}`;
        cacheKey = this.cacheKey(kind ? `${kind}_${cacheKey}` : cacheKey);
        const scope = this.cacheScope;

        try {
            const params: Record<string, string | number | boolean> = { limit: 50 };
            if (kind) params.kind = kind;
            if (query) params.q = query;
            if (isFavorite !== undefined) params.favorite = isFavorite;
            if (tagId !== undefined) params.tag_ids = tagId;
            if (folderId !== undefined) params.folder_ids = folderId;

            const data: Snippet[] = [];
            let page = 1;
            let totalPages = 1;
            do {
                if (signal?.aborted || scope !== this.cacheScope) return [];
                const response = await this.client.client.get('/api/v1/snippets', { params: { ...params, page }, signal });
                if (signal?.aborted || scope !== this.cacheScope) return [];
                data.push(...(response.data.data || []));
                totalPages = response.data.pagination?.totalPages || 1;
                page++;
            } while (page <= totalPages);
            
            // Cache full lists (not search queries)
            if (this.context && !query) {
                await this.context.globalState.update(cacheKey, data);
            }
            return data;
        } catch (error: any) {
            if (signal?.aborted || scope !== this.cacheScope) return [];
            console.error('Error fetching snippets', error);
            if (error.response?.status === 401) {
                vscode.window.showErrorMessage('Snipo API Token is invalid. Please update it in settings.');
            } else if (isNetworkError(error)) {
                vscode.window.showErrorMessage('Failed to connect to Snipo server. Showing cached snippets (if any).');
            } else {
                vscode.window.showErrorMessage('Failed to fetch snippets from Snipo');
            }
            
            if (this.context && !query) {
                return this.context.globalState.get<Snippet[]>(cacheKey) || [];
            }
            return [];
        }
    }

    async searchSnippets(query: string, page = 1, signal?: AbortSignal, kind?: 'note'): Promise<{ items: PickerSnippet[]; hasMore: boolean } | null> {
        const cacheKey = this.cacheKey(kind ? 'note_snippets_all_undefined' : 'snippets_all_undefined');
        const scope = this.cacheScope;
        try {
            if (signal?.aborted) return null;
            const response = await this.client.client.get('/api/v1/snippets', {
                params: { q: query, kind: kind ?? 'snippet', page, limit: searchPageSize, view: 'summary' }, signal,
            });
            if (signal?.aborted || scope !== this.cacheScope) return null;
            return { items: response.data.data ?? [], hasMore: page < (response.data.pagination?.totalPages ?? page) };
        } catch (error: any) {
            if (signal?.aborted || scope !== this.cacheScope || error.name === 'AbortError') return null;
            console.error('Error searching snippets', error);
            
            // Offline fallback for search
            if (this.context && isNetworkError(error)) {
                const cached = this.context.globalState.get<PickerSnippet[]>(cacheKey) ?? [];
                const terms = query.toLowerCase().trim().split(/\s+/);
                const matches = cached.filter(snippet => {
                    if (snippet.is_summary) return false;
                    const fields = [snippet.title, snippet.description, snippet.content,
                        ...(snippet.files ?? []).flatMap(file => [file.filename, file.content])].map(value => value?.toLowerCase());
                    return terms.every(term => fields.some(value => value?.includes(term)));
                });
                return { items: matches.slice((page - 1) * searchPageSize, page * searchPageSize), hasMore: matches.length > page * searchPageSize };
            }

            if (error.response?.status === 401) {
                vscode.window.showErrorMessage('Snipo API Token is invalid. Please update it in settings.');
            } else {
                vscode.window.showErrorMessage('Failed to search snippets from Snipo');
            }
            return null;
        }
    }

    async getSnippet(id: string, { offlineFallback }: { offlineFallback?: PickerSnippet | false } = {}): Promise<LoadedSnippet | null> {
        const scope = this.cacheScope;
        try {
            const snippet = await this.client.getSnippet(id);
            return scope === this.cacheScope ? snippet : null;
        } catch (error: any) {
            if (scope !== this.cacheScope) return null;
            console.error('Error fetching snippet', error);
            // Offline fallback
            if (offlineFallback !== false && isNetworkError(error)) {
                const fallback = offlineFallback?.is_summary ? undefined : offlineFallback;
                if (fallback?.files?.length) return fallback;

                for (const list of ['snippets_all_undefined', 'note_snippets_all_undefined', 'recent_snippets']) {
                    const cache = this.context?.globalState.get<PickerSnippet[]>(this.cacheKey(list));
                    const found = cache?.find(snippet => snippet.id === id && !snippet.is_summary);
                    if (found) return found;
                }
                return fallback ?? null;
            }
            return null;
        }
    }

    listTemplates() {
        return this.client.listTemplates();
    }

    getTemplate(id: string, revision: number) {
        return this.client.getTemplate(id, revision);
    }

    renderTemplate(id: string, revision: number, values: Record<string, string>) {
        return this.client.renderTemplate(id, revision, values);
    }

    async createSnippet(data: Partial<Snippet> | TemplateDraft): Promise<Snippet | null> {
        try {
            const snippet = await this.client.createSnippet(data);
            refreshSidebar();
            vscode.window.showInformationMessage(snippet.kind === 'note' ? 'Note saved to Snipo.' : 'Snippet created successfully!');
            return snippet;
        } catch (error: any) {
            console.error('Error creating snippet', error);
            if (error.response?.status === 401) {
                vscode.window.showErrorMessage('Snipo API Token is invalid. Please update it in settings.');
            } else {
                const msg = error.response?.data?.error?.message || error.message;
                const details = error.response?.data?.error?.details?.[0]?.message || '';
                const item = 'kind' in data && data.kind === 'note' ? 'note' : 'snippet';
                vscode.window.showErrorMessage(`Failed to create ${item}: ${msg} ${details}`);
            }
            return null;
        }
    }

    async updateSnippet(id: string, data: SnippetWrite): Promise<Snippet | null> {
        try {
            const snippet = await this.client.updateSnippet(id, data);
            refreshSidebar();
            vscode.window.showInformationMessage(snippet.kind === 'note' ? 'Note saved to Snipo.' : 'Snippet updated successfully!');
            return snippet;
        } catch (error: any) {
            const { status, data: response } = error.response ?? {};
            const details = response?.error?.details;
            if (data.kind === 'note') {
                if (status === 409 && response?.error?.code === 'NOTE_CONFLICT') throw new NoteConflictError();
                const converted = status === 400 && response?.error?.code === 'VALIDATION_ERROR' &&
                    Array.isArray(details) && details.some(detail => detail?.field === 'kind');
                if (status === 404 || converted) {
                    vscode.window.showWarningMessage('This note is no longer available as a note. Your draft is still open.');
                    return null;
                }
            }
            console.error('Error updating snippet', error);
            if (error.response?.status === 401) {
                vscode.window.showErrorMessage('Snipo API Token is invalid. Please update it in settings.');
            } else {
                const msg = error.response?.data?.error?.message || error.message;
                const details = error.response?.data?.error?.details?.[0]?.message || '';
                vscode.window.showErrorMessage(`Failed to update snippet: ${msg} ${details}`);
            }
            return null;
        }
    }

    async deleteSnippet(id: string): Promise<boolean> {
        try {
            await this.client.deleteSnippet(id);
            refreshSidebar();
            vscode.window.showInformationMessage('Snippet deleted successfully!');
            return true;
        } catch (error: any) {
            console.error('Error deleting snippet', error);
            if (error.response?.status === 401) {
                vscode.window.showErrorMessage('Snipo API Token is invalid. Please update it in settings.');
            } else {
                vscode.window.showErrorMessage('Failed to delete snippet');
            }
            return false;
        }
    }

    async getRecentSnippets(): Promise<Snippet[]> {
        const cacheKey = this.cacheKey('recent_snippets');
        try {
            const data = await this.client.getRecentSnippets();
            if (this.context) {
                await this.context.globalState.update(cacheKey, data);
            }
            return data;
        } catch (error) {
            console.error('Error fetching recent snippets', error);
            if (this.context) {
                return this.context.globalState.get<Snippet[]>(cacheKey) || [];
            }
            return [];
        }
    }

    async getTags(): Promise<VSTag[]> {
        const cacheKey = this.cacheKey('tags_all');
        try {
            const data = await this.client.getTags();
            if (this.context) {
                await this.context.globalState.update(cacheKey, data);
            }
            return data as VSTag[];
        } catch (error) {
            console.error('Error fetching tags', error);
            if (this.context) {
                return this.context.globalState.get<VSTag[]>(cacheKey) || [];
            }
            return [];
        }
    }

    async getFolders(): Promise<VSFolder[]> {
        const cacheKey = this.cacheKey('folders_all');
        try {
            const data = await this.client.getFolders();
            if (this.context) {
                await this.context.globalState.update(cacheKey, data);
            }
            return data as VSFolder[];
        } catch (error) {
            console.error('Error fetching folders', error);
            if (this.context) {
                return this.context.globalState.get<VSFolder[]>(cacheKey) || [];
            }
            return [];
        }
    }
}

export const api = new SnipoAPI();

export { Snippet };
export type { VSTag as Tag, VSFolder as Folder };
