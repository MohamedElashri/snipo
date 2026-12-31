import { readEditorPreference } from '../modules/editors/index.js';
// Snippets App Alpine component
import { api } from '../modules/api.js';
import { showToast } from '../modules/toast.js';
import {
  highlightAll,
  highlightCode,
  renderMarkdown,
  formatDate,
  formatFileSize,
  getLanguageColor,
  autoResizeInput,
  autoResizeTextarea,
  isArabicText
} from '../utils/helpers.js';
import {
  getFileExtension,
  detectLanguageFromFilename
} from '../utils/ace-utils.js';
import { theme } from '../modules/theme.js';

// Import component mixins
import { sessionMixin } from './snippets/session-mixin.js';
import { workspaceMixin } from './snippets/workspace-mixin.js';
import { noteDraftsMixin } from './snippets/note-drafts.js';
import { notesMixin } from './snippets/notes-mixin.js';
import { editorMixin } from './snippets/editor-mixin.js';
import { fileManagerMixin } from './snippets/file-manager-mixin.js';
import { foldersMixin } from './snippets/folders-mixin.js';
import { tagsMixin } from './snippets/tags-mixin.js';
import { backupMixin } from './snippets/backup-mixin.js';
import { historyMixin } from './snippets/history-mixin.js';
import { draftMixin } from './snippets/draft-mixin.js';
import { settingsMixin } from './snippets/settings-mixin.js';
import { templatesMixin } from './snippets/templates-mixin.js';
import { gistSyncMixin } from './snippets/gist-sync-mixin.js';

export function initSnippetsApp(Alpine) {
  Alpine.data('snippetsApp', () => ({
    // State
    snippets: [],
    tags: [],
    folders: [],
    selectedSnippet: null,
    editingSnippet: {
      id: null,
      title: '',
      description: '',
      content: '',
      language: 'plaintext',
      tags: [],
      folder_id: null,
      is_public: false,
      is_favorite: false,
      files: [{
        id: 0,
        filename: 'snippet.txt',
        content: '',
        language: 'plaintext'
      }]
    },
    activeFileIndex: 0,
    editorHeaderVisible: true,

    fileManagerState: {
      operationInProgress: false,
      editorDirty: false,
      lastSyncedContent: '',
      pendingOperation: null
    },

    filter: {
      query: '',
      kind: 'all',
      tagId: null,
      folderId: null,
      language: '',
      isFavorite: null,
      isArchived: null,
      isDeleted: null
    },

    pagination: { page: 1, limit: 20, total: 0, totalPages: 0 },
    totalSnippets: 0,
    noteLayout: ['grid', 'compact'].includes(localStorage.getItem('snipo-note-layout')) ? localStorage.getItem('snipo-note-layout') : 'list',
    favoritesCount: 0,
    loading: true,
    loadError: '',
    listRequest: 0,
    restoringUrl: false,
    viewMode: localStorage.getItem('snipo-view-mode') === 'list' ? 'list' : 'grid',
    density: localStorage.getItem('snipo-density') === 'compact' ? 'compact' : 'comfortable',
    sortBy: localStorage.getItem('snipo-sort-by') || 'updated_at',
    showEditor: false,
    isEditing: false,
    showDeleteModal: false,
    deleteTarget: null,
    deleteFromGist: false,
    showSearchHelp: false,

    foldersCollapsed: false,
    tagsCollapsed: false,

    codeEditor: null,
    editorEngine: readEditorPreference(),
    activeEditorEngine: 'ace',
    editorRequest: 0,
    editorLoading: false,
    editorIgnoreChange: false,
    settings: { archive_enabled: false, history_enabled: true, trash_enabled: true },

    // Lifecycle
    async init() {
      this.initSidebarResize();
      this.initSessionGuard();
      this._editorTheme = () => this.applyEditorSettings();
      window.addEventListener('snipo-theme-change', this._editorTheme);
      this._beforeUnload = () => this.saveDraft();
      window.addEventListener('beforeunload', this._beforeUnload);
      this.$nextTick(() => {
        this._editorResize = new ResizeObserver(() => this.codeEditor?.resize());
        const editor = this.$root.querySelector('.editor-container');
        if (editor) this._editorResize.observe(editor);
      });
      await Promise.all([
        this.loadTotalCount(),
        this.loadTags(),
        this.loadFolders(),
        this.loadFavoritesCount(),
        this.loadSettings(),
        this.loadGistConfig(),
        this.loadGistMappings()
      ]);

      this.loading = false;
      this.$nextTick(() => highlightAll());

      await this.restoreFromUrl();
      this._popstate = () => this.restoreFromUrl();
      window.addEventListener('popstate', this._popstate);
      this.loadDraft();

      // Verify gist mappings in background (removes stale mappings for deleted gists)
      this.verifyGistMappings();
    },

    destroy() {
      this.destroySessionGuard();
      this._editorResize?.disconnect();
      window.removeEventListener('snipo-theme-change', this._editorTheme);
      window.removeEventListener('beforeunload', this._beforeUnload);
      window.removeEventListener('popstate', this._popstate);
      clearTimeout(this.autoSaveTimeout);
      this.destroyCodeEditor();
    },

    // Core methods
    async loadSnippets() {
      const params = new URLSearchParams();
      params.set('page', this.pagination.page);
      params.set('limit', this.pagination.limit);
      params.set('view', 'summary');
      params.set('kind', this.filter.kind);

      // Handle sorting
      if (this.sortBy) {
        if (this.sortBy === 'title_desc') {
          params.set('sort', 'title');
          params.set('order', 'desc');
        } else if (this.sortBy === 'title') {
          params.set('sort', 'title');
          params.set('order', 'asc');
        } else {
          params.set('sort', this.sortBy);
        }
      }

      if (this.filter.query) params.set('q', this.filter.query);
      if (this.filter.tagId) params.set('tag_ids', this.filter.tagId);
      if (this.filter.folderId) params.set('folder_ids', this.filter.folderId);
      if (this.filter.language) params.set('language', this.filter.language);
      if (this.filter.isFavorite !== null) params.set('favorite', this.filter.isFavorite);
      if (this.filter.isArchived !== null) params.set('is_archived', this.filter.isArchived);
      if (this.filter.isDeleted !== null) params.set('is_deleted', this.filter.isDeleted);

      void this.loadFolderOverview(this.filter.folderId);
      const request = ++this.listRequest;
      this.loading = true;
      this.loadError = '';
      try {
        const result = await api.get(`/api/v1/snippets?${params}`);
        if (request !== this.listRequest) return;
        if (!result || result.error) throw new Error(result?.error?.message || 'Unable to load your library.');
        if (result) {
          this.snippets = result.data || [];
          this.pagination = result.pagination || this.pagination;
        }
      } catch (error) {
        if (request === this.listRequest) this.loadError = error.message || 'Unable to load your library.';
      } finally {
        if (request === this.listRequest) this.loading = false;
      }
    },

    async loadTags() {
      const result = await api.get('/api/v1/tags');
      if (result) this.tags = result || [];
    },

    async loadFolders() {
      const result = await api.get('/api/v1/folders?tree=true');
      if (result) this.folders = result || [];
    },

    async loadSettings() {
      const result = await api.get('/api/v1/settings');
      if (result && !result.error) {
        this.settings = result;
        // Cache settings for theme updates
        try {
          sessionStorage.setItem('snipo-settings', JSON.stringify(result));
        } catch (e) {
          // Ignore storage errors
        }
        // Apply markdown font size
        this.applyMarkdownFontSize();
        // Apply custom CSS if it exists
        if (result.custom_css) {
          theme.applyCustomCSS(result.custom_css);
        }
      }
    },

    async loadTotalCount() {
      const result = await api.get('/api/v1/snippets?kind=all&limit=1&view=summary');
      if (result?.pagination) this.totalSnippets = result.pagination.total;
    },

    async loadFavoritesCount() {
      const result = await api.get('/api/v1/snippets?kind=all&favorite=true&limit=1&view=summary');
      if (result && result.pagination) {
        this.favoritesCount = result.pagination.total;
      }
    },

    async search() {
      if (this.showEditor && window.matchMedia?.('(max-width: 900px)').matches) this.cancelEdit();
      this.pagination.page = 1;
      await this.loadSnippets();
      this.updateUrl(this.showEditor ? { snippet: this.editingSnippet?.id, edit: this.isEditing } : {});
    },

    async filterByTag(tagId) {
      if (!this.prepareLibraryNavigation()) return;
      this.filter.kind = 'all';
      this.filter.language = '';
      this.filter.isArchived = null;
      this.filter.isDeleted = null;
      this.filter.tagId = tagId;
      this.filter.folderId = null;
      this.filter.isFavorite = null;
      this.pagination.page = 1;
      await this.loadSnippets();
      this.updateUrl({ tag: tagId });
    },

    async filterByFolder(folderId) {
      if (!this.prepareLibraryNavigation()) return;
      this.filter.kind = 'all';
      this.filter.language = '';
      this.filter.isArchived = null;
      this.filter.isDeleted = null;
      this.filter.folderId = folderId;
      this.filter.tagId = null;
      this.filter.isFavorite = null;
      this.pagination.page = 1;
      await this.loadSnippets();
      this.updateUrl({ folder: folderId });
    },

    async clearFilters(kind = 'all') {
      if (!this.prepareLibraryNavigation()) return;
      this.filter = { query: '', kind, tagId: null, folderId: null, language: '', isFavorite: null, isArchived: null, isDeleted: null };
      this.pagination.page = 1;
      await this.loadSnippets();
      this.updateUrl({});
    },

    async showFavorites() {
      if (!this.prepareLibraryNavigation()) return;
      this.filter.kind = 'all';
      this.filter.language = '';
      this.filter.isArchived = null;
      this.filter.isDeleted = null;
      this.filter.isFavorite = true;
      this.filter.tagId = null;
      this.filter.folderId = null;
      this.pagination.page = 1;
      await this.loadSnippets();
      this.updateUrl({ favorites: true });
    },

    async showArchive() {
      if (!this.prepareLibraryNavigation()) return;
      this.filter.kind = 'all';
      this.filter.language = '';
      this.filter.isArchived = true;
      this.filter.isDeleted = null;
      this.filter.tagId = null;
      this.filter.folderId = null;
      this.filter.isFavorite = null;
      this.pagination.page = 1;
      await this.loadSnippets();
      this.updateUrl();
    },

    async showTrash() {
      if (!this.prepareLibraryNavigation()) return;
      this.filter.kind = 'all';
      this.filter.language = '';
      this.filter.isDeleted = true;
      this.filter.isArchived = null;
      this.filter.tagId = null;
      this.filter.folderId = null;
      this.filter.isFavorite = null;
      this.pagination.page = 1;
      await this.loadSnippets();
      this.updateUrl({ trash: true });
    },

    setViewMode(mode) {
      if (!['grid', 'list'].includes(mode)) return;
      this.viewMode = mode;
      localStorage.setItem('snipo-view-mode', mode);
    },

    async setSortBy(sort) {
      this.sortBy = sort;
      localStorage.setItem('snipo-sort-by', sort);
      this.pagination.page = 1;
      await this.loadSnippets();
    },

    // URL routing
    updateUrl(params = {}, { replace = false } = {}) {
      if (this.restoringUrl) return;
      const url = new URL(window.location);
      const values = {
        q: this.filter.query, folder: this.filter.folderId, tag: this.filter.tagId,
        language: this.filter.language, kind: this.filter.kind === 'all' ? null : this.filter.kind, favorites: this.filter.isFavorite,
        archive: this.filter.isArchived, trash: this.filter.isDeleted,
        settings: this.showSettings ? this.settingsTab : null, ...params
      };
      if (params.edit && this.isNote && !this.editingSnippet.id) {
        values.note = true;
        values.draft = this.editingSnippet.localDraftId;
      }
      for (const key of ['snippet', 'edit', 'note', 'draft', 'folder', 'tag', 'favorites', 'trash', 'archive', 'q', 'language', 'kind', 'settings']) {
        url.searchParams.delete(key);
        if (values[key]) url.searchParams.set(key, values[key]);
      }
      if (url.href !== window.location.href) {
        if (replace && history.replaceState) history.replaceState({}, '', url);
        else history.pushState({}, '', url);
      }
    },

    async restoreFromUrl() {
      this.restoringUrl = true;
      try {
        this.preserveDraft();
        this.destroyCodeEditor();
        const params = new URLSearchParams(window.location.search);
        this.filter = {
          query: params.get('q') || '', language: params.get('language') || '',
          kind: ['note', 'snippet'].includes(params.get('kind')) ? params.get('kind') : 'all',
          folderId: parseInt(params.get('folder'), 10) || null,
          tagId: parseInt(params.get('tag'), 10) || null,
          isFavorite: params.get('favorites') === 'true' || null,
          isArchived: params.get('archive') === 'true' || null,
          isDeleted: params.get('trash') === 'true' || null
        };
        this.showEditor = false;
        this.isEditing = false;
        this.showSettings = false;
        this.loadDraft();
        await this.loadSnippets();
        const snippetId = params.get('snippet');
        const editing = params.get('edit') === 'true';
        const note = params.get('note') === 'true';
        const draftId = params.get('draft');
        const localDraftId = /^[a-zA-Z0-9_-]+$/.test(draftId || '') ? draftId : undefined;
        const noteDraft = editing && note && !snippetId && this.findNoteDraft({ localDraftId });
        if (noteDraft) {
          this.restoreDraftSnippet(noteDraft);
        } else if (editing && !localDraftId && this.draftSnippet && (this.draftSnippet.id || null) === snippetId &&
            (snippetId || Boolean(this.draftSnippet.newNote || this.draftSnippet.kind === 'note') === note)) {
          this.restoreDraft();
        } else if (snippetId && /^[a-zA-Z0-9_-]+$/.test(snippetId)) {
          await this.viewSnippet({ id: snippetId });
          if (this.showEditor && params.get('edit') === 'true') this.startEditing();
        } else if (editing) this.newSnippet({ note, localDraftId });
        if (params.has('settings')) await this.openSettings(params.get('settings'));
      } finally {
        this.restoringUrl = false;
        if (this.isEditing && this.isNote && !this.editingSnippet.id && !new URL(window.location).searchParams.has('draft')) {
          this.updateUrl({ edit: true }, { replace: true });
        }
      }
    },

    get isNote() {
      return this.editingSnippet?.kind === 'note';
    },

    get noteTitleSuggestion() {
      const body = this.editingSnippet?.content || '';
      const firstLine = body.split(/\r?\n/).find(line => line.trim());
      if (!firstLine) return '';
      const title = this.editingSnippet.language === 'markdown'
        ? firstLine.trim().replace(/^(?:#{1,6}|>|[-*+])\s+/, '')
        : firstLine.trim();
      return Array.from(title).slice(0, 200).join('');
    },

    get libraryLayout() {
      if (this.filter.kind === 'note') return this.noteLayout;
      return this.viewMode === 'grid' ? 'grid' : (this.density === 'compact' ? 'compact' : 'list');
    },

    get scopedLibrary() {
      return this.filter.folderId || this.filter.tagId || this.filter.isFavorite || this.filter.isArchived || this.filter.isDeleted;
    },

    // Computed
    get activeFile() {
      const files = this.editingSnippet?.files || [];
      if (files.length === 0) {
        return {
          id: 0,
          filename: 'main',
          content: this.editingSnippet?.content || '',
          language: this.editingSnippet?.language || 'javascript'
        };
      }
      return files[this.activeFileIndex] || files[0];
    },

    get hasMultipleFiles() {
      return (this.editingSnippet?.files || []).length > 1;
    },

    get flattenedFolders() {
      const result = [];
      const flatten = (folders, depth = 0) => {
        for (const folder of folders) {
          result.push({
            id: folder.id,
            name: folder.name,
            displayName: '  '.repeat(depth) + (depth > 0 ? '└ ' : '') + folder.name
          });
          if (folder.children && folder.children.length > 0) {
            flatten(folder.children, depth + 1);
          }
        }
      };
      flatten(this.folders);
      return result;
    },

    // Helper methods for snippet cards
    async copySnippetFromCard(snippet) {
      try {
        if (snippet.is_summary) {
          snippet = await api.get(`/api/v1/snippets/${snippet.id}`);
          if (!snippet || snippet.error) throw new Error('Could not load snippet');
        }
        // Get content from either legacy content field or first file
        let contentToCopy = snippet.content || '';
        if (!contentToCopy && snippet.files && snippet.files.length > 0) {
          contentToCopy = snippet.files[0].content || '';
        }

        // Check if setting to exclude first line is enabled
        if (this.settings?.exclude_first_line_on_copy) {
          const lines = contentToCopy.split('\n');
          if (lines.length > 1) {
            contentToCopy = lines.slice(1).join('\n');
          }
        }

        await navigator.clipboard.writeText(contentToCopy);
        showToast('Copied to clipboard');
      } catch (err) {
        showToast('Failed to copy', 'error');
      }
    },

    async copyFileFromCard(snippet, file) {
      try {
        if (snippet.is_summary) {
          const full = await api.get(`/api/v1/snippets/${snippet.id}`);
          if (!full || full.error) throw new Error('Could not load snippet');
          file = full.files?.find(candidate => candidate.id === file.id);
          if (!file) throw new Error('File no longer exists');
        }
        let contentToCopy = file.content;

        // Check if setting to exclude first line is enabled
        if (this.settings?.exclude_first_line_on_copy) {
          const lines = contentToCopy.split('\n');
          if (lines.length > 1) {
            contentToCopy = lines.slice(1).join('\n');
          }
        }

        await navigator.clipboard.writeText(contentToCopy);
        showToast(`Copied ${file.filename} to clipboard`);
      } catch (err) {
        showToast('Failed to copy', 'error');
      }
    },

    // CSP-safe helpers (avoid arrow functions, optional chaining, globals, and statements in templates)
    isDemoMode() {
      return Boolean(window.SNIPO_CONFIG && window.SNIPO_CONFIG.demoMode);
    },
    isCompactViewport() {
      return Boolean(window.matchMedia && window.matchMedia('(max-width: 640px)').matches);
    },
    toNumber(value) {
      return Number(value);
    },
    objectKeyCount(obj) {
      return obj ? Object.keys(obj).length : 0;
    },
    restoreCounts() {
      return (this.restoreResult && this.restoreResult.counts) || {};
    },
    restoreErrors() {
      return (this.restoreResult && this.restoreResult.errors) || [];
    },
    paginationEnd() {
      return Math.min(this.pagination.page * this.pagination.limit, this.pagination.total);
    },
    hasAvailableTagSuggestions() {
      return this.tags.some(t => !this.editingSnippet.tags.includes(t.name));
    },
    availableTagSuggestions() {
      return this.tags.filter(t => !this.editingSnippet.tags.includes(t.name)).slice(0, 12);
    },
    activeFolderName() {
      const folder = this.flattenedFolders.find(f => f.id == this.editingSnippet.folder_id);
      return folder ? folder.name : '';
    },
    activeFileLanguage() {
      return (this.activeFile && this.activeFile.language) || this.editingSnippet.language;
    },
    snippetPrimaryLanguage(snippet) {
      return (snippet && snippet.files && snippet.files[0] && snippet.files[0].language) || (snippet && snippet.language) || 'plaintext';
    },
    activeFileContent() {
      return this.activeFile ? (this.activeFile.content ?? this.editingSnippet.content) : this.editingSnippet.content;
    },
    activeFileFilename() {
      return (this.activeFile && this.activeFile.filename) || '';
    },
    renderActiveMarkdown() {
      return this.isNote ? '' : this.renderMarkdown(this.activeFileContent());
    },
    highlightActiveCode() {
      return this.highlightCode(this.activeFileContent() || '', this.activeFileLanguage());
    },
    renderActiveNoteMarkdown() {
      return this.isNote && this.editingSnippet.language === 'markdown' && (!this.isEditing || this.noteMode === 'preview')
        ? this.renderMarkdown(this.editingSnippet.content)
        : '';
    },
    hasEditingContent() {
      return Boolean(this.editingSnippet && this.editingSnippet.content && this.editingSnippet.content.trim());
    },
    watchSnippetTitleResize(el) {
      this.$watch('isEditing', v => {
        if (v) this.$nextTick(() => this.autoResizeTextarea(el));
      });
    },
    watchRenameResize(el) {
      this.$watch('isRenaming', val => {
        if (val) this.$nextTick(() => this.autoResizeInput(el));
      });
    },
    selectSnippetFile(index) {
      this.selectFile(index);
      this.$nextTick(() => this.highlightAll());
    },
    startFilenameRename(refs) {
      this.isRenaming = true;
      this.$nextTick(() => refs.filenameInput.focus());
    },
    focusWhenTokenPasswordOpen(el) {
      this.$nextTick(() => {
        if (this.tokenPasswordAction !== null) el.focus();
      });
    },
    focusWhenDisableLoginOpen(el) {
      this.$nextTick(() => {
        if (this.showDisableLoginPassword) el.focus();
      });
    },
    handleExpirationSelectChange(el, state) {
      if (el.value === '__custom__') {
        state.showCustom = true;
        el.value = '';
      } else {
        state.showCustom = false;
        this.scheduleAutoSave();
      }
    },
    syncDetailsCollapsed(state) {
      if (this.isEditing && !this.isNote) state.collapsed = this.isCompactViewport();
    },
    syncNoteMoreMenu(el) {
      if (this.isEditing || !this.showEditor || !this.isNote || !this.editingSnippet.id) el.open = false;
    },
    closeNoteMoreOnAction(event, el) {
      if (event.target.closest('button')) el.closest('details').open = false;
    },
    tokenPasswordIconStyle() {
      const rgb = this.tokenPasswordAction === 'delete' ? '--snipo-danger-rgb' : '--snipo-primary-rgb';
      return 'width: 40px; height: 40px; border-radius: 50%; background: rgba(var(' + rgb + '), 0.1); display: flex; align-items: center; justify-content: center;';
    },
    gistSyncProgressStyle() {
      const pct = this.gistSyncProgress.total > 0 ? (this.gistSyncProgress.current / this.gistSyncProgress.total * 100) : 0;
      return 'width: ' + pct + '%';
    },
    templateActiveDef() {
      return this.templateView === 'test' ? this.templateForm : (this.templateRecord && this.templateRecord.definition);
    },
    templateActivePresets() {
      const def = this.templateActiveDef();
      return (def && def.presets) || [];
    },
    templateActiveFields() {
      const def = this.templateActiveDef();
      return (def && def.fields) || [];
    },
    templatePresetValue(preset, key) {
      return preset && preset.values && Object.hasOwn(preset.values, key) ? preset.values[key] : '';
    },
    setFieldChoicesFromText(field, text) {
      field.choices = String(text || '').split('\n').map(v => v.trim()).filter(Boolean);
    },
    runTemplatePrepareUse() {
      this.templateAction(() => this.prepareTemplateUse());
    },
    runTemplateSubmit() {
      this.templateAction(() => this.renderTemplate(this.templateView === 'test'));
    },
    templateChoiceOptions(field) {
      return field.type === 'toggle' ? ['true', 'false'] : (field.choices || []);
    },
    isTemplateTextField(field) {
      return !['multiline', 'choice', 'toggle'].includes(field.type);
    },
    formatRevisionDate(value) {
      return new Date(value).toLocaleString();
    },
    templateStarterFiles(starter) {
      return (starter && starter.files ? starter.files : []).map(f => f.filename).join(', ');
    },
    templateConflictName() {
      return (this.templateConflict && this.templateConflict.definition && this.templateConflict.definition.name) || '';
    },
    templateRecordName() {
      return (this.templateRecord && this.templateRecord.definition && this.templateRecord.definition.name) || '';
    },
    templateDialogTitle() {
      const titles = {
        list: this.templateMode === 'picker' ? 'From template' : 'Templates',
        edit: this.templateRecord ? this.templateRecord.definition.name : 'New template',
        use: this.templateRecordName() || 'Use template',
        test: 'Test template',
        'test-preview': 'Rendered preview',
        history: 'Template history',
        starters: 'Starter templates',
        purge: 'Delete template',
        'import-preview': 'Import template'
      };
      return titles[this.templateView] || '';
    },
    draftNoteTitle(draft) {
      if (!draft || !draft.snippet) return 'Untitled note';
      if (draft.snippet.title) return draft.snippet.title;
      const trimmed = draft.snippet.content ? draft.snippet.content.trim() : '';
      return trimmed ? trimmed.split('\n')[0].slice(0, 80) : 'Untitled note';
    },
    snippetTagsJoined() {
      return (this.editingSnippet && this.editingSnippet.tags) ? this.editingSnippet.tags.join(', ') : '';
    },
    snippetFileCount(snippet) {
      return (snippet && snippet.files) ? snippet.files.length : 0;
    },
    closeDetailsElement(el) {
      const details = el && el.closest ? el.closest('details') : null;
      if (details) details.open = false;
    },
    handleSnippetTitleInput(target) {
      this.scheduleAutoSave();
      this.autoResizeTextarea(target);
    },
    saveTemplateFromEditorMenu(el) {
      this.closeDetailsElement(el);
      this.saveSnippetAsTemplate();
    },
    useTemplateAgainFromMenu(el) {
      this.closeDetailsElement(el);
      if (this.editingSnippet && this.editingSnippet.template_origin) {
        this.useTemplateAgain(this.editingSnippet.template_origin.id);
      }
    },
    convertItemFromMenu(el) {
      this.closeDetailsElement(el);
      this.convertItem();
    },
    setFolderOverviewFromMenu(el) {
      this.closeDetailsElement(el);
      this.setFolderOverview(this.editingSnippet.folder_id, this.editingSnippet.id);
    },
    handleFilenameInput(target) {
      this.updateActiveFilename(target.value);
      this.autoResizeInput(target);
    },
    finishFilenameRename() {
      this.validateFilename();
      this.isRenaming = false;
    },
    cancelFilenameRename(target) {
      this.isRenaming = false;
      target.value = (this.activeFile && this.activeFile.filename) || '';
    },
    saveCustomExpiration(state) {
      state.showCustom = false;
      this.scheduleAutoSave();
    },
    clearCustomExpiration(state) {
      this.editingSnippet.expires_at = '';
      state.showCustom = false;
      this.scheduleAutoSave();
    },
    submitTagInput(target) {
      this.addTag(target.value);
      target.value = '';
    },
    selectSortAndClose(sortBy, state) {
      this.setSortBy(sortBy);
      state.open = false;
    },
    restoreDraftFromMenu(el, snippet) {
      this.closeDetailsElement(el);
      this.restoreDraftSnippet(snippet);
    },
    handleNoteLanguageChange() {
      this.setNoteMode('write', { focus: false });
      this.scheduleAutoSave();
    },
    handleNoteExpirationChange(value) {
      this.editingSnippet.expires_at = value;
      this.scheduleAutoSave();
    },
    updateMarkdownFontSettings() {
      this.updateSettings();
      this.applyMarkdownFontSize();
    },
    updateEditorSettingsNow() {
      this.updateSettings();
      this.applyEditorSettings();
    },
    copyFileAndClose(snippet, file, state) {
      this.copyFileFromCard(snippet, file);
      state.open = false;
    },
    openTemplateImportPicker(input) {
      if (!input) return;
      input.value = '';
      input.click();
    },
    templateRecordState() {
      return this.templateRecord && this.templateRecord.state;
    },
    templateRecordRevision() {
      return this.templateRecord && this.templateRecord.revision;
    },
    templateOriginName() {
      return (this.editingSnippet && this.editingSnippet.template_origin && this.editingSnippet.template_origin.name) || '';
    },
    // Utility methods exposed to component
    highlightAll,
    highlightCode,
    renderMarkdown,
    formatDate,
    formatFileSize,
    getLanguageColor,
    autoResizeInput,
    autoResizeTextarea,
    getFileExtension,
    detectLanguageFromFilename,
    isArabicText,

    // Mix in other functionality
    ...sessionMixin,
    ...workspaceMixin,
    ...editorMixin,
    ...notesMixin,
    ...noteDraftsMixin,
    ...fileManagerMixin,
    ...foldersMixin,
    ...tagsMixin,
    ...backupMixin,
    ...historyMixin,
    ...draftMixin,
    ...settingsMixin,
    ...templatesMixin,
    ...gistSyncMixin
  }));
}
