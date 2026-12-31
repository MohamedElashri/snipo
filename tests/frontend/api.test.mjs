import test from 'node:test';
import assert from 'node:assert/strict';
import { api } from '../../internal/web/static/js/modules/api.js';
import { backupMixin } from '../../internal/web/static/js/components/snippets/backup-mixin.js';
import { settingsMixin } from '../../internal/web/static/js/components/snippets/settings-mixin.js';

function setupGlobals(t, fetchImpl) {
  globalThis.window = {
    SNIPO_CONFIG: { basePath: '' },
    location: { pathname: '/', href: '' }
  };
  return t.mock.method(globalThis, 'fetch', fetchImpl);
}

test('plain-text 404 returns structured NOT_FOUND error instead of throwing SyntaxError', async t => {
  setupGlobals(t, async () => new Response('404 page not found\n', {
    status: 404,
    headers: { 'content-type': 'text/plain; charset=utf-8' }
  }));
  const result = await api.get('/api/v1/tokens');
  assert.deepEqual(result, {
    error: { code: 'NOT_FOUND', message: '404 page not found' }
  });
});

test('plain-text 502 returns structured HTTP_ERROR', async t => {
  setupGlobals(t, async () => new Response('Bad Gateway', {
    status: 502,
    headers: { 'content-type': 'text/plain' }
  }));
  const result = await api.get('/api/v1/snippets');
  assert.deepEqual(result, {
    error: { code: 'HTTP_ERROR', message: 'Bad Gateway' }
  });
});

test('non-JSON 200 returns null', async t => {
  setupGlobals(t, async () => new Response('', { status: 200 }));
  assert.equal(await api.get('/api/v1/ping'), null);
});

test('loadS3Status and loadApiTokens handle disabled-feature 404s cleanly', async t => {
  setupGlobals(t, async () => new Response('404 page not found\n', {
    status: 404,
    headers: { 'content-type': 'text/plain; charset=utf-8' }
  }));
  const state = {
    ...backupMixin,
    ...settingsMixin,
    s3Status: { enabled: true },
    apiTokens: [{ id: 1, name: 'old' }]
  };
  await state.loadS3Status();
  await state.loadApiTokens();
  assert.deepEqual(state.s3Status, { enabled: false });
  assert.deepEqual(state.apiTokens, []);
});
