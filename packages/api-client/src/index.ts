export interface Snippet {
  id: string;
  kind?: 'note' | 'snippet';
  revision?: number;
  title: string;
  description: string;
  content: string;
  language: string;
  is_favorite: boolean;
  is_public: boolean;
  folder_id?: number;
  folders?: Folder[];
  is_archived?: boolean;
  expires_at?: string | null;
  tags?: Tag[];
  files?: SnippetFile[];
  template_origin?: TemplateOrigin;
}

export type SnippetWrite = Omit<Partial<Snippet>, 'tags'> & { tags?: string[] };

export interface SnippetFile {
  id: number;
  filename: string;
  content: string;
  language: string;
}

export interface Tag {
  id: number;
  name: string;
  color: string;
}

export interface Folder {
  id: number;
  name: string;
  parent_id?: number;
  children?: Folder[];
}

export interface TemplateOrigin {
  id: string;
  revision: number;
  name: string;
}

export interface TemplateSummary {
  id: string;
  revision: number;
  name: string;
  purpose: string;
  filenames: string[];
  favorite: boolean;
}

export interface TemplateField {
  key: string;
  label: string;
  help?: string;
  type: 'text' | 'multiline' | 'number' | 'choice' | 'toggle' | 'date';
  required?: boolean;
  default?: string;
  choices?: string[];
  source?: 'selection' | 'page_title' | 'url';
}

export interface Template {
  id: string;
  revision: number;
  definition: {
    name: string;
    purpose: string;
    fields: TemplateField[] | null;
    presets?: { name: string; values: Record<string, string> }[];
  };
}

export interface TemplateDraft {
  title: string;
  description: string;
  content: string;
  language: string;
  files: Omit<SnippetFile, 'id'>[];
  tags?: string[];
  folder_id?: number;
  is_public: boolean;
  template_origin: TemplateOrigin;
}

export interface SnipoApiOptions {
  baseURL: string;
  token?: string;
}

export interface NoteTarget {
  kind?: 'note' | 'snippet';
  language?: 'markdown' | 'plaintext';
  snippet_id: string;
  title: string;
  file_id?: number;
  filename?: string;
  folder_path?: string;
}

export interface NoteTargets {
  targets: NoteTarget[];
  has_more: boolean;
}

function normalizeBaseURL(url: string): string {
  const trimmed = url.trim();
  let end = trimmed.length;
  while (end > 0 && trimmed.charCodeAt(end - 1) === 47) {
    end--;
  }
  return trimmed.slice(0, end);
}

export class SnipoClient {
  private baseURL: string;
  private token?: string;

  constructor(options: SnipoApiOptions) {
    this.baseURL = normalizeBaseURL(options.baseURL);
    this.token = options.token;
  }

  updateToken(token?: string) {
    this.token = token;
  }

  updateBaseURL(url: string) {
    this.baseURL = normalizeBaseURL(url);
  }

  private async request<T>(endpoint: string, options: RequestInit & { params?: Record<string, any>; timeout?: number } = {}): Promise<T> {
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      ...((options.headers as Record<string, string>) || {})
    };
    if (this.token) {
      headers['Authorization'] = `Bearer ${this.token}`;
    }

    const base = new URL(this.baseURL);
    if (!['http:', 'https:'].includes(base.protocol) || base.username || base.password) {
      throw new Error('API requests must use an HTTP or HTTPS Snipo URL without credentials');
    }
    const destination = new URL(endpoint.startsWith('http') ? endpoint : `${this.baseURL}${endpoint}`);
    if (destination.origin !== base.origin || destination.username || destination.password) {
      throw new Error('API requests must stay on the configured Snipo origin');
    }
    const basePath = base.pathname.replace(/\/+$/, '');
    if (basePath && destination.pathname !== basePath && !destination.pathname.startsWith(`${basePath}/`)) {
      throw new Error('API requests must stay within the configured Snipo base path');
    }
    if (options.params) {
      for (const [k, v] of Object.entries(options.params)) {
        if (v !== undefined) destination.searchParams.append(k, String(v));
      }
    }
    const url = destination.toString();

    // Bound every request, including response-body reads, and preserve caller cancellation.
    const { params: _params, timeout = 30000, signal, ...init } = options;
    const controller = new AbortController();
    const abort = () => controller.abort(signal?.reason);
    if (signal?.aborted) abort();
    else signal?.addEventListener('abort', abort, { once: true });
    const timer = setTimeout(() => controller.abort(new DOMException('Request timed out', 'TimeoutError')), timeout);
    try {
      const response = await fetch(url, { ...init, headers, signal: controller.signal, redirect: 'error' });
      if (!response.ok) {
        let errData = {};
        try { errData = await response.json(); } catch(e) {}
        const error: any = new Error(`Request failed with status ${response.status}`);
        error.response = { status: response.status, data: errData };
        error.name = 'SnipoApiError';
        throw error;
      }
      if (response.status === 204) {
        return {} as T;
      }
      return await response.json();
    } finally {
      clearTimeout(timer);
      signal?.removeEventListener('abort', abort);
    }
  }

  async getSnippets(query?: string, signal?: AbortSignal, kind?: 'all' | 'note' | 'snippet'): Promise<Snippet[]> {
    const params = { limit: 100, kind, q: query || undefined };
    const response = await this.request<any>(query ? '/api/v1/snippets/search' : '/api/v1/snippets', { 
        params,
        signal 
    });
    return Array.isArray(response) ? response : (response.data || []);
  }

  async getRecentSnippets(): Promise<Snippet[]> {
    const response = await this.request<any>('/api/v1/snippets', { params: { limit: 20, sort: 'updated_at', order: 'desc' } });
    return response.data || [];
  }

  private unwrapSnippet(response: Snippet | { data: Snippet }): Snippet {
    return 'data' in response ? response.data : response;
  }

  async getSnippet(id: string): Promise<Snippet> {
    return this.unwrapSnippet(await this.request<Snippet | { data: Snippet }>(`/api/v1/snippets/${encodeURIComponent(id)}`));
  }

  async createSnippet(data: Partial<Snippet> | TemplateDraft): Promise<Snippet> {
    return this.unwrapSnippet(await this.request<Snippet | { data: Snippet }>('/api/v1/snippets', { method: 'POST', body: JSON.stringify(data) }));
  }

  async getNoteTargets(query = '', page = 1, kind?: 'note' | 'snippet'): Promise<NoteTargets> {
    const response = await this.request<{ data: NoteTargets }>('/api/v1/snippets/note-targets', {
      params: { q: query, page, kind }
    });
    return response.data;
  }

  async appendNote(id: string, content: string, fileID?: number, language?: 'markdown' | 'plaintext', requestID?: string): Promise<void> {
    await this.request<void>(`/api/v1/snippets/${encodeURIComponent(id)}/append`, {
      method: 'POST',
      body: JSON.stringify({ content, file_id: fileID, language, request_id: requestID }),
    });
  }

  async updateSnippet(id: string, data: SnippetWrite): Promise<Snippet> {
    return this.unwrapSnippet(await this.request<Snippet | { data: Snippet }>(`/api/v1/snippets/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(data) }));
  }

  async deleteSnippet(id: string): Promise<void> {
    await this.request<void>(`/api/v1/snippets/${encodeURIComponent(id)}`, { method: 'DELETE' });
  }

  async listTemplates(): Promise<TemplateSummary[] | null> {
    const items: TemplateSummary[] = [];
    for (let page = 1; ; page++) {
      try {
        const response = await this.request<{ data: TemplateSummary[]; pagination: { totalPages: number } }>(
          '/api/v1/templates', { params: { page, limit: 100 } }
        );
        items.push(...response.data);
        if (page >= response.pagination.totalPages) return items;
      } catch (error: any) {
        if (page === 1 && error.response?.status === 404) return null;
        throw error;
      }
    }
  }

  async getTemplate(id: string, revision: number): Promise<Template> {
    const response = await this.request<{ data: Template }>(
      `/api/v1/templates/${encodeURIComponent(id)}`, { params: { revision } }
    );
    return response.data;
  }

  async renderTemplate(id: string, revision: number, values: Record<string, string>): Promise<TemplateDraft> {
    const response = await this.request<{ data: TemplateDraft }>(
      `/api/v1/templates/${encodeURIComponent(id)}/render`,
      { method: 'POST', body: JSON.stringify({ revision, values }) }
    );
    return response.data;
  }

  private async getCollection<T>(path: string, params?: Record<string, string | boolean>): Promise<T[]> {
    const response = await this.request<T[] | { data: T[] | null }>(path, { params });
    return Array.isArray(response) ? response : response?.data ?? [];
  }

  async getTags(): Promise<Tag[]> {
    return this.getCollection<Tag>('/api/v1/tags');
  }

  async getFolders(): Promise<Folder[]> {
    return this.getCollection<Folder>('/api/v1/folders', { tree: true });
  }

  // Fetch-like client wrapper for backward compatibility with existing extensions
  public client = {
    get: async (url: string, config?: any) => {
      const data = await this.request<any>(url, { method: 'GET', ...config });
      return { data, status: 200 };
    },
    post: async (url: string, body?: any, config?: any) => {
      const data = await this.request<any>(url, { method: 'POST', body: JSON.stringify(body), ...config });
      return { data, status: 200 };
    },
    put: async (url: string, body?: any, config?: any) => {
      const data = await this.request<any>(url, { method: 'PUT', body: JSON.stringify(body), ...config });
      return { data, status: 200 };
    },
    delete: async (url: string, config?: any) => {
      const data = await this.request<any>(url, { method: 'DELETE', ...config });
      return { data, status: 200 };
    },
    defaults: {
      headers: { common: {} as any },
      baseURL: ''
    }
  };
}
