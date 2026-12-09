const { test } = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const vm = require('node:vm')

const main = fs.readFileSync(path.join(__dirname, 'main.js'), 'utf8')
const source = main.slice(main.indexOf('// Libro\'s own page may use these'), main.indexOf('function getSupportedBrowserUserAgent('))

function setup() {
  const workspace = { mainFrame: {}, getURL: () => 'http://localhost:8100/' }
  const asked = []
  let answer = 1
  const context = {
    URL, path, fs, url: require('node:url'), os: require('node:os'), process,
    serverOrigin: 'http://localhost:8100',
    mainWindow: { isDestroyed: () => false, webContents: workspace },
    dialog: { showMessageBox: async (_window, options) => { asked.push(options.message); return { response: answer } } },
  }
  vm.runInNewContext(source, context)
  return { context, workspace, asked, answer: value => { answer = value } }
}

test('only Libro itself gets the microphone and clipboard without asking', async () => {
  const { context, workspace, asked } = setup()
  assert.equal(context.permissionAllowed(workspace, 'media', 'http://localhost:8100'), true)
  assert.equal(context.permissionAllowed(workspace, 'clipboard-read', 'http://localhost:8100'), true)
  assert.equal(context.permissionAllowed(workspace, 'display-capture', 'http://localhost:8100'), false)
  const page = { getURL: () => 'https://example.com/' }
  // A browser panel showing Libro's address is still a page, not the workspace.
  assert.equal(context.permissionAllowed(page, 'media', 'http://localhost:8100'), false)
  for (const permission of ['media', 'display-capture', 'clipboard-read', 'notifications', 'idle-detection']) {
    assert.equal(context.permissionAllowed(page, permission, 'https://example.com'), false, permission)
  }
  assert.equal(context.permissionAllowed(page, 'fullscreen', 'https://example.com'), true)
  assert.equal(await context.requestPermission(page, 'hid', { requestingUrl: 'https://example.com/' }), false)
  assert.deepEqual(asked, [], 'unknown permissions are refused without a question')
})

test('other sites get sensitive permissions only after the user allows them', async () => {
  const { context, asked, answer } = setup()
  const page = { getURL: () => 'https://meet.example/' }
  assert.equal(await context.requestPermission(page, 'media', { requestingUrl: 'https://meet.example/call' }), false)
  assert.equal(await context.requestPermission(page, 'media', { requestingUrl: 'https://meet.example/call' }), false)
  assert.equal(asked.length, 1, 'the answer is kept for the site')
  answer(0)
  assert.equal(await context.requestPermission(page, 'display-capture', { requestingUrl: 'https://meet.example/call' }), true)
  assert.equal(context.permissionAllowed(page, 'display-capture', 'https://meet.example'), true)
  assert.equal(context.permissionAllowed(page, 'display-capture', 'https://other.example'), false)
  assert.equal(await context.askPermission('null', 'media'), false, 'opaque origins are never asked')
  // Concurrent permission requests for the same site coalesce into one prompt.
  const pending = Promise.all([
    context.requestPermission(page, 'clipboard-read', { requestingUrl: 'https://meet.example/call' }),
    context.requestPermission(page, 'clipboard-read', { requestingUrl: 'https://meet.example/call' }),
  ])
  const results = await pending
  assert.deepEqual(results, [true, true])
  assert.equal(asked.length, 3, 'concurrent prompts for one permission ask once')
})

test('pages open only web and mail links outside Libro', async () => {
  const { context } = setup()
  const page = { getURL: () => 'https://example.com/' }
  for (const [target, allowed] of [['https://example.com', true], ['mailto:a@example.com', true], ['file:///etc/passwd', false], ['ms-msdt:/id', false], ['javascript:alert(1)', false]]) {
    assert.equal(await context.requestPermission(page, 'openExternal', { externalURL: target }), allowed, target)
  }
})

test('webviews load only web pages and local files', () => {
  const { context } = setup()
  for (const src of ['', 'about:blank', 'https://example.com', 'http://localhost:3000', 'file:///home/me/index.html']) {
    assert.equal(context.webviewSourceAllowed(src), true, src)
  }
  for (const src of ['javascript:alert(1)', 'chrome://settings', 'devtools://devtools/bundled/inspector.html']) {
    assert.equal(context.webviewSourceAllowed(src), false, src)
  }
})
