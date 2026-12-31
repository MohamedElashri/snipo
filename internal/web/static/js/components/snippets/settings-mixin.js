// Settings mixin
import { api } from '../../modules/api.js';
import { showToast } from '../../modules/toast.js';
import { theme } from '../../modules/theme.js';

export const settingsMixin = {
  showSettings: false,
  settingsTab: 'general',
  showFontSizeHelp: false,
  apiTokens: [],
  newToken: { name: '', permissions: 'read', expires_in_days: 30 },
  createdToken: null,
  tokenPasswordAction: null, // 'create' or 'delete'
  tokenPassword: '',
  pendingTokenData: null, // Stores data for create/delete action
  customCssChanged: false,
  showDisableLoginPassword: false,
  disableLoginPassword: '',
  _settingsUpdateTimeout: null,

  apiEndpoint() { return window.location.origin + (window.SNIPO_CONFIG?.basePath || '') + '/api/v1'; },

  async selectSettingsTab(tab) {
    const allowed = ['general', 'appearance', 'editor', 'apikeys', 'backup', 'gist'];
    this.settingsTab = allowed.includes(tab) ? tab : 'general';
    this.updateUrl(this.showEditor ? { snippet: this.editingSnippet?.id, edit: this.isEditing } : {});
    if (this.settingsTab === 'backup') await this.loadS3Status();
    if (this.settingsTab === 'gist') await Promise.all([this.loadGistConfig(), this.loadGistMappings()]);
  },

  async openSettings(tab = 'general') {
    this.closeMobileNavigation();
    this.showSettings = true;
    await this.selectSettingsTab(tab);
    this.createdToken = null;
    this.customCssChanged = false;
    await this.loadApiTokens();
  },

  openEditorSettings() { this.openSettings('editor'); },

  closeSettings() {
    this.showSettings = false;
    this.updateUrl(this.showEditor ? { snippet: this.editingSnippet?.id, edit: this.isEditing } : {});
    this.createdToken = null;
    this.customCssChanged = false;
  },

  async loadApiTokens() {
    const result = await api.get('/api/v1/tokens');
    if (result && !result.error) {
      this.apiTokens = Array.isArray(result) ? result : [];
    } else if (result?.error?.code === 'NOT_FOUND') {
      this.apiTokens = [];
    }
  },

  async createApiToken() {
    if (window.SNIPO_CONFIG?.demoMode) {
      showToast('API token creation is disabled in demo mode', 'error');
      return;
    }

    if (!this.newToken.name.trim()) {
      showToast('Token name is required', 'error');
      return;
    }

    this.pendingTokenData = {
      name: this.newToken.name,
      permissions: this.newToken.permissions,
      expires_in_days: parseInt(this.newToken.expires_in_days) || null
    };

    if (window.SNIPO_CONFIG?.authDisabled) {
      await this.performCreateToken('');
      return;
    }

    // Always show password prompt for security
    this.tokenPasswordAction = 'create';
    this.tokenPassword = '';
  },

  async deleteApiToken(tokenId) {
    if (window.SNIPO_CONFIG?.demoMode) {
      showToast('API token deletion is disabled in demo mode', 'error');
      return;
    }

    this.pendingTokenData = tokenId;

    if (window.SNIPO_CONFIG?.authDisabled) {
      await this.performDeleteToken(tokenId, '');
      return;
    }

    // Always show password prompt for security
    this.tokenPasswordAction = 'delete';
    this.tokenPassword = '';
  },

  async confirmTokenPassword() {
    if (!this.tokenPassword) {
      showToast('Password is required', 'error');
      return;
    }

    if (this.tokenPasswordAction === 'create') {
      await this.performCreateToken(this.tokenPassword);
    } else if (this.tokenPasswordAction === 'delete') {
      await this.performDeleteToken(this.pendingTokenData, this.tokenPassword);
    }

    this.cancelTokenPassword();
  },

  cancelTokenPassword() {
    this.tokenPasswordAction = null;
    this.tokenPassword = '';
    this.pendingTokenData = null;
  },

  async performCreateToken(password) {
    const payload = {
      ...this.pendingTokenData || {
        name: this.newToken.name,
        permissions: this.newToken.permissions,
        expires_in_days: parseInt(this.newToken.expires_in_days) || null
      }
    };

    // Always include password for security
    if (password) {
      payload.password = password;
    }

    const result = await api.post('/api/v1/tokens', payload, password ? {
      headers: { 'X-Snipo-Master-Password': password }
    } : {});

    if (result && !result.error) {
      this.createdToken = result.token;
      this.newToken = { name: '', permissions: 'read', expires_in_days: 30 };
      await this.loadApiTokens();
      showToast('API token created');
    } else {
      showToast(result?.error?.message || 'Failed to create token', 'error');
    }
  },

  async performDeleteToken(tokenId, password) {
    const options = password ? {
      body: JSON.stringify({ password }),
      headers: { 'X-Snipo-Master-Password': password }
    } : {};
    const result = await api.delete(`/api/v1/tokens/${tokenId}`, options);
    if (!result || !result.error) {
      await this.loadApiTokens();
      showToast('API token deleted');
    } else {
      showToast(result?.error?.message || 'Failed to delete token', 'error');
    }
  },

  copyToken() {
    if (this.createdToken) {
      navigator.clipboard.writeText(this.createdToken);
      showToast('Token copied to clipboard');
    }
  },

  formatTokenDate(dateStr) {
    if (!dateStr) return 'Never';
    return new Date(dateStr).toLocaleDateString();
  },

  promptDisableLoginPassword() {
    this.disableLoginPassword = '';
    this.showDisableLoginPassword = true;
  },

  async confirmDisableLoginPassword() {
    if (!this.disableLoginPassword) {
      showToast('Password is required', 'error');
      return;
    }

    const payload = { ...this.settings, password: this.disableLoginPassword };
    const result = await api.put('/api/v1/settings', payload, {
      headers: { 'X-Snipo-Master-Password': this.disableLoginPassword }
    });
    if (result && !result.error) {
      this.settings = result;
      try {
        sessionStorage.setItem('snipo-settings', JSON.stringify(result));
      } catch (e) {
        // Ignore storage errors
      }
      showToast('Settings updated');
      this.showDisableLoginPassword = false;
      this.disableLoginPassword = '';
    } else {
      const errorCode = result?.error?.code;
      if (errorCode === 'INVALID_PASSWORD') {
        showToast('Invalid password. Please try again.', 'error');
        this.disableLoginPassword = '';
      } else {
        showToast(result?.error?.message || 'Failed to update setting', 'error');
        // Revert the checkbox since the update failed
        this.settings.disable_login = !this.settings.disable_login;
        this.showDisableLoginPassword = false;
        this.disableLoginPassword = '';
      }
    }
  },

  cancelDisableLoginPassword() {
    // Revert the checkbox since the user cancelled
    this.settings.disable_login = !this.settings.disable_login;
    this.showDisableLoginPassword = false;
    this.disableLoginPassword = '';
  },

  updateSettings() {
    if (this._settingsUpdateTimeout) {
      clearTimeout(this._settingsUpdateTimeout);
    }

    this._settingsUpdateTimeout = setTimeout(async () => {
      const result = await api.put('/api/v1/settings', this.settings);
      if (result && !result.error) {
        this.settings = result;
        // Cache settings for theme updates
        try {
          sessionStorage.setItem('snipo-settings', JSON.stringify(result));
        } catch (e) {
          // Ignore storage errors
        }
        showToast('Settings updated');
      } else if (result && result.error) {
        showToast(result.error.message || 'Failed to update settings', 'error');
      }
      this._settingsUpdateTimeout = null;
    }, 500);
  },

  async saveAndApplyCustomCSS() {
    // Validate custom CSS
    const validation = theme.validateCustomCSS(this.settings.custom_css);

    if (!validation.valid) {
      showToast('Invalid CSS: ' + validation.warnings.join(', '), 'error');
      return;
    }

    // Show warnings if any
    if (validation.warnings.length > 0) {
      const proceed = confirm(
        'CSS validation warnings:\n\n' +
        validation.warnings.join('\n') +
        '\n\nDo you want to proceed anyway?'
      );
      if (!proceed) return;
    }

    // Save settings
    const result = await api.put('/api/v1/settings', this.settings);
    if (result && !result.error) {
      this.settings = result;
      // Cache settings
      try {
        sessionStorage.setItem('snipo-settings', JSON.stringify(result));
      } catch (e) {
        // Ignore storage errors
      }

      // Apply custom CSS immediately
      theme.applyCustomCSS(this.settings.custom_css);
      this.customCssChanged = false;

      showToast('Custom CSS saved and applied successfully');
    } else if (result && result.error) {
      showToast(result.error.message || 'Failed to apply Custom CSS', 'error');
    }
  },

  applyMarkdownFontSize() {
    if (!this.settings) return;

    const fontSize = this.settings.markdown_font_size || 14;
    document.documentElement.style.setProperty('--markdown-font-size', `${fontSize}px`);
  }
};
