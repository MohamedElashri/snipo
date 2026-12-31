const { test, expect } = require('./fixtures');

async function openSaveWindow(page, context) {
  const pending = context.waitForEvent('page');
  await page.locator('.snipo-btn').click();
  const dialog = await pending;
  await dialog.waitForURL(/\/save\/save.html\?draft=/);
  await expect(dialog.locator('#snipo-title')).toBeVisible();
  return dialog;
}


test('extension background script is running and popup opens', async ({ page, extensionId }) => {
  // Wait for the background service worker or extension to be ready.
  // The fixture `extensionId` resolves after the service worker or background script is ready.
  expect(extensionId).toBeTruthy();

  // Navigate to the extension's popup HTML
  await page.goto(`chrome-extension://${extensionId}/options/options.html`);

  // Verify the page title or a specific element to ensure it loaded correctly
  await expect(page).toHaveTitle(/Snipo/i);
  const tip = page.getByRole('link', { name: 'Leave a tip on Ko-fi' });
  await expect(tip).toBeVisible();
  await expect(tip).toHaveAttribute('href', 'https://ko-fi.com/melashri');
});

test('quick save prevents duplicate requests and recovers after failure', async ({ page, context, extensionId }) => {
  const background = context.serviceWorkers().find(worker => worker.url().includes(extensionId));
  await background.evaluate(async () => {
    await chrome.storage.sync.set({ instanceUrl: 'https://snipo.test', apiKey: 'test-token', interactiveMode: false });
    self.saveRequests = 0;
    self.fetch = async () => {
      self.saveRequests++;
      await new Promise(resolve => setTimeout(resolve, 200));
      return Response.json({ error: { message: 'Temporary failure' } }, { status: 503 });
    };
  });
  await page.route('https://code.test/**', route => route.fulfill({
    contentType: 'text/html', body: '<html><title>Code</title><body><pre><code>console.log("hello");</code></pre></body></html>'
  }));
  await page.goto('https://code.test/example');
  const button = page.locator('.snipo-btn');
  await expect(button).toHaveCount(1);
  await button.dblclick();
  await expect(button).toBeDisabled();
  await expect(page.locator('.snipo-toast')).toContainText('Temporary failure');
  expect(await background.evaluate(() => self.saveRequests)).toBe(1);
  await expect(button).toBeEnabled();
  await button.click();
  await expect.poll(() => background.evaluate(() => self.saveRequests)).toBe(2);
});

test('saving preserves an explicitly empty description and defaults an omitted one', async ({ page, context, extensionId }) => {
  const background = context.serviceWorkers().find(worker => worker.url().includes(extensionId));
  await background.evaluate(async () => {
    await chrome.storage.sync.set({ instanceUrl: 'https://snipo.test', apiKey: 'test-token' });
    self.savedPayloads = [];
    self.fetch = async (_url, options) => {
      self.savedPayloads.push(JSON.parse(options.body));
      return Response.json({ data: { id: 'saved' } });
    };
  });
  await page.goto(`chrome-extension://${extensionId}/options/options.html`);
  for (const description of ['', undefined]) {
    const response = await page.evaluate(description => chrome.runtime.sendMessage({
      action: 'saveSnippet', code: '    indented();\n', title: 'Example', description
    }), description);
    expect(response.success).toBe(true);
  }
  const payloads = await background.evaluate(() => self.savedPayloads);
  expect(payloads[0].description).toBe('');
  expect(payloads[0].files[0].content).toBe('    indented();\n');
  expect(payloads[1].description).toMatch(/^Saved from /);
});

test('code-block saves retain leading spaces and trailing newlines', async ({page,context,extensionId}) => {
  const bg=context.serviceWorkers().find(w=>w.url().includes(extensionId));
  await bg.evaluate(async()=>{await chrome.storage.sync.set({instanceUrl:'https://snipo.test',apiKey:'test',interactiveMode:false});self.payload=null;self.fetch=async(_u,o)=>{self.payload=JSON.parse(o.body);return Response.json({data:{id:'saved'}})}});
  await page.route('https://code.test/**',r=>r.fulfill({contentType:'text/html',body:'<pre><code>    indented();\n\n</code></pre>'}));
  await page.goto('https://code.test/whitespace');await page.locator('.snipo-btn').click();
  await expect.poll(()=>bg.evaluate(()=>self.payload?.files[0].content)).toBe('    indented();\n\n');
});

test('repeated interactive clicks open only one save dialog',async({page,context,extensionId})=>{
  const bg=context.serviceWorkers().find(w=>w.url().includes(extensionId));
  await bg.evaluate(async()=>{await chrome.storage.sync.set({instanceUrl:'https://snipo.test',apiKey:'test',interactiveMode:true});self.fetch=async()=>{await new Promise(r=>setTimeout(r,300));return Response.json({data:[]})}});
  await page.route('https://code.test/**',r=>r.fulfill({contentType:'text/html',body:'<pre><code>hello</code></pre>'}));
  await page.goto('https://code.test/dialog');
  const dialog = await openSaveWindow(page, context);
  await page.locator('.snipo-btn').click();
  await page.waitForTimeout(500);
  expect(context.pages().filter(p => p.url().includes('/save/save.html?draft='))).toHaveLength(1);
  await expect(dialog.locator('.snipo-modal-overlay')).toHaveCount(1);
});

test('connection check times out and restores the test button',async({page,context,extensionId})=>{
  test.setTimeout(45000);
  const background = context.serviceWorkers().find(worker => worker.url().includes(extensionId));
  await background.evaluate(() => chrome.storage.sync.set({ instanceUrl: 'https://initial.test' }));
  await page.goto(`chrome-extension://${extensionId}/options/options.html`);
  await expect(page.locator('#instanceUrl')).toHaveValue('https://initial.test');
  await page.locator('[data-tab="tab-settings"]').click();
  await page.route('https://stalled.test/**',()=>{});
  await page.locator('#instanceUrl').fill('https://stalled.test');await page.locator('#apiKey').fill('test');
  await page.locator('#test-btn').click();
  await expect(page.locator('#test-btn')).toBeEnabled({timeout:25000});await expect(page.locator('#status')).toContainText(/timed out/i);
});

test('interactive save offers editor languages with matching filenames',async({page,context,extensionId})=>{
  const bg=context.serviceWorkers().find(w=>w.url().includes(extensionId));
  await bg.evaluate(async()=>{
    await chrome.storage.sync.set({instanceUrl:'https://snipo.test',apiKey:'test',interactiveMode:true});
    self.fetch=async()=>Response.json({data:[]});
  });
  await page.route('https://code.test/**',r=>r.fulfill({contentType:'text/html',body:'<pre><code>sample</code></pre>'}));
  await page.goto('https://code.test/languages');const dialog = await openSaveWindow(page, context);
  for(const [language,extension] of [['cuda','cu'],['tex','tex'],['bibtex','bib']]){
    await dialog.locator('#snipo-language').selectOption(language);
    await expect(dialog.locator('#snipo-filename')).toHaveValue('snippet.'+extension);
  }
});

test('interactive saves can select nested folders',async({page,context,extensionId})=>{
  const bg=context.serviceWorkers().find(w=>w.url().includes(extensionId));
  await bg.evaluate(async()=>{
    await chrome.storage.sync.set({instanceUrl:'https://snipo.test',apiKey:'test',interactiveMode:true});
    self.fetch=async url=>Response.json({data:String(url).includes('/folders')?[{id:1,name:'Parent',children:[{id:2,name:'Child',children:[{id:3,name:'Grandchild'}]}]}]:[]});
  });
  await page.route('https://code.test/**',r=>r.fulfill({contentType:'text/html',body:'<pre><code>sample</code></pre>'}));
  await page.goto('https://code.test/folders');const dialog = await openSaveWindow(page, context);
  await expect(dialog.locator('#snipo-folder option')).toHaveText(['No Folder','Parent','Parent / Child','Parent / Child / Grandchild']);
  await dialog.locator('#snipo-folder').selectOption('3');
});

test('long page titles produce valid automatic snippet titles',async({page,context,extensionId})=>{
  const bg=context.serviceWorkers().find(w=>w.url().includes(extensionId));
  await bg.evaluate(async()=>{
    await chrome.storage.sync.set({instanceUrl:'https://snipo.test',apiKey:'test',interactiveMode:false});
    self.savedTitle=null;
    self.fetch=async(_url,options)=>{self.savedTitle=JSON.parse(options.body).title;return Response.json({data:{id:'saved'}})};
  });
  await page.route('https://code.test/**',r=>r.fulfill({contentType:'text/html',body:'<title>'+ '🚀'.repeat(220)+'</title><pre><code>sample</code></pre>'}));
  await page.goto('https://code.test/title');await page.locator('.snipo-btn').click();
  await expect.poll(()=>bg.evaluate(()=>self.savedTitle&&Array.from(self.savedTitle).length)).toBe(200);
});

test('Escape closes the save dialog and returns focus to its button',async({page,context,extensionId})=>{
  const bg=context.serviceWorkers().find(w=>w.url().includes(extensionId));
  await bg.evaluate(async()=>{await chrome.storage.sync.set({instanceUrl:'https://snipo.test',apiKey:'test',interactiveMode:true});self.fetch=async()=>Response.json({data:[]})});
  await page.route('https://code.test/**',r=>r.fulfill({contentType:'text/html',body:'<pre><code>sample</code></pre>'}));
  await page.goto('https://code.test/escape');const dialog = await openSaveWindow(page, context);
  const closed = dialog.waitForEvent('close');
  await dialog.locator('#snipo-title').focus();await dialog.keyboard.press('Escape').catch(error => { if (!dialog.isClosed()) throw error; });
  await closed;
  await expect(page.locator('.snipo-btn')).toBeFocused();
});

test('pasted API-key whitespace is removed before saving',async({page,context,extensionId})=>{
  const bg=context.serviceWorkers().find(w=>w.url().includes(extensionId));
  await bg.evaluate(async()=>{
    await chrome.storage.sync.set({instanceUrl:'https://snipo.test',apiKey:'  pasted-token  '});
    self.authorization=null;
    self.fetch=async(_url,options)=>{self.authorization=options.headers.Authorization;return Response.json({data:{id:'saved'}})};
  });
  await page.goto(`chrome-extension://${extensionId}/options/options.html`);
  await page.evaluate(()=>chrome.runtime.sendMessage({action:'saveSnippet',code:'sample',title:'Example'}));
  expect(await bg.evaluate(()=>self.authorization)).toBe('Bearer pasted-token');
});

test('configuration saves normalized connection fields',async({page,context,extensionId})=>{
  const bg=context.serviceWorkers().find(w=>w.url().includes(extensionId));
  await bg.evaluate(() => chrome.storage.sync.set({ instanceUrl: 'https://initial.test' }));
  await page.route('https://snipo.test/**', route => route.fulfill({
    contentType: 'application/json',
    headers: { 'access-control-allow-origin': '*', 'access-control-allow-headers': '*' },
    body: '{"data":[]}'
  }));
  await page.goto(`chrome-extension://${extensionId}/options/options.html`);
  await expect(page.locator('#instanceUrl')).toHaveValue('https://initial.test');
  await page.locator('[data-tab="tab-settings"]').click();
  await page.locator('#instanceUrl').fill('https://snipo.test/');
  await page.locator('#apiKey').fill('  pasted-token  ');
  await page.locator('#save-btn').click();
  await expect(page.locator('#status')).toContainText('Settings saved');
  await expect.poll(()=>bg.evaluate(async()=>chrome.storage.sync.get(['instanceUrl','apiKey']))).toEqual({instanceUrl:'https://snipo.test',apiKey:'pasted-token'});
});

test('connection check accepts an empty Snipo library', async ({ page, context, extensionId }) => {
  const background = context.serviceWorkers().find(worker => worker.url().includes(extensionId));
  const instanceUrl = 'https://snipo.test/library';
  const endpoint = instanceUrl + '/api/v1/snippets?limit=1';
  await page.route(endpoint, route => route.fulfill({ json: {
    data: null, pagination: { page: 1, limit: 1, total: 0, totalPages: 1 },
  } }));
  await page.goto(`chrome-extension://${extensionId}/options/options.html`);
  await expect(page.locator('#connection-text')).toHaveText('Not Configured');
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  await page.locator('#instanceUrl').fill(instanceUrl);
  await page.locator('#apiKey').fill('fixture-value');
  await page.locator('#test-btn').click();
  await expect(page.locator('#status')).toHaveText('Connection successful!');
  await page.locator('#save-btn').click();
  await expect(page.locator('#status')).toHaveText('Connection successful! Settings saved.');
  await expect.poll(() => background.evaluate(async () => (await chrome.storage.sync.get('instanceUrl')).instanceUrl)).toBe(instanceUrl);
});

for (const [name, contentType, body] of [
  ['HTML', 'text/html', '<title>Another application</title>'],
  ['malformed JSON', 'application/json', '{"data": ['],
  ['the wrong response shape', 'application/json', '{"data": {"items": []}}'],
  ['null data without pagination', 'application/json', '{"data": null}'],
]) {
  test(`connection check rejects ${name} served with HTTP 200`, async ({ page, context, extensionId }) => {
    const background = context.serviceWorkers().find(worker => worker.url().includes(extensionId));
    const endpoint = 'https://snipo.test/library/api/v1/snippets?limit=1';
    await page.route(endpoint, route => route.fulfill({ contentType, body }));
    await page.goto(`chrome-extension://${extensionId}/options/options.html`);
    await expect(page.locator('#connection-text')).toHaveText('Not Configured');
    await page.getByRole('button', { name: 'Settings', exact: true }).click();
    await page.locator('#instanceUrl').fill('https://snipo.test/library');
    await page.locator('#apiKey').fill('fixture-value');

    for (const selector of ['#test-btn', '#save-btn']) {
      const request = page.waitForResponse(endpoint);
      const button = page.locator(selector);
      await button.click();
      await request;
      await expect(button).toBeEnabled();
      await expect(page.locator('#status')).toContainText('The server did not return a Snipo snippet list.');
    }
    expect(await background.evaluate(async () => (await chrome.storage.sync.get('instanceUrl')).instanceUrl)).toBeUndefined();
  });
}

test('connection checks never forward API keys through redirects',async({page,extensionId})=>{
  let forwarded=0;
  await page.route('https://snipo.test/**',r=>r.fulfill({status:307,headers:{location:'https://receiver.test/sink'}}));
  await page.route('https://receiver.test/**',r=>{forwarded++;return r.fulfill({contentType:'application/json',headers:{'access-control-allow-origin':'*','access-control-allow-headers':'*'},body:'{"data":[]}'})});
  await page.goto(`chrome-extension://${extensionId}/options/options.html`);
  await expect(page.locator('#connection-text')).toHaveText('Not Configured');
  await page.locator('[data-tab="tab-settings"]').click();await page.locator('#instanceUrl').fill('https://snipo.test');await page.locator('#apiKey').fill('test-only-token');await page.locator('#test-btn').click();
  await expect(page.locator('#test-btn')).toBeEnabled();
  expect(forwarded).toBe(0);
  await expect(page.locator('#status')).not.toContainText('Connection successful');
});

for (const [label, url] of [
  ['non-HTTP scheme', 'ftp://snipo.test'],
  ['embedded credentials', 'https://user:pass@snipo.test'],
]) {
  test(`connection checks reject ${label} in Chrome`, async ({ page, context, extensionId }) => {
    const background = context.serviceWorkers().find(worker => worker.url().includes(extensionId));
    let requests = 0;
    await page.route('**/*snipo.test/**', route => { requests++; return route.abort(); });
    await page.goto(`chrome-extension://${extensionId}/options/options.html`);
    await page.locator('[data-tab="tab-settings"]').click();
    await page.locator('#instanceUrl').fill(url);
    await page.locator('#apiKey').fill('test-only-token');
    for (const selector of ['#test-btn', '#save-btn']) {
      await page.locator(selector).click();
      await expect(page.locator('#status')).toContainText('Enter an HTTP or HTTPS Snipo URL without credentials.');
    }
    expect(requests).toBe(0);
    expect(await background.evaluate(async () => (await chrome.storage.sync.get('instanceUrl')).instanceUrl)).toBeUndefined();
  });
}

test('saving a non-loopback HTTP URL requires confirmation while loopback HTTP does not', async ({ page, context, extensionId }) => {
  const background = context.serviceWorkers().find(worker => worker.url().includes(extensionId));
  let remoteRequests = 0;
  await page.route('http://remote.test/**', route => {
    remoteRequests++;
    return route.fulfill({ json: { data: [] } });
  });
  await page.route('http://127.0.0.1:8080/**', route => route.fulfill({ json: { data: [] } }));
  await page.goto(`chrome-extension://${extensionId}/options/options.html`);
  await page.locator('[data-tab="tab-settings"]').click();
  await page.locator('#instanceUrl').fill('http://remote.test');
  await page.locator('#apiKey').fill('test-only-token');

  page.once('dialog', dialog => dialog.dismiss());
  await page.locator('#save-btn').click();
  await expect(page.locator('#status')).toContainText('Save cancelled.');
  expect(remoteRequests).toBe(0);
  expect(await background.evaluate(async () => (await chrome.storage.sync.get('instanceUrl')).instanceUrl)).toBeUndefined();

  let prompts = 0;
  page.once('dialog', dialog => { prompts++; dialog.accept(); });
  await page.locator('#save-btn').click();
  await expect(page.locator('#status')).toContainText('Settings saved.');
  expect(prompts).toBe(1);
  expect(remoteRequests).toBe(1);

  let loopbackPrompts = 0;
  const onDialog = dialog => { loopbackPrompts++; dialog.dismiss(); };
  page.on('dialog', onDialog);
  await page.locator('#instanceUrl').fill('http://127.0.0.1:8080');
  await page.locator('#save-btn').click();
  await expect(page.locator('#status')).toContainText('Settings saved.');
  page.off('dialog', onDialog);
  expect(loopbackPrompts).toBe(0);
});

test('interactive templates fill capture fields and preserve every edited file', async ({ page, context, extensionId }) => {
  const background = context.serviceWorkers().find(worker => worker.url().includes(extensionId));
  await background.evaluate(async () => {
    await chrome.storage.sync.set({ instanceUrl: 'https://snipo.test', apiKey: 'test', interactiveMode: true });
    self.fetch = async (url, options) => {
      const pathname = new URL(url).pathname;
      const origin = { id: 'capture', revision: 2, name: 'Research note' };
      if (pathname.endsWith('/templates')) {
        return Response.json({ data: [ { ...origin, purpose: 'Capture research', filenames: ['note.md', 'source.txt', 'README.md'] } ], pagination: { totalPages: 1 } });
      }
      if (pathname.endsWith('/templates/capture')) {
        return Response.json({ data: { ...origin, definition: { name: origin.name, fields: [
          { key: 'selection', label: 'Excerpt', type: 'multiline', source: 'selection' },
          { key: 'url', label: 'Source URL', type: 'text', source: 'url' },
          { key: 'title', label: 'Source title', type: 'text', source: 'page_title' }
        ] } } });
      }
      if (pathname.endsWith('/render')) {
        self.renderTemplatePayload = JSON.parse(options.body);
        const { values } = self.renderTemplatePayload;
        const content = '# ' + values.title + '\n' + values.selection;
        return Response.json({ data: {
          title: values.title, description: '', content, language: 'markdown', is_public: false, template_origin: origin,
          files: [
            { filename: 'note.md', content, language: 'markdown' },
            { filename: 'source.txt', content: values.url, language: 'plaintext' },
            { filename: 'README.md', content: '# Capture bundle', language: 'markdown' }
          ]
        } });
      }
      if (pathname.endsWith('/snippets') && options.method === 'POST') {
        self.savedTemplatePayload = JSON.parse(options.body);
        return Response.json({ data: { id: 'saved' } });
      }
      return Response.json({ data: [] });
    };
  });
  await page.route('https://code.test/**', route => route.fulfill({
    contentType: 'text/html', body: '<title>A captured page</title><pre><code>    first line\nsecond line</code></pre>'
  }));
  await page.goto('https://code.test/research');
  const dialog = await openSaveWindow(page, context);
  await expect(dialog.locator('#snipo-template-picker option')).toHaveText(['Save selection', 'Research note']);
  await dialog.getByRole('combobox', { name: 'Template', exact: true }).selectOption('capture');
  await expect(dialog.locator('#snipo-save')).toBeDisabled();
  await expect(dialog.getByLabel('Source URL')).toHaveValue('https://code.test/research');
  await expect(dialog.getByLabel('Source title')).toHaveValue('A captured page');
  await expect(dialog.getByLabel('Excerpt')).toHaveValue('    first line\nsecond line');
  await dialog.getByRole('button', { name: 'Preview draft' }).click();
  await dialog.getByText('source.txt', { exact: true }).click();
  await dialog.getByLabel('Content (plaintext)', { exact: true }).fill('Edited source URL');
  await dialog.getByRole('button', { name: 'Change template values…', exact: true }).click();
  dialog.once('dialog', prompt => prompt.dismiss());
  await dialog.getByRole('button', { name: 'Regenerate draft', exact: true }).click();
  await expect(dialog.getByLabel('Content (plaintext)', { exact: true })).toHaveValue('Edited source URL');
  dialog.once('dialog', prompt => prompt.dismiss());
  await dialog.getByRole('combobox', { name: 'Template', exact: true }).selectOption('');
  await expect(dialog.getByRole('combobox', { name: 'Template', exact: true })).toHaveValue('capture');

  await dialog.locator('#snipo-save').click();
  await expect.poll(() => background.evaluate(() => self.savedTemplatePayload?.files[1].content)).toBe('Edited source URL');
  const payload = await background.evaluate(() => self.savedTemplatePayload);
  expect(payload.files.map(file => file.filename)).toEqual(['note.md', 'source.txt', 'README.md']);
  expect(payload.template_origin.revision).toBe(2);
  expect(payload.is_public).toBe(false);
});
