#!/usr/bin/env node
// Browser regression checks for the shared CSS, using the existing Playwright workspace dependency.
// Run with npm run test:web; SNIPO_TEST_BROWSER can select chromium, firefox, or webkit.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const net = require('node:net');
const { spawn, execFileSync } = require('node:child_process');
const { chromium, firefox, webkit } = require('playwright');
const { checkMarkdownSecurity, checkLoginRedirectSecurity, checkLogoutSecurity } = require('./web-security-checks.cjs');
const browserName = process.env.SNIPO_TEST_BROWSER || 'chromium';
const browserType = { chromium, firefox, webkit }[browserName];
assert.ok(browserType, `Unsupported browser: ${browserName}`);

const root = path.resolve(__dirname, '..');
const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'snipo-web-styles-'));
const password = 'web-styles-test-password';
const palettes = {
  light: { background: 'rgb(255, 255, 255)', surface: 'rgb(248, 250, 252)',
    text: 'rgb(30, 41, 59)', muted: 'rgb(100, 116, 139)', border: 'rgb(203, 213, 225)' },
  dark: { background: 'rgb(13, 17, 23)', surface: 'rgb(22, 27, 34)',
    text: 'rgb(201, 209, 217)', muted: 'rgb(139, 148, 158)', border: 'rgb(48, 54, 61)' }
};
const primary = 'rgb(99, 102, 241)';
const primaryHover = 'rgb(79, 70, 229)';

async function expectStyle(locator, property, expected, message = `${property} should match the theme`) {
  await assertEventually(() => style(locator, property), expected, message);
}

async function assertEventually(actual, expected, message) {
  // Reduced motion still permits a short transition; sample the settled style.
  for (let attempt = 0; attempt < 20; attempt++) {
    if (await actual() === expected) return;
    await new Promise(resolve => setTimeout(resolve, 25));
  }
  assert.equal(await actual(), expected, message);
}

async function checkTheme(page, theme) {
  const palette = palettes[theme];
  assert.equal(await page.locator('html').getAttribute('data-theme'), theme);
  await expectStyle(page.locator('html'), 'colorScheme', theme);
  await expectStyle(page.locator('html'), 'backgroundColor', palette.background);
  await expectStyle(page.locator('html'), 'color', palette.text);
}

async function freePort() {
  const server = net.createServer();
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  const port = server.address().port;
  await new Promise(resolve => server.close(resolve));
  return port;
}

async function style(locator, property) {
  return locator.evaluate((element, property) => getComputedStyle(element)[property], property);
}

async function appReady(page) {
  await page.waitForFunction(() => window.Alpine &&
    document.querySelector('.app-container') &&
    !Alpine.$data(document.querySelector('.app-container')).loading);
}

async function appAction(page, method) {
  await page.evaluate(method => Alpine.$data(document.querySelector('.app-container'))[method](), method);
}

async function checkPage(page) {
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true,
    'Page should fit the viewport');
  assert.equal(await page.locator('link[href*="pico"]').count(), 0, 'No framework stylesheet');
}

async function checkTemplateWorkflow(browser, origin, password) {
  const context = await browser.newContext();
  try {
    const page = await context.newPage();
    const errors = [];
    page.on('pageerror', error => errors.push(error.message));
    await page.goto(origin + '/login');
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign In', exact: true }).click();
    await page.waitForURL(origin + '/');
    await appReady(page);

    const dialog = page.getByRole('dialog');
    let finishList;
    const waitToList = new Promise(resolve => { finishList = resolve; });
    await page.route(/\/api\/v1\/templates\?/, async route => {
      await waitToList;
      await route.continue();
    }, { times: 1 });
    try {
      await page.getByRole('button', { name: 'Templates', exact: true }).click();
      await dialog.getByText('Loading templates…', { exact: true }).waitFor();
      assert.equal(await dialog.getByText('No templates here.').isVisible(), false);
    } finally {
      finishList();
    }
    await dialog.getByText('No templates here.').waitFor();
    await dialog.getByRole('button', { name: 'Starter templates' }).click();
    await dialog.getByRole('button', { name: /Compose service/ }).click();
    await dialog.getByRole('heading', { name: 'New template', exact: true }).waitFor();
    await dialog.getByRole('button', { name: 'Add field', exact: true }).click();
    const field = dialog.locator('fieldset .template-card').last();
    await field.getByLabel('Key', { exact: true }).fill('notes');
    await field.getByLabel('Label', { exact: true }).fill('Notes');
    await field.getByRole('combobox', { name: 'Type', exact: true }).selectOption('multiline');
    const templatesURL = origin + '/api/v1/templates';
    const pendingTemplate = page.waitForResponse(response =>
      response.request().method() === 'POST' && response.url() === templatesURL);
    await dialog.getByRole('button', { name: 'Save template', exact: true }).click();
    const templateResponse = await pendingTemplate;
    assert.equal(templateResponse.status(), 201);
    const { data: initialTemplate } = await templateResponse.json();
    await dialog.getByRole('button', { name: 'Use saved template' }).waitFor();

    const templateURL = templatesURL + '/' + initialTemplate.id;
    const editElsewhere = await page.request.put(templateURL, {
      data: { revision: 1, definition: { ...initialTemplate.definition, purpose: 'Updated from another editor' } }
    });
    assert.equal(editElsewhere.status(), 200);
    await dialog.getByLabel('Purpose', { exact: true }).fill('Unsaved local edit');
    await dialog.getByRole('button', { name: 'Favorite', exact: true }).click();
    await dialog.getByRole('button', { name: 'Remove favorite', exact: true }).waitFor();
    const pendingConflict = page.waitForResponse(response =>
      response.request().method() === 'PUT' && response.url() === templateURL);
    await dialog.getByRole('button', { name: 'Save template', exact: true }).click();
    assert.equal((await pendingConflict).status(), 409);
    assert.equal(await dialog.getByLabel('Purpose', { exact: true }).inputValue(), 'Unsaved local edit');
    const { data: currentTemplate } = await (await page.request.get(templateURL)).json();
    assert.equal(currentTemplate.definition.purpose, 'Updated from another editor');
    assert.equal(currentTemplate.favorite, true);

    page.once('dialog', prompt => prompt.dismiss());
    await dialog.getByRole('button', { name: 'Close templates', exact: true }).click();
    assert.equal(await dialog.getByLabel('Purpose', { exact: true }).inputValue(), 'Unsaved local edit');
    page.once('dialog', prompt => prompt.accept());
    await dialog.getByRole('button', { name: 'Close templates', exact: true }).click();

    await page.getByRole('button', { name: 'From template…', exact: true }).click();
    await dialog.getByRole('searchbox', { name: 'Search templates' }).fill('env.example');
    await dialog.getByRole('button', { name: /Compose service/ }).click();
    await dialog.getByLabel('Service name *', { exact: true }).fill('redis');
    assert.equal(await dialog.getByRole('textbox', { name: 'Notes', exact: true }).getAttribute('required'), null);
    const yamlWorker = page.waitForResponse(response => response.url().endsWith('/worker-yaml.js'));
    await dialog.getByRole('button', { name: 'Open draft' }).click();
    await page.waitForFunction(() => Alpine.$data(document.querySelector('.app-container')).codeEditor);
    assert.ok((await yamlWorker).ok(), 'The YAML worker should load for the Compose draft');
    const edited = await page.evaluate(async () => {
      const app = Alpine.$data(document.querySelector('.app-container'));
      const state = { title: app.editingSnippet.title, files: app.editingSnippet.files.map(file => file.filename) };
      app.selectFile(1);
      await app.$nextTick();
      app.codeEditor.setValue('SERVICE_IMAGE=redis:alpine');
      return state;
    });
    assert.deepEqual(edited, { title: 'redis Compose service', files: ['compose.yaml', '.env.example', 'README.md'] });
    const pending = page.waitForResponse(response =>
      response.request().method() === 'POST' && response.url().endsWith('/api/v1/snippets'));
    await page.getByRole('button', { name: 'Save', exact: true }).click();
    const created = await pending;
    assert.equal(created.status(), 201, await created.text());
    const { data } = await created.json();
    assert.equal(data.files.length, 3);
    assert.equal(data.files[1].content, 'SERVICE_IMAGE=redis:alpine');
    assert.equal(data.template_origin.revision, 2);
    assert.equal(data.is_public, false);
    assert.deepEqual(errors, []);
    console.log('PASS: web template revision conflict, discard prompt, render, and multi-file save');
  } finally {
    await context.close();
  }
}

async function checkTemplateMobileLayout(browser, origin, password) {
  const context = await browser.newContext({ viewport: { width: 390, height: 844 } });
  try {
    const page = await context.newPage();
    await page.goto(origin + '/login');
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign In', exact: true }).click();
    await page.waitForURL(origin + '/');
    await appReady(page);

    const name = 'NetworkMigration'.repeat(11);
    const filename = 'runbook'.repeat(26) + '.md';
    const saved = await page.request.post(origin + '/api/v1/templates', { data: {
      name, title: 'Network migration', files: [{ filename, language: 'markdown', content: '# Steps' }],
    } });
    assert.equal(saved.status(), 201);
    await page.getByRole('button', { name: 'Toggle navigation' }).click();
    await page.getByRole('button', { name: 'Templates', exact: true }).click();
    const dialog = page.getByRole('dialog');
    const result = dialog.getByRole('button', { name: new RegExp(name) });
    const fits = () => dialog.evaluate(element => element.scrollWidth <= element.clientWidth + 1);
    await result.waitFor();
    assert.ok(await fits(), 'Long template names and filenames should wrap in the mobile library');

    await result.click();
    await dialog.getByRole('heading', { name, exact: true }).waitFor();
    assert.ok(await fits(), 'The mobile template editor should stay within the viewport');
    await dialog.getByRole('button', { name: 'Close templates', exact: true }).click();
    await dialog.waitFor({ state: 'hidden' });
    console.log('PASS: mobile template library and editor fit long names');
  } finally {
    await context.close();
  }
}

(async () => {
  let server;
  let browser;
  try {
    const binary = path.join(temp, 'snipo');
    execFileSync('go', ['build', '-o', binary, './cmd/server'], { cwd: root, stdio: 'inherit' });
    const port = await freePort();
    const basePath = process.env.SNIPO_TEST_BASE_PATH || '';
    const origin = `http://127.0.0.1:${port}${basePath}`;
    const log = fs.openSync(path.join(temp, 'server.log'), 'a');
    server = spawn(binary, ['serve'], {
      cwd: temp,
      env: { ...process.env, SNIPO_HOST: '127.0.0.1', SNIPO_PORT: String(port),
        SNIPO_DB_PATH: path.join(temp, 'test.db'), SNIPO_MASTER_PASSWORD: password,
        SNIPO_DISABLE_AUTH: 'false', SNIPO_DEMO_MODE: 'false', SNIPO_BASE_PATH: basePath,
        SNIPO_RATE_LIMIT_ADMIN: '2500', SNIPO_RATE_LIMIT_WRITE: '2500', SNIPO_RATE_LIMIT_READ: '2500',
        SNIPO_SESSION_SECRET: 'web-styles-test-session-secret',
        SNIPO_ENCRYPTION_SALT: 'web-styles-test-encryption-salt' },
      stdio: ['ignore', log, log]
    });
    fs.closeSync(log);
    let ready = false;
    for (let attempt = 0; attempt < 100; attempt++) {
      try {
        ready = (await fetch(origin + '/ping', { signal: AbortSignal.timeout(500) })).ok;
        if (ready) break;
      } catch { /* Wait for the isolated test server. */ }
      await new Promise(resolve => setTimeout(resolve, 100));
    }
    assert.ok(ready, `Server did not start. See ${temp}/server.log`);
    browser = await browserType.launch({ headless: true });
    await checkLoginRedirectSecurity(browser, origin, password);
    await checkLogoutSecurity(browser, origin, password);
    await checkTemplateWorkflow(browser, origin, password);
    await checkTemplateMobileLayout(browser, origin, password);

    for (const width of [1440, 390]) {
      for (const theme of ['light', 'dark']) {
        const context = await browser.newContext({ viewport: { width, height: 1000 }, reducedMotion: 'reduce' });
        const page = await context.newPage();
        const badAssets = [];
        const loadedWorkers = new Set();
        const pageErrors = [];
        page.on('pageerror', error => { pageErrors.push(error.message); console.error(page.url(), error.stack); });
        page.on('console', message => { if (message.type() === 'warning' && message.text().includes('Alpine')) console.error(message.text()); });
        page.on('response', response => {
          if (response.ok()) loadedWorkers.add(new URL(response.url()).pathname.split('/').pop());
          if (response.url().includes('/static/')) {
            if (!response.ok() || !/\/static\/v\/[a-f0-9]{64}\//.test(new URL(response.url()).pathname)) {
              badAssets.push(response.url());
            }
          }
        });
        await page.addInitScript(theme => {
          if (!localStorage.getItem('snipo-theme')) localStorage.setItem('snipo-theme', theme);
        }, theme);
        await page.goto(origin + '/login');
        await page.waitForFunction(() => !!window.Alpine);
        await page.evaluate(() => document.fonts.ready);
        await checkPage(page);
        const rem = 16;
        assert.equal(await style(page.locator('html'), 'fontSize'), rem + 'px');
        assert.equal(await style(page.locator('.login-card'), 'width'), width === 1440 ? '400px' : '326px');
        assert.equal(await style(page.locator('#password'), 'height'), rem * 3.125 + 'px');
        assert.equal(await style(page.locator('label[for="password"]'), 'marginBottom'), rem * 0.375 + 'px');
        await checkTheme(page, theme);
        await expectStyle(page.locator('.login-card'), 'backgroundColor', palettes[theme].surface);
        const signIn = page.getByRole('button', { name: 'Sign In', exact: true });
        await signIn.focus();
        await expectStyle(signIn, 'backgroundColor', primary, 'Focused primary button keeps its brand color');
        await signIn.hover();
        await expectStyle(signIn, 'backgroundColor', primaryHover, 'Primary hover must not turn blue');
        await expectStyle(signIn, 'color', 'rgb(255, 255, 255)');
        await page.screenshot({ path: path.join(temp, `${width}-${theme}-login.png`) });
        await page.locator('#password').fill(password);
        await page.getByRole('button', { name: 'Sign In', exact: true }).click();
        await page.waitForURL(origin + '/');
        await appReady(page);
        await checkPage(page);
        assert.equal(await style(page.locator('.sidebar-nav'), 'display'), 'block');

        // Start a note in a folder and type immediately into its Markdown body.
        const folderResponse = await page.request.post(origin + '/api/v1/folders', { data: { name: 'Notes ' + width + ' ' + theme } });
        assert.ok(folderResponse.ok(), await folderResponse.text());
        const { data: noteFolder } = await folderResponse.json();
        await page.goto(origin + '/?folder=' + noteFolder.id);
        await appReady(page);
        const newNote = page.getByRole('button', { name: 'New note', exact: true });
        await newNote.click();
        const noteBody = page.getByRole('textbox', { name: 'Note body' });
        await page.waitForFunction(() => document.activeElement?.getAttribute('aria-label') === 'Note body');
        await page.waitForFunction(() => new URL(location.href).searchParams.get('note') === 'true');
        await page.reload();
        await appReady(page);
        await noteBody.fill('# Deployment notes');
        await page.getByRole('textbox', { name: 'Note title' }).fill('Deployment ' + width + ' ' + theme);
        await page.getByRole('button', { name: 'Preview', exact: true }).click();
        await page.getByRole('heading', { name: 'Deployment notes', exact: true }).waitFor();
        await page.getByRole('button', { name: 'Save', exact: true }).click();
        await page.waitForFunction(() => !!new URL(location.href).searchParams.get('snippet'));
        const noteID = new URL(page.url()).searchParams.get('snippet');
        const { data: note } = await (await page.request.get(origin + '/api/v1/snippets/' + noteID)).json();
        assert.equal(note.kind, 'note');
        assert.equal(note.language, 'markdown');
        assert.equal(note.content, '# Deployment notes');
        assert.equal(note.files, undefined);
        assert.equal(note.folders[0].id, noteFolder.id);
        assert.equal(note.is_public, false);
        await page.locator('.note-reader').getByRole('heading', { name: 'Deployment notes', exact: true }).waitFor();
        await page.getByRole('button', { name: 'Edit', exact: true }).click();
        await page.getByRole('combobox', { name: 'Format' }).selectOption('plaintext');
        await noteBody.fill('One  line\nSecond line');
        await page.getByRole('button', { name: 'Save', exact: true }).click();
        const plain = page.locator('.note-reader .note-plain');
        await plain.waitFor();
        assert.equal(await plain.textContent(), 'One  line\nSecond line');
        await page.locator('.new-snippet-button').click();
        await page.waitForFunction(() => document.activeElement?.matches('.editor-title-input'));
        assert.equal(await page.evaluate(() => Alpine.$data(document.querySelector('.app-container')).activeFile.filename), 'snippet.txt');
        await page.goto(origin + '/');
        await appReady(page);

        // Switch in both directions without reloading; saved colors must survive reload.
        for (const activeTheme of [theme === 'light' ? 'dark' : 'light', theme]) {
          await page.getByTitle('Toggle theme', { exact: true }).click();
          await checkTheme(page, activeTheme);
          assert.equal(await page.evaluate(() => localStorage.getItem('snipo-theme')), activeTheme);
          await page.reload();
          await appReady(page);
          await checkTheme(page, activeTheme);
        }

        // A Markdown file in a mixed-language snippet can become its folder's overview.
        const overviewFolderResponse = await page.request.post(origin + '/api/v1/folders', { data: { name: 'Runbooks ' + width + ' ' + theme } });
        assert.ok(overviewFolderResponse.ok(), await overviewFolderResponse.text());
        const { data: overviewFolder } = await overviewFolderResponse.json();
        const overviewResponse = await page.request.post(origin + '/api/v1/snippets', { data: {
          title: 'Recovery ' + width + ' ' + theme, folder_id: overviewFolder.id, language: 'bash', content: 'echo hello',
          files: [{ filename: 'hello.sh', language: 'bash', content: 'echo hello' },
            { filename: 'overview.md', language: 'markdown', content: '# Recovery instructions\n\nKeep this handy.' }]
        } });
        assert.ok(overviewResponse.ok(), await overviewResponse.text());
        const { data: overviewNote } = await overviewResponse.json();
        await page.goto(origin + '/?folder=' + overviewFolder.id + '&snippet=' + overviewNote.id);
        await appReady(page);
        await page.locator('.editor-more > summary').click();
        await page.getByRole('button', { name: 'Set as folder overview', exact: true }).click();
        await page.getByText('Folder overview set', { exact: true }).waitFor();
        await page.goto(origin + '/?folder=' + overviewFolder.id);
        await appReady(page);
        const overview = page.locator('.folder-overview');
        await overview.getByRole('heading', { name: 'Recovery instructions', exact: true }).waitFor();
        await overview.locator('summary').click();
        assert.equal(await overview.getByRole('heading').isVisible(), false);
        await overview.locator('summary').click();
        await overview.getByRole('button', { name: /Open overview note/ }).click();
        await page.locator('.preview-code-wrapper .preview-markdown-scroll').getByRole('heading', { name: 'Recovery instructions' }).waitFor();
        await page.getByTitle('Back', { exact: true }).click();
        await overview.getByRole('button', { name: 'Remove overview' }).click();
        await overview.waitFor({ state: 'detached' });
        const { data: folderAfter } = await (await page.request.get(origin + '/api/v1/folders/' + overviewFolder.id)).json();
        assert.equal(folderAfter.overview_snippet_id, undefined);
        assert.ok((await page.request.get(origin + '/api/v1/snippets/' + overviewNote.id)).ok());
        await page.goto(origin + '/');
        await appReady(page);

        // Real controls must remain keyboard accessible, visibly focused, and themed.
        await appAction(page, 'openSettings');
        const modal = page.locator('.settings-page');
        const inactiveTab = modal.locator('.settings-tab:not(.active)').first();
        await inactiveTab.hover();
        await expectStyle(inactiveTab, 'color', palettes[theme].text, 'Tab hover uses theme text, not button white');
        await expectStyle(inactiveTab, 'backgroundColor', palettes[theme].surface);
        const checkbox = modal.locator('input[type="checkbox"]:visible').first();
        await checkbox.focus();
        assert.notEqual(await style(checkbox, 'boxShadow'), 'none');
        const wasChecked = await checkbox.isChecked();
        await checkbox.press('Space');
        assert.equal(await checkbox.isChecked(), !wasChecked);
        await checkbox.press('Space');
        await modal.locator('.settings-tab').filter({ hasText: 'Appearance' }).click();
        const select = modal.locator('select:visible').first();
        await select.focus();
        assert.notEqual(await style(select, 'boxShadow'), 'none', 'Select focus must remain visible');
        await expectStyle(select, 'backgroundColor', palettes[theme].surface, 'Focused component controls keep their surface color');
        await expectStyle(select, 'color', palettes[theme].text);
        const summary = modal.locator('summary');
        await modal.locator('textarea').focus();
        await page.keyboard.press('Tab');
        assert.equal(await summary.evaluate(el => el === document.activeElement), true);
        await page.keyboard.press('Enter');
        assert.notEqual(await style(summary, 'outlineStyle'), 'none');
        assert.equal(await modal.locator('details').getAttribute('open'), '');
        const disabled = modal.locator('button:disabled').first();
        assert.equal(await style(disabled, 'opacity'), '0.5');
        await page.screenshot({ path: path.join(temp, `${width}-${theme}-settings.png`) });
        await page.evaluate(() => document.activeElement.blur());
        await appAction(page, 'closeSettings');

        if (width === 1440 && theme === 'light') await checkMarkdownSecurity(page, origin, password);

        // Drive real Markdown controls and intercept writes to verify the clipboard payload.
        await page.evaluate(() => {
          window.copiedBlocks = [];
          Object.defineProperty(navigator, 'clipboard', {
            configurable: true,
            value: { writeText: text => {
              if (window.rejectCopy) return Promise.reject(new Error('Clipboard denied'));
              window.copiedBlocks.push(text);
              return Promise.resolve();
            } }
          });
        });
        const markdown = '# Copy examples\n\nInline `not a block`\n\n```html\n  <tag>&</tag>\n\n```\n\n```\nsecond  \n```';
        const copyFixture = await page.request.post(origin + '/api/v1/snippets', { data: {
          title: 'Block copy ' + width + ' ' + theme, language: 'markdown', content: markdown,
          files: [{ filename: 'blocks.md', language: 'markdown', content: markdown },
            { filename: 'empty.md', language: 'markdown', content: '' }]
        } });
        assert.ok(copyFixture.ok(), await copyFixture.text());
        const { data: copyNote } = await copyFixture.json();
        await page.evaluate(async id => {
          const app = Alpine.$data(document.querySelector('.app-container'));
          await app.viewSnippet({ id });
        }, copyNote.id);
        const blockButtons = page.getByRole('button', { name: 'Copy code block', exact: true });
        await blockButtons.first().waitFor();
        assert.equal(await blockButtons.count(), 2);
        await blockButtons.first().press('Enter');
        await blockButtons.last().click();
        assert.deepEqual(await page.evaluate(() => window.copiedBlocks), ['  <tag>&</tag>\n\n', 'second  \n']);
        await page.evaluate(() => { window.rejectCopy = true; });
        await blockButtons.last().click();
        await page.getByText('Could not copy code block', { exact: true }).waitFor();
        await page.evaluate(() => {
          Alpine.$data(document.querySelector('.app-container')).activeFileIndex = 1;
        });
        await blockButtons.first().waitFor({ state: 'detached' });
        await page.goto(origin + '/');
        await appReady(page);

        // Seed through the API, then exercise the actual editor and Markdown preview.
        const created = await page.request.post(origin + '/api/v1/snippets', { data: {
          title: 'Styles regression', description: 'Theme color regression fixture', language: 'markdown', is_public: true,
          tags: ['a-long-tag-for-card-layout', 'another-tag'],
          content: '# Heading\n\nA **bold** paragraph with `code`.\n\n- First\n- Second\n\n> Quoted text\n\n| A | B |\n|---|---|\n| One | Two |'
        } });
        assert.equal(created.ok(), true);
        const { data: snippet } = await created.json();
        await page.reload();
        await appReady(page);
        const card = page.locator('.snippet-card').filter({ hasText: 'Styles regression' }).first();
        const layoutPicker = page.getByRole('combobox', { name: 'Library layout' });
        await layoutPicker.selectOption('grid');
        await expectStyle(card.locator('.snippet-card-tags'), 'display', 'none');
        await layoutPicker.selectOption('list');
        if (width === 1440) await expectStyle(card.locator('.snippet-card-tags'), 'display', 'flex');

        await expectStyle(card, 'backgroundColor', palettes[theme].background);
        await expectStyle(card, 'borderTopColor', palettes[theme].border);
        await expectStyle(card.locator('.snippet-card-title'), 'color', palettes[theme].text);
        await expectStyle(card.locator('.snippet-card-description'), 'color', palettes[theme].muted);
        await page.screenshot({ path: path.join(temp, `${width}-${theme}-snippets.png`) });
        await card.locator('.snippet-card-title').click();
        await page.locator('.editor-container').waitFor({ state: 'visible' });
        const copyButton = page.getByTitle('Copy active file', { exact: true });
        await copyButton.hover();
        await expectStyle(copyButton, 'color', palettes[theme].text, 'Action hover uses theme text');
        await expectStyle(copyButton, 'borderTopColor', theme === 'light' ? 'rgb(226, 232, 240)' : palettes[theme].border);
        if (width > 900) {
          await page.getByRole('button', { name: 'Hide snippet list', exact: true }).click();
          assert.equal(await page.locator('.snippet-list').isVisible(), false);
          await page.getByRole('button', { name: 'Show snippet list', exact: true }).click();
          assert.equal(await page.locator('.snippet-list').isVisible(), true);
        }
        assert.equal(await page.locator('.snippet-details').getAttribute('open'), null);
        await checkPage(page);
        await page.screenshot({ path: path.join(temp, `${width}-${theme}-editor.png`) });
        assert.equal(await page.locator('.preview-code-wrapper .preview-markdown-scroll h1').innerText(), 'Heading');
        assert.equal(await page.locator('.preview-code-wrapper .preview-markdown-scroll table').count(), 1);
        await appAction(page, 'startEditing');
        await page.locator('#code-editor').waitFor({ state: 'visible' });
        await page.waitForFunction(() => !!Alpine.$data(document.querySelector('.app-container')).codeEditor);
        for (const engine of ['codemirror', 'monaco', 'ace']) {
          const before = await page.evaluate(() => Alpine.$data(document.querySelector('.app-container')).codeEditor.getValue());
          await appAction(page, 'openEditorSettings');
          await page.locator('#editor-engine').selectOption(engine);
          await page.waitForFunction(engine => {
            const app = Alpine.$data(document.querySelector('.app-container'));
            return app.codeEditor && !app.editorLoading && app.activeEditorEngine === engine;
          }, engine);
          await appAction(page, 'closeSettings');
          assert.equal(await page.locator('.editor-engine-indicator').innerText(), 'Editor: ' + ({ace: 'Ace', codemirror: 'CodeMirror 6', monaco: 'Monaco'})[engine]);
          assert.equal(await page.evaluate(() => Alpine.$data(document.querySelector('.app-container')).codeEditor.getValue()), before);
          await page.evaluate(() => Alpine.$data(document.querySelector('.app-container')).codeEditor.focus());
          await page.locator('#code-editor').waitFor({ state: 'visible' });
          await page.evaluate(() => Alpine.$data(document.querySelector('.app-container')).codeEditor.focus());
          await page.keyboard.type('typed');
          await page.waitForFunction(() => Alpine.$data(document.querySelector('.app-container')).activeFile.content.includes('typed'));
          await page.keyboard.press('ControlOrMeta+f');
          await page.locator(engine === 'ace' ? '.ace_search' : engine === 'codemirror' ? '.cm-search' : '.monaco-editor .find-widget').waitFor({ state: 'visible' });
          if (engine === 'codemirror') {
            assert.ok((await page.locator('.cm-search input[name="search"]').boundingBox()).height <= 32);
            assert.equal(await style(page.locator('.cm-search label').first(), 'display'), 'inline-flex');
          }
          await page.keyboard.press('Escape');
          assert.equal(await page.evaluate(() => Alpine.$data(document.querySelector('.app-container')).isEditing), true);
          const draftContent = await page.evaluate(() => Alpine.$data(document.querySelector('.app-container')).codeEditor.getValue());
          await page.reload();
          await page.waitForFunction(engine => {
            const app = Alpine.$data(document.querySelector('.app-container'));
            return app.codeEditor && !app.editorLoading && app.activeEditorEngine === engine;
          }, engine);
          assert.equal(await page.evaluate(() => Alpine.$data(document.querySelector('.app-container')).codeEditor.getValue()), draftContent);
          const editorSelector = engine === 'ace' ? '#code-editor.ace_editor' : engine === 'codemirror' ? '#code-editor .cm-editor' : '#code-editor .monaco-editor';
          const editorSurface = page.locator(editorSelector);
          if (engine === 'ace') {
            const original = await page.evaluate(() => Alpine.$data(document.querySelector('.app-container')).codeEditor.getValue());
            await page.evaluate(() => {
              const editor = Alpine.$data(document.querySelector('.app-container')).codeEditor;
              editor.setValue('const reviewValue = 42;\nreview');
              editor.setLanguage('javascript');
              editor.focus();
            });
            await page.keyboard.press('ArrowDown');
            await page.keyboard.press('End');
            await page.keyboard.press('Control+Space');
            await page.locator('.ace_autocomplete').waitFor({ state: 'visible' });
            await page.keyboard.press('Escape');
            await page.evaluate(original => {
              const app = Alpine.$data(document.querySelector('.app-container'));
              app.codeEditor.setValue(original);
              app.codeEditor.setLanguage(app.activeFile.language);
            }, original);
          }
          const background = await style(editorSurface, 'backgroundColor');
          await page.getByTitle('Toggle theme', { exact: true }).click();
          await page.waitForFunction(({ selector, background }) => getComputedStyle(document.querySelector(selector)).backgroundColor !== background, { selector: editorSelector, background });
          await page.getByTitle('Toggle theme', { exact: true }).click();
          await expectStyle(editorSurface, 'backgroundColor', background);

          if (engine === 'monaco') {
            for (const language of ['typescript', 'json', 'html', 'css']) {
              await page.evaluate(language => {
                const app = Alpine.$data(document.querySelector('.app-container'));
                app.updateActiveFileLanguage(language);
                app.codeEditor.focus();
              }, language);
              // HTML/CSS start their worker on completion rather than validation.
              for (let attempt = 0; attempt < 30 && !loadedWorkers.has(`monaco-${language}-worker.js`); attempt++) {
                await page.keyboard.press('Control+Space');
                await page.waitForTimeout(100);
              }
              assert.ok(loadedWorkers.has(`monaco-${language}-worker.js`), `${language} worker loads locally`);
              await page.keyboard.press('Escape');
            }
            await page.evaluate(() => Alpine.$data(document.querySelector('.app-container')).updateActiveFileLanguage('markdown'));
          }

          await page.evaluate(() => {
            const app = Alpine.$data(document.querySelector('.app-container'));
            app.editingSnippet.files.push({ filename: 'second.txt', content: 'Second file', language: 'plaintext' });
            app.selectFile(1);
          });
          await page.waitForFunction(() => Alpine.$data(document.querySelector('.app-container')).codeEditor.getValue() === 'Second file');
          await page.keyboard.press('ControlOrMeta+z');
          assert.equal(await page.evaluate(() => Alpine.$data(document.querySelector('.app-container')).codeEditor.getValue()), 'Second file');
          await page.evaluate(() => {
            const app = Alpine.$data(document.querySelector('.app-container'));
            app.selectFile(0);
            app.editingSnippet.files.pop();
          });
          await page.waitForFunction(() => Alpine.$data(document.querySelector('.app-container')).codeEditor.getValue().includes('typed'));
          await checkPage(page);
          await page.setViewportSize({ width: 1000, height: 1000 });
          const titleBox = await page.locator('.editor-title-input').boundingBox();
          const actionsBox = await page.locator('.editor-actions').boundingBox();
          assert.ok(titleBox.width >= 150, 'Narrow editor retains a usable title field');
          assert.ok(actionsBox.y >= titleBox.y + titleBox.height - 1, 'Actions wrap below the title in a narrow editor');
          await page.setViewportSize({ width, height: 1000 });
          await page.screenshot({ path: path.join(temp, `${width}-${theme}-${engine}.png`) });
          assert.equal(await page.evaluate(() => localStorage.getItem('snipo-editor')), engine);
          await page.evaluate(() => Alpine.$data(document.querySelector('.app-container')).codeEditor.focus());
          await page.keyboard.press('ControlOrMeta+s');
          await page.waitForFunction(() => !Alpine.$data(document.querySelector('.app-container')).isEditing);
          const persisted = await (await page.request.get(origin + '/api/v1/snippets/' + snippet.id)).json();
          assert.ok(persisted.data.files[0].content.includes('typed'));
          await appAction(page, 'startEditing');
          await page.reload();
          await appReady(page);
          await page.waitForFunction(engine => {
            const app = Alpine.$data(document.querySelector('.app-container'));
            return app.codeEditor && app.activeEditorEngine === engine;
          }, engine);

        }
        const detailsToggle = page.getByTitle('Toggle details panel', { exact: true });
        if (await page.locator('.editor-details-sidebar').evaluate(el => el.classList.contains('details-collapsed'))) {
          await detailsToggle.click();
        }
        const description = page.locator('#snippet-description');
        const language = page.locator('.editor-details-sidebar .language-select-full');
        assert.equal(await style(description, 'fontSize'), await style(language, 'fontSize'));
        assert.equal(await style(description, 'paddingLeft'), await style(language, 'paddingLeft'));
        assert.equal(await style(description, 'height'), '64px');
        await description.fill(Array(12).fill('A longer snippet description.').join('\n'));
        assert.equal(await style(description, 'height'), '64px');
        assert.equal(await description.evaluate(el => el.scrollHeight > el.clientHeight), true);
        await description.fill('A compact description.');
        await checkPage(page);
        await page.screenshot({ path: path.join(temp, `${width}-${theme}-details.png`) });
        const title = page.locator('.editor-title-input');
        await title.fill('مقتطف تجريبي');
        await title.press('Tab');
        assert.equal(await style(title, 'direction'), 'rtl');
        await title.fill('Styles regression');
        await page.evaluate(() => {
          const app = Alpine.$data(document.querySelector('.app-container'));
          app.codeEditor.setValue(app.codeEditor.getValue() + '\n\nSaved through the editor.', -1);
        });
        await appAction(page, 'saveSnippet');
        await page.waitForFunction(() => {
          const app = Alpine.$data(document.querySelector('.app-container'));
          return app.showEditor && !app.isEditing && app.saveState === 'saved';
        });
        const saved = await (await page.request.get(origin + '/api/v1/snippets/' + snippet.id)).json();
        assert.ok(saved.data.files[0].content.includes('Saved through the editor.'));
        await page.reload();
        await appReady(page);
        await page.locator('.editor-container').waitFor({ state: 'visible' });
        assert.equal(await page.locator('.login-container').count(), 0, 'Authenticated refresh must not render login');
        await checkPage(page);

        await page.goto(origin + '/s/' + snippet.id);
        await page.waitForFunction(() => window.Alpine &&
          !Alpine.$data(document.querySelector('[x-data]')).loading);
        assert.equal(await page.locator('.public-title').innerText(), 'Styles regression');
        await checkTheme(page, theme);
        await expectStyle(page.locator('.public-header'), 'backgroundColor', palettes[theme].background);
        const download = page.getByTitle('Download file', { exact: true });
        await download.hover();
        await expectStyle(download, 'backgroundColor', palettes[theme].border, 'Public file actions use the theme hover surface');
        await page.screenshot({ path: path.join(temp, `${width}-${theme}-public.png`) });
        await checkPage(page);
        assert.deepEqual(badAssets, [], 'All stylesheets and scripts must load locally');
        assert.deepEqual(pageErrors, [], 'No JavaScript initialization or interaction errors');
        if (width === 1440 && theme === 'light') {
          const fallback = await context.newPage();
          await fallback.route('**/vendor/editors/codemirror.js', route => route.abort());
          await fallback.goto(origin + '/?snippet=' + snippet.id + '&edit=true');
          await appReady(fallback);
          await fallback.waitForFunction(() => !!Alpine.$data(document.querySelector('.app-container')).codeEditor);
          const original = await fallback.evaluate(() => Alpine.$data(document.querySelector('.app-container')).codeEditor.getValue());
          await fallback.evaluate(() => Alpine.$data(document.querySelector('.app-container')).changeEditor('codemirror'));
          assert.equal(await fallback.evaluate(() => Alpine.$data(document.querySelector('.app-container')).activeEditorEngine), 'ace');
          assert.equal(await fallback.evaluate(() => Alpine.$data(document.querySelector('.app-container')).codeEditor.getValue()), original);
          assert.equal(await fallback.locator('.editor-engine-indicator').innerText(), 'Editor: Ace (fallback)');
          await fallback.close();
        }
        await context.close();
        console.log(`PASS: ${browserName} ${width}px ${theme}: login, settings, native controls, editor, Markdown, RTL, public page`);
      }
    }
  } finally {
    if (browser) await browser.close();
    if (server && server.exitCode === null && server.signalCode === null) {
      const exited = new Promise(resolve => server.once('exit', resolve));
      server.kill();
      await exited;
    }
    console.log('Test artifacts: ' + temp);
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
