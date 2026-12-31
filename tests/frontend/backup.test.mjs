import test from 'node:test';
import assert from 'node:assert/strict';
import { backupMixin } from '../../internal/web/static/js/components/snippets/backup-mixin.js';

function fixture(t, response, confirm = true) {
  const toasts = [];
  function element() {
    return { children: [], appendChild(child) { this.children.push(child); },
      addEventListener() {}, setAttribute() {}, style: {} };
  }
  globalThis.document = {
    getElementById: () => ({ appendChild: toast => toasts.push([toast.className, toast.children[0].textContent]) }),
    createElement: element,
    createElementNS: element
  };
  globalThis.window = { SNIPO_CONFIG: { basePath: '/snipo' } };
  globalThis.confirm = t.mock.fn(() => confirm);
  t.mock.method(globalThis, 'setTimeout', () => {});

  const fetch = t.mock.method(globalThis, 'fetch', response);
  const file = new File(['{}'], 'backup.json');
  const state = {
    ...backupMixin,
    importOptions: { strategy: 'merge', password: '' },
    backupFile: file,
    $refs: { backupFile: { value: 'backup.json' } },
    loadSnippets: t.mock.fn(async () => {}),
    loadTags: t.mock.fn(async () => {}),
    loadFolders: t.mock.fn(async () => {}),
    loadFavoritesCount: t.mock.fn(async () => {}),
    loadTotalCount: t.mock.fn(async () => {})
  };
  return { state, file, fetch, toasts };
}

test('cancelling Replace all sends neither a local upload nor an S3 restore request', async t => {
  const { state, fetch, toasts } = fixture(t, async () => {}, false);
  state.importOptions.strategy = 'replace';

  await state.importBackup();
  await state.restoreFromS3('backups/saved.json');

  assert.equal(fetch.mock.callCount(), 0);
  assert.equal(state.restoreResult, null);
  assert.equal(state.backupLoading, false);
  assert.deepEqual(toasts, []);
  assert.equal(globalThis.confirm.mock.callCount(), 2);
  for (const { arguments: [message] } of globalThis.confirm.mock.calls) {
    assert.match(message, /deletes current items/);
  }
});

test('local partial import reports counts and errors and keeps the selected file', async t => {
  const errors = ['A snippet could not be restored'];
  const { state, fetch, file, toasts } = fixture(t, async () => Response.json({ data: {
    snippets_imported: 5, tags_imported: 2, folders_imported: 1, templates_imported: 3, errors
  } }));

  await state.importBackup();

  const [url, options] = fetch.mock.calls[0].arguments;
  assert.equal(url, '/snipo/api/v1/backup/import');
  assert.equal(options.body.get('strategy'), 'merge');
  assert.equal(options.body.get('file'), file);
  assert.equal(globalThis.confirm.mock.callCount(), 0);
  assert.deepEqual(state.restoreResult, {
    heading: 'Backup import finished with errors',
    counts: { Snippets: 5, Tags: 2, Folders: 1, Templates: 3 },
    errors,
    refreshFailed: false
  });
  assert.deepEqual(toasts, [['toast warning', 'Backup import finished with errors']]);
  assert.equal(state.backupFile, file);
  assert.equal(state.loadSnippets.mock.callCount(), 1);
  assert.equal(state.loadTotalCount.mock.callCount(), 1);
  assert.equal(state.backupLoading, false);
});

test('S3 partial restore keeps confirmation and displays the aggregate restored count', async t => {
  const errors = ['A folder could not be restored'];
  const { state, fetch, toasts } = fixture(t, async () => Response.json({ data: { restored: 4, errors } }));
  state.importOptions.strategy = 'skip';

  await state.restoreFromS3('backups/saved.json');

  assert.equal(globalThis.confirm.mock.callCount(), 1);
  assert.equal(globalThis.confirm.mock.calls[0].arguments[0], 'Restore from this S3 backup?');
  const [url, options] = fetch.mock.calls[0].arguments;
  assert.equal(url, '/snipo/api/v1/backup/s3/restore');
  assert.deepEqual(JSON.parse(options.body), { key: 'backups/saved.json', strategy: 'skip', password: '' });
  assert.equal(state.restoreResult.heading, 'S3 restore finished with errors');
  assert.deepEqual(state.restoreResult.counts, { 'Items restored': 4 });
  assert.deepEqual(state.restoreResult.errors, errors);
  assert.deepEqual(toasts, [['toast warning', 'S3 restore finished with errors']]);
});

test('failed restores show the server error without refreshing or discarding a selected file', async t => {
  const { state, file, toasts } = fixture(t, async () => Response.json({ error: {
    message: 'Cannot restore this backup'
  } }, { status: 400 }));

  await state.importBackup();
  assert.equal(state.restoreResult.heading, 'Backup import failed');
  await state.restoreFromS3('backups/saved.json');

  assert.deepEqual(state.restoreResult, {
    heading: 'S3 restore failed', counts: {}, errors: ['Cannot restore this backup'], refreshFailed: false
  });
  assert.equal(state.loadSnippets.mock.callCount(), 0);
  assert.equal(state.backupFile, file);
  assert.equal(state.backupLoading, false);
  assert.deepEqual(toasts, [
    ['toast error', 'Cannot restore this backup'],
    ['toast error', 'Cannot restore this backup']
  ]);
});

test('a refresh failure keeps a successful Replace all outcome and clears the file input', async t => {
  const { state, fetch, toasts } = fixture(t, async () => Response.json({ data: {
    snippets_imported: 2, tags_imported: 0, folders_imported: 0
  } }));
  state.importOptions.strategy = 'replace';
  state.loadFolders = async () => { throw new Error('Offline'); };

  await state.importBackup();

  assert.equal(globalThis.confirm.mock.callCount(), 1);
  assert.equal(fetch.mock.calls[0].arguments[1].body.get('strategy'), 'replace');
  assert.equal(state.restoreResult.heading, 'Backup import complete');
  assert.deepEqual(state.restoreResult.counts, { Snippets: 2, Tags: 0, Folders: 0, Templates: 0 });
  assert.equal(state.restoreResult.refreshFailed, true);
  assert.equal(state.backupFile, null);
  assert.equal(state.$refs.backupFile.value, '');
  assert.deepEqual(toasts, [['toast warning', 'Backup import complete']]);
  assert.equal(state.backupLoading, false);
});
