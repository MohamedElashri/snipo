// Initialize global configuration and theme synchronously before body renders.
(function() {
  const el = document.getElementById('snipo-bootstrap');
  const data = el ? el.dataset : {};
  window.SNIPO_CONFIG = {
    basePath: data.basePath || '',
    assetBasePath: data.assetBasePath || '',
    authDisabled: data.authDisabled === 'true',
    demoMode: data.demoMode === 'true'
  };

  const theme = localStorage.getItem('snipo-theme') || 'dark';
  document.documentElement.setAttribute('data-theme', theme);
  const prismLink = document.getElementById('prism-theme');
  if (prismLink) {
    const assetBasePath = window.SNIPO_CONFIG.assetBasePath;
    prismLink.href = theme === 'dark'
      ? assetBasePath + '/vendor/css/prism-tomorrow.min.css'
      : assetBasePath + '/vendor/css/prism.min.css';
  }
})();
