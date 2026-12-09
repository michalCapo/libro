package components

import (
	"os/exec"
	"strings"
	"testing"
)

func TestBrowserShortcutKeyPassthrough(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	const harness = `
const assert = require('node:assert/strict');
const vm = require('node:vm');
let script = '';
process.stdin.on('data', data => script += data);
process.stdin.on('end', () => {
  const start = script.indexOf('var browserShortcutsSource =');
  const end = script.indexOf('window.__libroOpenConsole =', start);
  assert.ok(start >= 0 && end > start);
  const context = { window: {}, document: {
    activeElement: null,
    addEventListener(name, fn) { if (name === 'keydown') this.keydown = fn; },
  }, console: { log(message) { logged.push(message); } } };
  const logged = [];
  context.window.addEventListener = () => {};
  let scrolls = 0;
  context.window.scrollBy = () => scrolls++;
  vm.runInNewContext(script.slice(start, end), context);
  assert.equal(context.browserShortcutsSource('secret'), true);
  assert.equal(context.browserShortcutsSource('other'), false, 'a second install keeps the first key');
  assert.deepEqual(logged, ['__libro:inputblur:secret'], 'focus messages carry the key');
  function press(key) {
    let handled = false;
    context.document.keydown({ key,
      preventDefault() { handled = true; },
      stopPropagation() { handled = true; },
    });
    return handled;
  }
  // Libro's main process handles tool keys; the page must not be able to fake them.
  for (const key of ['/', 'n', 'N', 'Escape', 'b', 'f', 'y', 'c', 'Enter', 'o', 'p', 'a', 'r']) {
    assert.equal(press(key), false, key + ' must pass through');
  }
  assert.equal(press('j'), true);
  assert.equal(scrolls, 1);
  let blurred = false;
  context.document.activeElement = { tagName: 'TEXTAREA', blur() { blurred = true; } };
  assert.equal(press('Escape'), false);
  assert.equal(blurred, false);
  assert.equal(press('j'), false);
  context.document.activeElement = null;
  context.window.__libroBrowserMode = 'insert';
  assert.equal(press('j'), false);
});
`
	cmd := exec.Command(node, "-e", harness)
	cmd.Stdin = strings.NewReader(BrowserJS())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser shortcut passthrough failed: %v\n%s", err, output)
	}
}

func TestBrowserRuntimeNavigation(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	const harness = `
const assert = require('node:assert/strict');
const vm = require('node:vm');
let script = '';
process.stdin.on('data', data => script += data);
process.stdin.on('end', async () => {
  for (const electron of [false, true]) {
    const listeners = {};
    const observers = [];
    const webview = {
      style: {}, getAttribute: name => name === 'data-webview-app' ? 'test' : null,
      addEventListener: (name, fn) => { listeners[name] = fn; },
      closest: () => null, setAttribute(name, value) { this[name] = value; },
      focus() {},
    };
    const notice = { style: { display: 'none' } };
    const link = { setAttribute(name, value) { this[name] = value; } };
    const loading = { remove() { this.removed = true; } };
    const iframe = {
      closest: () => ({ querySelector: () => loading }),
      style: {}, attrs: {}, hasAttribute(name) { return name in this.attrs; },
      getAttribute(name) { return this.attrs[name]; },
      setAttribute(name, value) { this.attrs[name] = value; },
      contentWindow: { location: { reload() { iframe.reloaded = true; } },
        history: { back() { iframe.back = true; }, forward() { iframe.forward = true; } } },
    };
    let currentWebview = webview;
    const document = {
      body: {}, getElementById: () => null,
      querySelector: selector => selector.startsWith('iframe[') ? iframe
        : selector.startsWith('[data-browser-fallback-notice=') ? notice
        : selector.startsWith('[data-browser-external-link=') ? link : null,
      querySelectorAll: selector => selector.startsWith('webview[') ? [currentWebview] : selector.startsWith('iframe[') ? [iframe] : [],
    };
    const window = { addEventListener() {}, focus() {} };
    if (electron) window.libroElectron = {};
    const fetch = async target => ({ ok: true, json: async () => ({ url: new URL(new URL(target, 'http://x').searchParams.get('url')).pathname.replace(/^/, 'http://localhost:9999') }) });
    const context = { window, document, URL, fetch, location: { host: 'localhost:8100' }, setTimeout() {}, MutationObserver: class { constructor(fn) { observers.push(fn); } observe() {} } };
    vm.runInNewContext(script, context);
    assert.equal(notice.style.display, 'none');
    assert.ok(!loading.removed);
    const url = 'http://localhost:3000/preview';
    window.__libroWvNavigate('test', url);
    if (electron) {
      assert.equal(window.__libroWebviews.test, webview);
      assert.equal(webview.src, url);
      assert.equal(typeof listeners['dom-ready'], 'function');
      window.libroWorkspace = {select() { assert.fail('hidden browser stole selection'); }};
      listeners.focus();
      assert.equal(iframe.style.display, 'none');
      assert.equal(notice.style.display, 'none');
      // Terminal output and action scripts never reach the panel scan.
      const added = {...webview, nodeType: 1, isConnected: true, matches: () => true};
      const inTerminal = {closest: () => ({})};
      observers[0]([{target: inTerminal, addedNodes: [added], removedNodes: [webview]}]);
      assert.equal(window.__libroWebviews.test, webview);
      // Init runs before cleanup when hydration replaces a guest.
      currentWebview = added;
      observers[0]([{target: document.body, addedNodes: [currentWebview], removedNodes: []}]);
      assert.equal(window.__libroWebviews.test, currentWebview);
      const removedFrame = {nodeType: 1, querySelectorAll: () => [webview]};
      observers[0]([{target: document.body, addedNodes: [], removedNodes: [removedFrame]}]);
      assert.equal(window.__libroWebviews.test, currentWebview);
      window.__libroWvNavigate('test', url + '/replacement');
      assert.equal(currentWebview.src, url + '/replacement');
      currentWebview.nodeType = 1;
      currentWebview.tagName = 'WEBVIEW';
      currentWebview.isConnected = false;
      observers[0]([{target: document.body, addedNodes: [], removedNodes: [currentWebview]}]);
      assert.equal(window.__libroWebviews.test, undefined);
    } else {
      assert.equal(window.__libroWebviews.test, undefined);
      await new Promise(resolve => setImmediate(resolve));
      assert.equal(iframe.attrs.src, 'http://localhost:9999/preview');
      assert.equal(iframe.style.display, 'block');
      assert.equal(notice.style.display, 'block');
      assert.equal(link.href, url);
      assert.ok(loading.removed);
      window.__libroWvReload('test');
      window.__libroWvBack('test');
      window.__libroWvForward('test');
      assert.ok(iframe.reloaded && iframe.back && iframe.forward);
    }
  }
});
`
	cmd := exec.Command(node, "-e", harness)
	cmd.Stdin = strings.NewReader(BrowserJS())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser navigation failed: %v\n%s", err, output)
	}
}

func TestBrowserFocusPreservesURLPopup(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	const harness = `
const assert = require('node:assert/strict'), vm = require('node:vm');
let script = '';
process.stdin.on('data', data => script += data);
process.stdin.on('end', () => {
  for (const name of ['focusIfSelected', 'refocusWebview']) {
    const start = script.indexOf('function ' + name + '(');
    const end = script.indexOf('\n}', start) + 2;
    let popupOpen = false, focused = 'input';
    const timers = [];
    const window = { __libroSelectedApp: 'browser', __libroActiveProject: 'thread', focus() {} };
    const document = { querySelector() { return popupOpen ? {} : null; } };
    const context = { window, document, setTimeout(fn) { timers.push(fn); } };
    const visibleStart = script.indexOf('function browserIsVisible(');
    const visibleEnd = script.indexOf('\n}', visibleStart) + 2;
    vm.runInNewContext(script.slice(visibleStart, visibleEnd) + script.slice(start, end), context);
    let visible = true;
    const webview = { isConnected:true, closest:()=>({dataset:{workspaceProject:'thread'}}), checkVisibility:()=>visible, focus() { focused = 'webview'; } };
    context[name]('browser', webview);
    assert.equal(focused, 'webview');
    popupOpen = true;
    focused = 'input';
    timers.splice(0).forEach(fn => fn());
    assert.equal(focused, 'input', name + ' retries must preserve popup focus');
    context[name]('browser', webview);
    assert.equal(focused, 'input', name + ' must preserve popup focus on dom-ready');
    popupOpen = false;
    context[name]('browser', webview);
    assert.equal(focused, 'webview', name + ' must restore focus after closing');
    focused = 'input';
    window.__libroActiveProject = 'other-thread';
    timers.splice(0).forEach(fn => fn());
    context[name]('browser', webview);
    assert.equal(focused, 'input', name + ' must ignore an inactive thread');
    window.__libroActiveProject = 'thread';
    visible = false;
    context[name]('browser', webview);
    assert.equal(focused, 'input', name + ' must ignore a hidden dock');
  }
});`
	cmd := exec.Command(node, "-e", harness)
	cmd.Stdin = strings.NewReader(BrowserJS())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser popup focus: %v\n%s", err, output)
	}
}

func TestPageAreaScreenshotPrompt(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	const harness = `
const assert = require('node:assert/strict'), vm = require('node:vm');
let script = '';
process.stdin.on('data', data => script += data);
process.stdin.on('end', async () => {
  let opened, sent, toast;
  const guest = { getWebContentsId: () => 7, executeJavaScript: async js => { opened = js; } };
  const context = {
    window: {
      libroElectron: { capturePageArea: async (id, area) => { assert.equal(id, 7); assert.equal(area.width, 80); return 'data:image/png;base64,c2VsZWN0aW9u'; } },
      __libroSendPageToolPrompt: prompt => { sent = prompt; return true; },
      __libroShowToast: title => { toast = title; },
    },
    document: {}, pageToolWebview: () => guest, pageToolButtonState() {}, pageToolNonces: {}, pageToolSubmitting: {},
    execWebviewScript: (wv, code) => Promise.resolve(wv.executeJavaScript(code)),
  };
  vm.runInNewContext(script.slice(script.indexOf('function pageToolURL('), script.indexOf('function currentAppWidth(')), context);
  // Every message belongs to a page tool session the user started.
  const receive = context.receivePageToolMessage;
  context.receivePageToolMessage = (id, kind, raw) => {
    context.pageToolNonces[id] = 'nonce';
    return receive(id, kind, JSON.stringify({...JSON.parse(raw), nonce: 'nonce'}));
  };
  const payload = { kind: 'area', url: 'http://localhost:3000/payments', area: { x: 10, y: 20, width: 80, height: 40 } };
  context.window.__libroSavePageToolImages = async (id, images) => {
    assert.equal(id, 'app');
    return images.map(data => '/tmp/' + Buffer.from(data.split(',')[1], 'base64').toString() + '.png');
  };
  await context.receivePageToolMessage('app', 'capture-area', JSON.stringify(payload));
  assert.ok(opened.includes('/tmp/selection.png'));
  assert.ok(!opened.includes('nonce'), 'the nonce does not go back to the page');
  assert.equal(sent, undefined);
  // Cancelling a tool while capture is awaiting must drop the stale prompt open.
  opened = undefined;
  const origSave = context.window.__libroSavePageToolImages;
  context.window.__libroSavePageToolImages = async (id, images) => {
    delete context.pageToolNonces[id];
    return origSave(id, images);
  };
  await context.receivePageToolMessage('app', 'capture-area', JSON.stringify(payload));
  assert.equal(opened, undefined, 'cancelled capture must not reopen the prompt');
  context.window.__libroSavePageToolImages = origSave;
  // A page cannot fake results: without the session's nonce nothing happens.
  const forged = {...payload, screenshot: '/tmp/selection.png', request: 'rm -rf'};
  context.pageToolNonces.app = 'nonce';
  await receive('app', 'selection', JSON.stringify(forged));
  await receive('app', 'selection', JSON.stringify({...forged, nonce: 'guess'}));
  delete context.pageToolNonces.app;
  await receive('app', 'selection', JSON.stringify({...forged, nonce: 'nonce'}));
  assert.equal(sent, undefined);
  context.pageToolNonces.app = 'nonce';
  await receive('app', 'end', JSON.stringify({nonce: 'nonce'}));
  assert.equal(context.pageToolNonces.app, undefined, 'closing the tool ends its session');
  payload.screenshot = '/tmp/selection.png'; payload.request = 'Move the button';
  payload.area.text = 'unwanted center text';
  payload.area.elements = [{tag: 'button', selector: '#unwanted', html: '<button>unwanted HTML</button>'}];
  await context.receivePageToolMessage('app', 'selection', JSON.stringify(payload));
  for (const text of [payload.url, payload.request, payload.screenshot]) assert.ok(sent.includes(text));
  for (const text of ['unwanted', 'Elements intersecting', 'Viewport coordinates', 'Page coordinates']) assert.ok(!sent.includes(text));
  const elementPayload = {
    kind: 'element', url: payload.url, request: 'Move this element',
    element: { selector: 'main > button.save', tag: 'button', id: 'unwanted-id', classes: 'unwanted-class',
      text: 'unwanted text', html: '<button>unwanted HTML</button>', attributes: {title: 'unwanted attribute'},
      viewportRect: {x: 10, y: 20, width: 80, height: 40} },
  };
  sent = undefined;
  await context.receivePageToolMessage('app', 'selection', JSON.stringify(elementPayload));
  assert.equal(sent, undefined, 'element selection requires its screenshot');
  await context.receivePageToolMessage('app', 'capture-area', JSON.stringify(elementPayload));
  assert.ok(opened.includes('/tmp/selection.png'));
  assert.ok(opened.includes(elementPayload.element.selector));
  elementPayload.screenshot = '/tmp/selection.png';
  await context.receivePageToolMessage('app', 'selection', JSON.stringify(elementPayload));
  for (const text of [elementPayload.url, elementPayload.request, elementPayload.element.selector, elementPayload.screenshot]) assert.ok(sent.includes(text));
  for (const text of ['unwanted', 'Outer HTML', 'Attributes:', 'Viewport rectangle', '- Tag:', '- ID:', '- Classes:']) assert.ok(!sent.includes(text));
  const pagePayload = {...payload};
  pagePayload.images = ['data:image/png;base64,example'];
  context.window.libroElectron.savePageToolImages = async (id, images) => {
    assert.equal(id, 7); assert.equal(images.length, 1); return ['data:image/png;base64,cGFzdGVk'];
  };
  await context.receivePageToolMessage('app', 'selection', JSON.stringify(pagePayload));
  assert.ok(sent.includes('Additional image: "/tmp/pasted.png"'));
  sent = undefined;
  context.window.libroElectron.savePageToolImages = async () => { throw new Error('failed'); };
  await context.receivePageToolMessage('app', 'selection', JSON.stringify(pagePayload));
  assert.equal(sent, undefined, 'attachment failure keeps the prompt for retry');
  assert.ok(opened.includes('Could not attach images'));

  opened = undefined;
  context.window.libroElectron.capturePageArea = async () => { throw new Error('failed'); };
  await context.receivePageToolMessage('app', 'capture-area', JSON.stringify(payload));
  assert.ok(opened.includes('__libroPageToolPromptClose'), 'failed capture unfreezes the page');
  assert.equal(toast, 'Screenshot failed');
  opened = undefined;
  await context.receivePageToolMessage('app', 'capture-area', JSON.stringify(elementPayload));
  assert.ok(opened.includes('__libroPageToolPromptClose'), 'failed capture unfreezes the page');
  assert.equal(toast, 'Screenshot failed');
}).on('error', error => { throw error; });`
	cmd := exec.Command(node, "-e", harness)
	cmd.Stdin = strings.NewReader(BrowserJS())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("page area screenshot failed: %v\n%s", err, output)
	}
}

func TestBrowserViewportFits(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	const harness = `
const assert = require('node:assert/strict'), vm = require('node:vm');
let source = '';
process.stdin.on('data', data => source += data);
process.stdin.on('end', () => {
  const element = () => ({style: {}, getAttribute: () => 'original', setAttribute(name, value) { this.restored = value; }});
  const frame = element(), content = element(), guest = element();
  const host = guest.parentElement = {clientWidth: 320, clientHeight: 400, setAttribute() {}, removeAttribute() {}};
  let resized, disconnected = false, level = 0;
  guest.getZoomLevel = () => level; guest.setZoomLevel = value => level = value;
  const context = {
    window: {libroElectron: {}, __libroWebviews: {test: guest}},
    document: {querySelector: selector => selector.includes('data-app-content') ? content : frame},
    mobileViewState: {}, mobileViewportOrientation: {},
    mobileSizes: {sm: {width:412,height:892}, md: {width:640,height:932}, xl: {width:720,height:1280}},
    currentAppWidth: () => 'lg', whenReady: (id, fn) => fn(),
    ResizeObserver: class {constructor(fn) {resized = fn;} observe() {} disconnect() {disconnected = true;}},
  };
  vm.runInNewContext(source.slice(source.indexOf('function applyMobileView('), source.indexOf('window.__libroToggleSelectedBrowserMobile')), context);
  vm.runInNewContext(source.slice(source.indexOf('window.__libroWvZoom ='), source.indexOf('window.__libroOpenNewTab =')), context);
  function fits(width, height) {
    assert.equal(guest.style.width, width + 'px');
    assert.equal(guest.style.height, height + 'px');
    const scale = Number(guest.style.transform.slice(6, -1));
    assert.ok(width * scale <= host.clientWidth + 1e-6);
    assert.ok(height * scale <= host.clientHeight + 1e-6);
    assert.ok(parseFloat(guest.style.top) >= -1e-6);
    assert.ok(parseFloat(guest.style.left) >= -1e-6);
  }
  for (const mode of ['sm', 'md', 'xl']) {
    for (const orientation of ['portrait', 'landscape']) {
      context.applyMobileView('test', mode, orientation);
      const size = context.mobileSizes[mode];
      const [width, height] = orientation === 'portrait' ? [size.width, size.height] : [size.height, size.width];
      fits(width, height);
      for (const step of [-1, 1, 1, 0]) {context.window.__libroWvZoom('test', step); fits(width, height);}
      host.clientWidth = 240; host.clientHeight = 180; resized(); fits(width, height);
      host.clientWidth = 1200; host.clientHeight = 900; resized(); fits(width, height);
    }
  }
  context.applyMobileView('test', 'normal');
  assert.ok(disconnected);
  for (const el of [frame, content, guest]) assert.equal(el.restored, 'original');
  assert.equal(context.mobileViewState.test, undefined);
});`
	cmd := exec.Command(node, "-e", harness)
	cmd.Stdin = strings.NewReader(BrowserJS())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("viewport fit: %v\n%s", err, output)
	}
}

func TestPageToolActivation(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	const harness = `
const assert = require('node:assert/strict');
const vm = require('node:vm');
let script = '';
process.stdin.on('data', data => script += data);
process.stdin.on('end', async () => {
  try {
    let guest;
    let executions = 0;
    let fail = false;
    const listeners = {};
    function navigate() {
      guest = vm.createContext({window: {addEventListener(name, fn) { listeners[name] = fn; }}, document: {
        documentElement: {style: {}}, activeElement: null,
        addEventListener(name, fn) { listeners[name] = fn; },
      }, console: {log() {}}});
    }
    navigate();
    const webview = {executeJavaScript(js) {
      executions++;
      if (fail) return Promise.reject(new Error('Guest was destroyed'));
      return Promise.resolve(vm.runInContext(js, guest));
    }};
    const toasts = [];
    const queued = [];
    let ready = false;
    const host = vm.createContext({window: {__libroWebviews: {test: webview},
      __libroShowToast(title) { toasts.push(title); }},
      document: {querySelector() { return null; }}, pageToolState: {}, crypto: require('node:crypto').webcrypto,
      whenReady(id, fn) { if (ready) fn(); else queued.push(fn); },
    });
    vm.runInContext(script.slice(script.indexOf('var browserShortcutsSource ='), script.indexOf('window.__libroOpenConsole =')), host);
    vm.runInContext(script.slice(script.indexOf('function pageToolButtonState('), script.indexOf('function pageToolURL(')), host);
    // A shortcut queued before dom-ready must install its own guest handlers.
    const pending = host.window.__libroTogglePageTool('test', 'annotate');
    assert.equal(executions, 0);
    assert.deepEqual(toasts, [], 'do not report success before execution');
    ready = true;
    queued.splice(0).forEach(fn => fn());
    await pending;
    assert.equal(guest.window.__libroGetPageToolMode(), 'annotate');
    assert.equal(typeof listeners.click, 'function');
    assert.deepEqual(toasts, ['Annotate mode']);
    await host.executePageToolMode('test', 'annotate');
    assert.equal(guest.window.__libroGetPageToolMode(), 'annotate', 'setting the same mode must not disable it');
    await host.window.__libroTogglePageTool('test', 'annotate');
    assert.equal(guest.window.__libroGetPageToolMode(), '');
    assert.equal(toasts.at(-1), 'Page tool off');
    // Full navigation discards guest scripts; activation must recover.
    navigate();
    await host.window.__libroTogglePageTool('test', 'area');
    assert.equal(guest.window.__libroGetPageToolMode(), 'area');
    fail = true;
    await host.window.__libroTogglePageTool('test', 'annotate');
    assert.equal(toasts.at(-1), 'Page tool unavailable');
    assert.equal(host.pageToolState.test, '');
    delete host.window.__libroWebviews.test;
    await host.window.__libroTogglePageTool('test', 'annotate');
    assert.equal(toasts.at(-1), 'Page tool unavailable');
    assert.equal(host.pageToolState.test, '');
  } catch (error) { console.error(error); process.exitCode = 1; }
});
`
	cmd := exec.Command(node, "-e", harness)
	cmd.Stdin = strings.NewReader(BrowserJS())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("page tool activation failed: %v\n%s", err, output)
	}
}
