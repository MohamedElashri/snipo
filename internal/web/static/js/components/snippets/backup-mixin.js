// Backup mixin
import { api } from '../../modules/api.js';
import { showToast } from '../../modules/toast.js';

const replaceConfirmation = 'Replace all library data with this backup? This deletes current items and restores the contents of the backup.';

export const backupMixin = {
  backupOptions: { format: 'json', password: '' },
  importOptions: { strategy: 'merge', password: '' },
  backupFile: null,
  backupLoading: false,
  restoreResult: null,
  s3Status: { enabled: false },
  s3Backups: [],

  async exportBackup() {
    this.backupLoading = true;
    try {
      const basePath = window.SNIPO_CONFIG?.basePath || '';

      const response = await fetch(`${basePath}/api/v1/backup/export`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          format: this.backupOptions.format,
          password: this.backupOptions.password || ''
        }),
        credentials: 'include'
      });

      if (!response.ok) {
        const error = await response.json();
        throw new Error(error.error?.message || 'Export failed');
      }

      const disposition = response.headers.get('Content-Disposition');
      let filename = 'snipo-backup.json';
      if (disposition) {
        const match = disposition.match(/filename="(.+)"/);
        if (match) filename = match[1];
      }

      const blob = await response.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = filename;
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      URL.revokeObjectURL(url);

      showToast('Backup downloaded successfully');
    } catch (err) {
      showToast(err.message || 'Failed to export backup', 'error');
    }
    this.backupLoading = false;
  },

  async importBackup() {
    if (this.backupLoading) return;
    if (!this.backupFile) {
      showToast('Please select a backup file', 'error');
      return;
    }
    if (this.importOptions.strategy === 'replace' && !confirm(replaceConfirmation)) return;

    const complete = await this.runBackupRestore('Backup import', async () => {
      const formData = new FormData();
      formData.append('file', this.backupFile);
      formData.append('strategy', this.importOptions.strategy);
      if (this.importOptions.password) {
        formData.append('password', this.importOptions.password);
      }

      const basePath = window.SNIPO_CONFIG?.basePath || '';
      const response = await fetch(`${basePath}/api/v1/backup/import`, {
        method: 'POST',
        credentials: 'include',
        body: formData
      });

      const result = await response.json();
      if (!response.ok) {
        throw new Error(result?.error?.message || 'Import failed');
      }
      return result && Object.hasOwn(result, 'data') ? result.data : result;
    });

    if (complete) {
      this.backupFile = null;
      if (this.$refs?.backupFile) this.$refs.backupFile.value = '';
    }
  },

  async runBackupRestore(label, restore) {
    this.backupLoading = true;
    this.restoreResult = null;
    try {
      const result = await restore();
      if (!result || result.error) {
        throw new Error(result?.error?.message || `${label} failed`);
      }

      const errors = result.errors ?? [];
      const counts = result.restored === undefined ? {
        Snippets: result.snippets_imported,
        Tags: result.tags_imported,
        Folders: result.folders_imported,
        Templates: result.templates_imported ?? 0
      } : { 'Items restored': result.restored };
      const heading = `${label} ${errors.length ? 'finished with errors' : 'complete'}`;

      const refreshed = await Promise.allSettled([
        this.loadSnippets(), this.loadTags(), this.loadFolders(),
        this.loadFavoritesCount(), this.loadTotalCount()
      ]);
      const refreshFailed = Boolean(this.loadError) || refreshed.some(result => result.status === 'rejected');
      this.restoreResult = { heading, counts, errors, refreshFailed };
      showToast(heading, errors.length || refreshFailed ? 'warning' : 'success');
      return errors.length === 0;
    } catch (error) {
      const heading = `${label} failed`;
      const message = error?.message || heading;
      this.restoreResult = { heading, counts: {}, errors: [message], refreshFailed: false };
      showToast(message, 'error');
      return false;
    } finally {
      this.backupLoading = false;
      if (this.showSettings && this.settingsTab === 'backup') {
        this.$nextTick(() => this.$refs.backupResult?.scrollIntoView({ block: 'nearest' }));
      }
    }
  },

  async loadS3Status() {
    try {
      const result = await api.get('/api/v1/backup/s3/status');
      if (result && !result.error) {
        this.s3Status = result;
        if (result.enabled) {
          await this.loadS3Backups();
        }
      } else {
        this.s3Status = { enabled: false };
      }
    } catch (err) {
      this.s3Status = { enabled: false };
      console.error('Failed to load S3 status:', err);
    }
  },

  async loadS3Backups() {
    try {
      const result = await api.get('/api/v1/backup/s3/list');
      if (result) {
        this.s3Backups = result;
      }
    } catch (err) {
      console.error('Failed to load S3 backups:', err);
    }
  },

  async syncToS3() {
    this.backupLoading = true;
    try {
      const result = await api.post('/api/v1/backup/s3/sync', {
        format: this.backupOptions.format,
        password: this.backupOptions.password
      });

      if (result && !result.error) {
        await this.loadS3Backups();
        showToast('Backup synced to S3 successfully');
      } else {
        throw new Error(result?.error?.message || 'Sync failed');
      }
    } catch (err) {
      showToast(err.message || 'Failed to sync to S3', 'error');
    }
    this.backupLoading = false;
  },

  async restoreFromS3(key) {
    if (this.backupLoading) return;
    const strategy = this.importOptions.strategy;
    const message = strategy === 'replace' ? replaceConfirmation : 'Restore from this S3 backup?';
    if (!confirm(message)) return;

    await this.runBackupRestore('S3 restore', () => api.post('/api/v1/backup/s3/restore', {
      key,
      strategy,
      password: this.importOptions.password
    }));
  },

  async deleteS3Backup(key) {
    if (!confirm('Delete this backup from S3?')) return;

    try {
      const result = await api.delete(`/api/v1/backup/s3/delete?key=${encodeURIComponent(key)}`);
      if (!result || !result.error) {
        await this.loadS3Backups();
        showToast('Backup deleted from S3');
      } else {
        throw new Error(result?.error?.message || 'Delete failed');
      }
    } catch (err) {
      showToast(err.message || 'Failed to delete backup', 'error');
    }
  }
};
