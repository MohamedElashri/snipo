const { test, expect } = require('./fixtures');

test('capture chooses a Markdown file, can retry, and appends the original text and source', async ({ page, context, extensionId }) => {
  const background = context.serviceWorkers().find(worker => worker.url().includes(extensionId));
  await background.evaluate(async () => {
    await chrome.storage.sync.set({ instanceUrl: 'https://snipo.test', apiKey: 'test-token', interactiveMode: true });
    self.noteRequests = [];
    self.fetch = async (url, options) => {
      const request = new URL(url);
      if (request.pathname.endsWith('/note-targets')) {
        if (request.searchParams.get('kind') === 'note') {
          return Response.json({ data: { targets: [
            { snippet_id: 'friday', kind: 'note', title: 'Journal', language: 'markdown', folder_path: 'Research / Friday' },
            { snippet_id: 'monday', kind: 'note', title: 'Journal', language: 'markdown', folder_path: 'Research / Monday' },
          ], has_more: false } });
        }
        const query = request.searchParams.get('q');
        const page = Number(request.searchParams.get('page'));
        const title = query ? 'Selected runbook' : 'Other runbook';
        const targets = page === 2
          ? [{ snippet_id: 'legacy', title: 'Legacy runbook', language: 'markdown' }]
          : [
            { snippet_id: 'copy', title, file_id: 8, filename: 'journal.md', language: 'markdown', folder_path: 'Research / Archive' },
            { snippet_id: 'runbook', title, file_id: 7, filename: 'journal.md', language: 'markdown', folder_path: 'Research / Current' },
          ];
        return Response.json({ data: { targets, has_more: page === 1 && !query } });
      }
      if (request.pathname.endsWith('/append')) {
        self.noteRequests.push({ path: request.pathname, body: JSON.parse(options.body) });
        if (self.noteRequests.length === 1) {
          return Response.json({ error: { message: 'Temporary failure' } }, { status: 503 });
        }
        return new Response(null, { status: 204 });
      }
      return Response.json({ data: null });
    };
  });
  await page.route('https://code.test/**', route => route.fulfill({
    contentType: 'text/html',
    body: '<title>Capture</title><pre><code class="language-javascript">  console.log("hello");\n</code></pre>',
  }));
  await page.goto('https://code.test/example_(1)?v=2');
  const pending = context.waitForEvent('page');
  await page.locator('.snipo-btn').click();
  const dialog = await pending;
  await dialog.waitForURL(/\/save\/save.html\?draft=/);
  const open = dialog.getByRole('button', { name: 'Append to a note' });
  await open.click();
  const list = dialog.getByRole('listbox', { name: 'Destination' });
  await expect(list.getByRole('option', { name: 'Journal \u00b7 Markdown \u00b7 Research / Friday', exact: true })).toBeAttached();
  await expect(list.getByRole('option', { name: 'Journal \u00b7 Markdown \u00b7 Research / Monday', exact: true })).toBeAttached();
  await dialog.getByRole('combobox', { name: 'Append to' }).selectOption('snippet');
  await expect(list.getByRole('option', { name: 'Other runbook \u00b7 journal.md \u00b7 Research / Current', exact: true })).toBeAttached();
  await dialog.getByRole('button', { name: 'Load more' }).click();
  await expect(list.getByRole('option', { name: 'Legacy runbook \u00b7 Markdown', exact: true })).toBeAttached();
  await dialog.getByRole('button', { name: 'Back' }).click();
  await expect(dialog.getByRole('button', { name: 'Save Snippet' })).toBeVisible();
  await open.click();
  await dialog.getByRole('searchbox', { name: 'Find by title or filename' }).fill('selected');
  await expect(list.getByRole('option', { name: 'Selected runbook \u00b7 journal.md \u00b7 Research / Archive', exact: true })).toBeAttached();
  const destination = 'Selected runbook \u00b7 journal.md \u00b7 Research / Current';
  await expect(list.getByRole('option', { name: destination, exact: true })).toBeAttached();
  const submit = dialog.getByRole('button', { name: 'Append selection' });
  await expect(submit).toBeDisabled();
  await list.selectOption({ label: destination });
  await submit.click();
  await expect(dialog.getByRole('status')).toHaveText('Temporary failure');
  await expect(submit).toBeEnabled();
  const closed = dialog.waitForEvent('close');
  await submit.click();
  await closed;
  const requests = await background.evaluate(() => self.noteRequests);
  expect(requests[0].body.request_id).toMatch(/^[0-9a-f-]{36}:7$/);
  expect(requests).toEqual(Array(2).fill({
    path: '/api/v1/snippets/runbook/append',
    body: {
      file_id: 7,
      language: 'markdown',
      request_id: requests[0].body.request_id,
      content: '~~~javascript\n  console.log("hello");\n~~~\n\n[Source](<https://code.test/example_(1)?v=2>)',
    },
  }));
});

for (const includeSource of [true, false]) {
  test(`edits a private plain text capture ${includeSource ? 'with' : 'without'} its source`, async ({ page, context, extensionId }) => {
    const background = context.serviceWorkers().find(worker => worker.url().includes(extensionId));
    await background.evaluate(async () => {
      await chrome.storage.sync.set({ instanceUrl: 'https://snipo.test', apiKey: 'test-token', interactiveMode: true });
      self.createdNote = null;
      self.fetch = async (url, options) => {
        const request = new URL(url);
        if (request.pathname === '/api/v1/snippets' && options.method === 'POST') {
          self.createdNote = JSON.parse(options.body);
          return Response.json({ data: { ...self.createdNote, id: 'new-note' } }, { status: 201 });
        }
        return Response.json({ data: [] });
      };
    });
    await page.route('https://code.test/**', route => route.fulfill({
      contentType: 'text/html',
      body: '<title>Capture</title><pre><code class="language-javascript">console.log("hello");</code></pre>',
    }));
    await page.goto('https://code.test/runbook');
    const pending = context.waitForEvent('page');
    await page.locator('.snipo-btn').click();
    const dialog = await pending;
    await dialog.waitForURL(/\/save\/save.html\?draft=/);
    await dialog.getByRole('combobox', { name: 'Save as' }).selectOption('note');
    await dialog.getByRole('combobox', { name: 'Format' }).selectOption('plaintext');
    await expect(dialog.locator('#snipo-filename')).toBeHidden();
    await dialog.locator('#snipo-title').fill('Runbook');
    const body = dialog.getByRole('textbox', { name: 'Note body' });
    await expect(body).toHaveValue('console.log("hello");');
    await body.fill('');
    await dialog.getByRole('button', { name: 'Save Note' }).click();
    await expect(dialog.locator('#save-status')).toContainText('Write some content');
    await body.fill('  Edited selection\nSecond line');
    if (!includeSource) await dialog.getByRole('checkbox', { name: 'Include source link' }).uncheck();
    await dialog.getByRole('combobox', { name: 'Save as' }).selectOption('snippet');
    await expect(body).toBeHidden();
    await dialog.getByRole('combobox', { name: 'Save as' }).selectOption('note');
    await expect(body).toHaveValue('  Edited selection\nSecond line');
    const closed = dialog.waitForEvent('close');
    await dialog.getByRole('button', { name: 'Save Note' }).click();
    await closed;
    expect(await background.evaluate(() => self.createdNote)).toEqual({
      kind: 'note',
      title: 'Runbook',
      language: 'plaintext',
      content: '  Edited selection\nSecond line' + (includeSource ? '\n\nSource: https://code.test/runbook' : ''),
      tags: [],
      is_public: false,
    });
  });
}
