const { app, BrowserWindow, Menu, session, ipcMain, clipboard, webContents, WebContentsView, nativeImage, powerMonitor, nativeTheme, shell, dialog } = require('electron')
const { spawn } = require('child_process')
const url = require('url')
const fs = require('fs')
const path = require('path')
const http = require('http')
const os = require('os')
const { followLinuxTheme } = require('./linux-theme')

// Libro intentionally hosts arbitrary external pages in Electron webviews.
// Electron's CSP warning is not actionable for those guest pages in development.
process.env.ELECTRON_DISABLE_SECURITY_WARNINGS = 'true'

// Enable PipeWire for WebRTC capture on Linux.
// This is primarily required for screen sharing on modern Wayland desktops.
app.commandLine.appendSwitch('enable-features', 'WebRTCPipeWireCapturer')

// Keep native xterm panels responsive when Electron thinks the window or a
// project pane is backgrounded. This reduces timer/render throttling that makes
// terminal apps feel less like a native GPU terminal.
app.commandLine.appendSwitch('disable-background-timer-throttling')
app.commandLine.appendSwitch('disable-renderer-backgrounding')

// Prefer Alacritty-like terminal responsiveness by default: force Chromium's
// GPU/WebGL path even if the driver is on Chromium's blocklist. Set
// LIBRO_FORCE_GPU=0 to fall back to Electron's conservative defaults.
if (process.env.LIBRO_FORCE_GPU !== '0') {
  app.commandLine.appendSwitch('ignore-gpu-blocklist')
  app.commandLine.appendSwitch('enable-gpu-rasterization')
  app.commandLine.appendSwitch('enable-zero-copy')
}

// Pin Electron's profile directory so persistent webview partitions survive relaunches.
const instance = process.env.LIBRO_INSTANCE || ''
if (instance && !/^[a-z0-9][a-z0-9_-]{0,63}$/.test(instance)) throw new Error('Invalid Libro instance name')
const profileDir = path.join(app.getPath('appData'), 'libro')
app.setPath('userData', instance ? path.join(profileDir, 'instances', instance) : profileDir)
app.setName(instance ? `Libro (${instance})` : 'Libro')
if (process.platform === 'windows') {
  app.setAppUserModelId('com.michalcapo.libro')
}

const port = process.env.LIBRO_PORT || (instance ? '8101' : '8100')
const serverURL = `http://localhost:${port}`
const serverOrigin = new URL(serverURL).origin
// Libro's server accepts only requests that carry this secret, sent only to
// Libro's exact host and port. Libro passes it; a server this window starts
// itself gets a new one; an already-running holder shares it over local control.
const envAuthSecret = /^[0-9a-f]{64}$/.test(process.env.LIBRO_AUTH || '') ? process.env.LIBRO_AUTH : ''
let authSecret = envAuthSecret || require('crypto').randomBytes(32).toString('hex')
delete process.env.LIBRO_AUTH
const webviewPreloadPath = path.join(__dirname, 'webview-preload.js')
const webviewIsolatedWorldId = 1

let goProcess = null
let mainWindow = null
let isQuitting = false
let quitReady = false
let goProcessForceKillTimer = null
const webviewPreloadRegistered = new WeakSet()
const devtoolsOverlays = new Map()
const MAIN_WINDOW_ZOOM_STEP = 0.15
let lastMainWindowZoomAction = { action: '', at: 0 }
let lastResumeTerminalRefreshAt = 0

function resolveAppIconPath() {
  const candidates = [
    path.join(__dirname, '..', 'winres', 'icon.png'),
    path.join(process.resourcesPath || '', 'app', 'winres', 'icon.png'),
  ]
  for (const candidate of candidates) {
    if (candidate && fs.existsSync(candidate)) return candidate
  }
  return null
}

const appIconPath = resolveAppIconPath()
const appIcon = appIconPath ? nativeImage.createFromPath(appIconPath) : null

if (process.platform === 'darwin' && appIcon && !appIcon.isEmpty() && app.dock) {
  app.dock.setIcon(appIcon)
}

function withWebContents(id) {
  const contents = webContents.fromId(Number(id))
  if (!contents || contents.isDestroyed()) return null
  return contents
}

function panelShortcut(panel) {
  if (panel === 'elements') return { keyCode: 'C', code: 'KeyC', shift: true }
  if (panel === 'console') return { keyCode: 'J', code: 'KeyJ', shift: true }
  return null
}

function selectDevToolsPanel(devtoolsContents, panel) {
  const shortcut = panelShortcut(panel)
  if (!devtoolsContents || !shortcut) return
  const control = process.platform !== 'darwin'
  const meta = process.platform === 'darwin'
  const event = {
    type: 'keyDown',
    keyCode: shortcut.keyCode,
    code: shortcut.code,
    shift: !!shortcut.shift,
    control,
    meta,
  }
  const release = { ...event, type: 'keyUp' }
  for (const delay of [150, 325]) {
    setTimeout(() => {
      try {
        devtoolsContents.sendInputEvent(event)
        devtoolsContents.sendInputEvent(release)
      } catch (err) {
        console.error('Failed to switch DevTools panel:', err.message)
      }
    }, delay)
  }
}

function activateDevToolsPicker(devtoolsContents) {
  if (!devtoolsContents) return
  const isMac = process.platform === 'darwin'
  setTimeout(() => {
    try {
      devtoolsContents.sendInputEvent({
        type: 'keyDown',
        keyCode: 'C',
        code: 'KeyC',
        control: !isMac,
        shift: !isMac,
        meta: isMac,
        alt: isMac,
      })
      devtoolsContents.sendInputEvent({
        type: 'keyUp',
        keyCode: 'C',
        code: 'KeyC',
        control: !isMac,
        shift: !isMac,
        meta: isMac,
        alt: isMac,
      })
    } catch (err) {
      console.error('Failed to activate DevTools picker:', err.message)
    }
  }, 260)
}

function normalizeBounds(bounds) {
  if (!bounds) return null
  const x = Math.round(Number(bounds.x) || 0)
  const y = Math.round(Number(bounds.y) || 0)
  const width = Math.max(1, Math.round(Number(bounds.width) || 0))
  const height = Math.max(1, Math.round(Number(bounds.height) || 0))
  return { x, y, width, height }
}

function resetDevtoolsZoom(contents) {
  if (!contents || contents.isDestroyed()) return
  try {
    contents.setZoomLevel(0)
  } catch (err) {}
  try {
    contents.setVisualZoomLevelLimits(1, 1)
  } catch (err) {}
}

function refocusDevtoolsTarget(target) {
  if (!target || target.isDestroyed()) return
  for (const delay of [0, 40, 120, 260, 500]) {
    setTimeout(() => {
      try {
        if (mainWindow && !mainWindow.isDestroyed()) mainWindow.focus()
      } catch (err) {}
      try {
        if (!target.isDestroyed()) target.focus()
      } catch (err) {}
      try {
        if (!target.isDestroyed()) target.executeJavaScript('window.focus();').catch(() => {})
      } catch (err) {}
    }, delay)
  }
}

function destroyDevtoolsOverlay(targetId) {
  const target = withWebContents(targetId)
  const entry = target ? devtoolsOverlays.get(target.id) : devtoolsOverlays.get(Number(targetId))
  if (!entry) return
  if (mainWindow && !mainWindow.isDestroyed()) {
    try {
      if (entry.attached && mainWindow.contentView && typeof mainWindow.contentView.removeChildView === 'function') {
        mainWindow.contentView.removeChildView(entry.view)
      }
    } catch (err) {
      console.error('Failed to detach DevTools view:', err.message)
    }
  }
  try {
    if (entry.view && entry.view.webContents && !entry.view.webContents.isDestroyed()) {
      entry.view.webContents.close()
    }
  } catch (err) {
    console.error('Failed to destroy DevTools view:', err.message)
  }
  devtoolsOverlays.delete(Number(targetId))
}

function closeDevtoolsOverlay(target) {
  if (!target || target.isDestroyed()) return
  try {
    if (target.isDevToolsOpened()) {
      target.closeDevTools()
    }
  } catch (err) {}
  destroyDevtoolsOverlay(target.id)
  refocusDevtoolsTarget(target)
  if (mainWindow && !mainWindow.isDestroyed()) {
    mainWindow.webContents.send('libro-webview-devtools-closed', target.id)
  }
}

function ensureDevtoolsOverlay(targetId, bounds) {
  const target = withWebContents(targetId)
  const normalizedBounds = normalizeBounds(bounds)
  if (!target || !normalizedBounds || !mainWindow || mainWindow.isDestroyed()) return null

  let entry = devtoolsOverlays.get(target.id)
  if (!entry) {
    const view = new WebContentsView()
    entry = { view, opened: false, attached: false }
    devtoolsOverlays.set(target.id, entry)
    resetDevtoolsZoom(view.webContents)
    view.webContents.on('did-finish-load', () => {
      resetDevtoolsZoom(view.webContents)
    })
    try {
      target.setDevToolsWebContents(view.webContents)
    } catch (err) {
      console.error('Failed to bind DevTools view:', err.message)
      try { view.webContents.close() } catch (closeErr) {}
      devtoolsOverlays.delete(target.id)
      return null
    }
    view.webContents.on('before-input-event', (event, input) => {
      if (input.type !== 'keyDown' && input.type !== 'rawKeyDown') return
      const key = (input.key || '').toLowerCase()
      if (input.meta || input.control || input.alt || input.shift || key !== 'c') return
      event.preventDefault()
      closeDevtoolsOverlay(target)
    })
  }

  try {
    if (!entry.attached) {
      mainWindow.contentView.addChildView(entry.view)
      entry.attached = true
    }
    entry.view.setBounds(normalizedBounds)
    entry.view.setVisible(true)
  } catch (err) {
    console.error('Failed to place DevTools view:', err.message)
    return null
  }

  return { target, devtools: entry.view.webContents, entry }
}

// Libro's own page may use these, for example the microphone for dictation.
const libroPermissions = new Set(['media', 'fullscreen', 'clipboard-read', 'clipboard-sanitized-write', 'notifications', 'pointerLock'])
// Harmless for any page.
const pagePermissions = new Set(['fullscreen', 'pointerLock', 'clipboard-sanitized-write'])
// Other pages get these only after the user allows them for that site.
const askedPermissions = new Set(['media', 'display-capture', 'clipboard-read', 'notifications', 'idle-detection'])
const permissionLabels = {
  media: 'use your camera and microphone',
  'display-capture': 'share your screen',
  'clipboard-read': 'read your clipboard',
  notifications: 'show notifications',
  'idle-detection': 'know when you are idle',
}
// Answers per site and permission while Libro runs; pending coalesces concurrent prompts.
const permissionDecisions = new Map()
const permissionPending = new Map()

// Programs and launchers would run instead of opening, so only plain files open.
const runnableExtensions = new Set([
  '.app', '.appimage', '.application', '.appref-ms', '.bat', '.cmd', '.com', '.command', '.cpl', '.desktop', '.exe',
  '.gadget', '.hta', '.inf', '.jar', '.js', '.jse', '.lnk', '.msc', '.msi', '.msp', '.pif', '.pkg', '.ps1', '.psm1', '.py', '.pyc', '.pyo', '.pyw', '.pyz', '.pyzw',
  '.reg', '.scf', '.scr', '.sh', '.terminal', '.tool', '.url', '.vb', '.vbe', '.vbs', '.workflow', '.ws', '.wsf', '.wsh',
])

function isNetworkPath(file) {
  return /^[\\/]{2}/.test(file)
}

// Opens a terminal link in the default application. Returns an error message.
async function openLink(target) {
  target = String(target || '').trim()
  if (/^(https?|mailto):/i.test(target)) {
    try {
      await shell.openExternal(target)
      return ''
    } catch (err) {
      return 'Could not open link: ' + err.message
    }
  }
  let file = target
  if (/^file:/i.test(file)) {
    try { file = url.fileURLToPath(file) } catch (err) { return 'Invalid file link' }
  } else if (file === '~' || file.startsWith('~/')) {
    file = path.join(os.homedir(), file.slice(1))
  }
  // Network paths would send the Windows login to another computer.
  if (isNetworkPath(file)) return 'Will not open network paths'
  if (!path.isAbsolute(file)) return 'Unsupported link'
  let stat
  // Check the real file, so a link named like a picture cannot point at a program.
  try {
    file = fs.realpathSync(file)
    stat = fs.statSync(file)
  } catch (err) {
    return 'File not found: ' + file
  }
  if (isNetworkPath(file)) return 'Will not open network paths'
  // macOS apps are folders, so check the extension for folders too.
  if (runnableExtensions.has(path.extname(file).toLowerCase()) || (!stat.isDirectory() && process.platform !== 'win32' && (stat.mode & 0o111))) {
    return 'Will not open a program: ' + file
  }
  return shell.openPath(file)
}

function originOf(value) {
  try { return new URL(String(value || '')).origin } catch (err) { return '' }
}

function hasProtocol(value, protocols) {
  try { return protocols.includes(new URL(String(value || '')).protocol) } catch (err) { return false }
}

function isWebURL(value) {
  return hasProtocol(value, ['http:', 'https:'])
}

// IPC calls count only from Libro's own page, not from frames inside it.
function isMainFrameSender(event) {
  return !!mainWindow && !mainWindow.isDestroyed() && event.sender === mainWindow.webContents && event.senderFrame === mainWindow.webContents.mainFrame
}

function isLibroPage(contents, origin) {
  return origin === serverOrigin && !!contents && contents === mainWindow?.webContents
}

function permissionAllowed(contents, permission, origin) {
  if (isLibroPage(contents, origin)) return libroPermissions.has(permission)
  return pagePermissions.has(permission) || permissionDecisions.get(origin + ' ' + permission) === true
}

// Asks once per site and permission, coalescing concurrent requests.
async function askPermission(origin, permission) {
  const key = origin + ' ' + permission
  if (permissionDecisions.has(key)) return permissionDecisions.get(key)
  if (permissionPending.has(key)) return permissionPending.get(key)
  if (!isWebURL(origin) || !mainWindow || mainWindow.isDestroyed()) return false
  const pending = dialog.showMessageBox(mainWindow, {
    type: 'question',
    buttons: ['Allow', 'Block'],
    defaultId: 1,
    cancelId: 1,
    message: `Allow ${origin} to ${permissionLabels[permission] || permission}?`,
  }).then(({ response }) => {
    const allowed = response === 0
    permissionDecisions.set(key, allowed)
    return allowed
  }).finally(() => {
    permissionPending.delete(key)
  })
  permissionPending.set(key, pending)
  return pending
}

async function requestPermission(contents, permission, details) {
  if (permission === 'openExternal') return hasProtocol(details?.externalURL, ['http:', 'https:', 'mailto:'])
  const origin = originOf(details?.requestingUrl || contents?.getURL())
  if (permissionAllowed(contents, permission, origin)) return true
  if (isLibroPage(contents, origin) || !askedPermissions.has(permission)) return false
  return askPermission(origin, permission)
}

// A webview may show web pages and local files, nothing that runs code in Libro.
function webviewSourceAllowed(src) {
  return !src || src === 'about:blank' || hasProtocol(src, ['http:', 'https:', 'file:', 'data:'])
}

function getSupportedBrowserUserAgent() {
  const fallback = app.userAgentFallback || ''
  return fallback
    .replace(/\sElectron\/[^\s]+/g, '')
    .replace(/\sLibro\/[^\s]+/g, '')
    .trim()
}

function dispatchToMainWindow(js) {
  if (!mainWindow || mainWindow.isDestroyed()) return
  mainWindow.webContents.executeJavaScript(js).catch((err) => {
    console.error('Failed to dispatch shortcut JS:', err.message)
  })
}

function requestQuit(event) {
  if (quitReady) return
  event.preventDefault()
  if (isQuitting) return
  if (!mainWindow || mainWindow.isDestroyed()) {
    quitApp().catch((err) => console.error('Failed to quit cleanly:', err.message))
    return
  }
  dispatchToMainWindow(`
    if (window.__libroShowCloseDialog) {
      window.__libroShowCloseDialog();
    }
  `)
}

function moveSelectedApp(direction) {
  const focusedWindow = BrowserWindow.getFocusedWindow()
  if (!focusedWindow || focusedWindow !== mainWindow) {
    console.log(`[libro-shortcut] ignored move ${direction}: main window not focused`)
    return
  }
  console.log(`[libro-shortcut] firing move ${direction}`)
  dispatchToMainWindow(`
    if (window.__libroMoveSelectedApp) {
      window.__libroMoveSelectedApp('${direction}');
    }
  `)
}

function openMoveProjectPopup() {
  const focusedWindow = BrowserWindow.getFocusedWindow()
  if (!focusedWindow || focusedWindow !== mainWindow) {
    console.log('[libro-shortcut] ignored move-project popup: main window not focused')
    return
  }
  console.log('[libro-shortcut] firing move-project popup')
  dispatchToMainWindow(`
    if (window.__libroOpenMoveProject) {
      window.__libroOpenMoveProject();
    }
  `)
}

function triggerProjectDialogShortcut() {
  const focusedWindow = BrowserWindow.getFocusedWindow()
  if (!focusedWindow || focusedWindow !== mainWindow) {
    console.log('[libro-shortcut] ignored project dialog: main window not focused')
    return
  }
  console.log('[libro-shortcut] firing project dialog')
  dispatchToMainWindow(`
    (function(){
      var dialog = document.getElementById('project-dialog');
      var input = document.getElementById('project-input');
      if (dialog && !dialog.classList.contains('hidden')) {
        if (input) input.focus();
        return;
      }
      if (window.__libroOpenProjectDialog) window.__libroOpenProjectDialog();
    })();
  `)
}


function triggerTerminalAppShortcut() {
  const focusedWindow = BrowserWindow.getFocusedWindow()
  if (!focusedWindow || focusedWindow !== mainWindow) {
    console.log('[libro-shortcut] ignored terminal: main window not focused')
    return
  }
  console.log('[libro-shortcut] firing terminal')
  dispatchToMainWindow(`
    if (window.__libroOpenTerminalApp) {
      window.__libroOpenTerminalApp();
    }
  `)
}

function triggerBrowserAppShortcut() {
  const focusedWindow = BrowserWindow.getFocusedWindow()
  if (!focusedWindow || focusedWindow !== mainWindow) {
    console.log('[libro-shortcut] ignored browser: main window not focused')
    return
  }
  console.log('[libro-shortcut] firing browser')
  dispatchToMainWindow(`
    if (window.__libroOpenBrowserApp) {
      window.__libroOpenBrowserApp();
    }
  `)
}

function triggerNvimAppShortcut() {
  const focusedWindow = BrowserWindow.getFocusedWindow()
  if (!focusedWindow || focusedWindow !== mainWindow) {
    console.log('[libro-shortcut] ignored nvim: main window not focused')
    return
  }
  console.log('[libro-shortcut] firing nvim')
  dispatchToMainWindow(`
    if (window.__libroOpenNvimApp) {
      window.__libroOpenNvimApp();
    }
  `)
}

function triggerPiAgentShortcut() {
  const focusedWindow = BrowserWindow.getFocusedWindow()
  if (!focusedWindow || focusedWindow !== mainWindow) {
    console.log('[libro-shortcut] ignored pi agent: main window not focused')
    return
  }
  console.log('[libro-shortcut] firing pi agent')
  dispatchToMainWindow(`
    if (window.__libroOpenPiAgentApp) {
      window.__libroOpenPiAgentApp();
    }
  `)
}

function adjustMainWindowZoom(action) {
  const focusedWindow = BrowserWindow.getFocusedWindow()
  if (!focusedWindow || focusedWindow !== mainWindow || !mainWindow || mainWindow.isDestroyed()) {
    console.log(`[libro-shortcut] ignored zoom ${action}: main window not focused`)
    return
  }

  const now = Date.now()
  if (lastMainWindowZoomAction.action === action && now - lastMainWindowZoomAction.at < 80) {
    return
  }
  lastMainWindowZoomAction = { action, at: now }

  const wc = mainWindow.webContents
  const current = wc.getZoomLevel()
  if (action === 'reset') {
    wc.setZoomLevel(0)
  } else if (action === 'out') {
    wc.setZoomLevel(current - MAIN_WINDOW_ZOOM_STEP)
  } else {
    wc.setZoomLevel(current + MAIN_WINDOW_ZOOM_STEP)
  }
  console.log(`[libro-shortcut] zoom ${action}: ${wc.getZoomLevel()}`)
}

// Track input focus state per webview webContents for browser shortcut key handling.
// When an input/textarea/select/contentEditable is focused inside a webview,
// we must NOT intercept plain keys (j/k/h/l etc.) so the user can type.
const webviewInputFocused = new Map()
const webviewBrowserMode = new Map()
const webviewKeyboardPassthrough = new Map()
// Insert mode the user chose (I key or toolbar button). It stays on when focus
// leaves a text field, so canvas apps such as VNC get every key.
const webviewExplicitInsert = new Map()
// Any page can write to its console, so focus messages count only with the
// key of Libro's script in that webview (see browser.go).
const webviewMessageKeys = new Map()
const shortcutEventDedup = new Map()

// Saved workspace bindings must win over shortcuts in guest pages.
let workspaceShortcuts = new Set()
function isWorkspaceShortcut(input) {
  if (input.control && !input.meta && !input.alt && !input.shift &&
      (input.code === 'Backquote' || input.key === '`')) return true
  const key = input.key === '+' ? '=' : input.key || ''
  const binding = (input.control ? 'Ctrl+' : '') + (input.alt ? 'Alt+' : '') +
    (input.shift && input.key !== '+' ? 'Shift+' : '') + (input.meta ? 'Meta+' : '') + (key.toLowerCase() === 'capslock' ? 'CapsLock' : key === 'Enter' ? key : key.toUpperCase())
  return workspaceShortcuts.has(binding) || binding === 'Ctrl+A' ||
    (/^Ctrl\+[1-9]$/.test(binding) ||
      (!!input.control && !input.meta && !input.alt && !input.shift && /^Digit[1-9]$/.test(input.code || '')))
}

function setBrowserMode(contents, mode) {
  webviewBrowserMode.set(contents.id, mode)
  if (mainWindow && !mainWindow.isDestroyed()) {
    mainWindow.webContents.executeJavaScript(`
      if (window.__libroSetBrowserModeByWcId) window.__libroSetBrowserModeByWcId(${contents.id}, ${JSON.stringify(mode)});
    `).catch(() => {})
  }
}

// Explicit modes come from the I key, Shift+Escape or the toolbar button.
function setExplicitBrowserMode(contents, mode) {
  if (mode === 'insert') {
    webviewExplicitInsert.set(contents.id, true)
  } else {
    // Leave the text field too, so view mode keys run shortcuts again.
    webviewExplicitInsert.delete(contents.id)
    webviewInputFocused.set(contents.id, false)
    contents.executeJavaScript('document.activeElement?.blur?.()').catch(() => {})
  }
  setBrowserMode(contents, mode)
}

// Find the Go binary — look next to the electron dir, or in PATH
function findGoBinary() {
  const fs = require('fs')
  // Next to electron/ directory (project root)
  const candidates = [
    path.join(__dirname, '..', 'libro'),
    path.join(__dirname, '..', 'libro.exe'),
  ]
  for (const p of candidates) {
    if (fs.existsSync(p)) return p
  }
  return 'libro' // fall back to PATH
}

function startGoServer() {
  const bin = findGoBinary()
  goProcess = spawn(bin, ['--no-desktop'], {
    env: { ...process.env, LIBRO_AUTH: authSecret },
    stdio: 'inherit',
  })
  goProcess.on('error', (err) => {
    console.error('Failed to start Go server:', err.message)
  })
  goProcess.on('exit', (code) => {
    console.log('Go server exited with code', code)
    if (goProcessForceKillTimer) {
      clearTimeout(goProcessForceKillTimer)
      goProcessForceKillTimer = null
    }
    goProcess = null
  })
}

async function stopGoServer() {
  if (!goProcess) return
  const child = goProcess
  await new Promise((resolve) => {
    child.once('exit', resolve)
    goProcessForceKillTimer = setTimeout(() => {
      try { child.kill('SIGKILL') } catch (err) {}
    }, 2500)
    try { child.kill('SIGTERM') } catch (err) {
      console.error('Failed to stop Go server:', err.message)
      clearTimeout(goProcessForceKillTimer)
      resolve()
    }
  })
}

function refreshTerminalFramesAfterResume() {
  if (!mainWindow || mainWindow.isDestroyed()) return
  const now = Date.now()
  if (now - lastResumeTerminalRefreshAt < 3000) return
  lastResumeTerminalRefreshAt = now
  setTimeout(() => {
    if (!mainWindow || mainWindow.isDestroyed()) return
    mainWindow.webContents.executeJavaScript(`
      (function(){
        var frames = document.querySelectorAll('iframe[data-terminal-iframe]');
        for (var i = 0; i < frames.length; i++) {
          var frame = frames[i];
          var src = frame.getAttribute('src') || '';
          if (!src || src.indexOf('/ttyd/') === -1) continue;
          var base = src.split('#')[0].split('?')[0];
          frame.setAttribute('src', base + '?resume=' + Date.now());
        }
      })();
    `).catch((err) => {
      console.error('Failed to refresh terminal frames after resume:', err.message)
    })
  }, 1000)
}

// Check if the Go server is already running (launched by the Go binary in desktop mode)
function isServerRunning() {
  return new Promise((resolve) => {
    http.get(serverURL, (res) => {
      res.resume()
      resolve(true)
    }).on('error', () => {
      resolve(false)
    })
  })
}

function controlConfigDir() {
  if (process.platform === 'darwin') return path.join(os.homedir(), 'Library', 'Application Support')
  if (process.platform === 'win32') return process.env.AppData || app.getPath('appData')
  return process.env.XDG_CONFIG_HOME || path.join(os.homedir(), '.config')
}

// When Electron connects to an already-running holder (e.g. `npm start`), ask
// the authenticated local control endpoint for the holder's front-auth secret.
function fetchRunningAuthSecret() {
  return new Promise((resolve) => {
    const base = path.join(controlConfigDir(), 'libro')
    const dir = instance ? path.join(base, 'instances', instance) : base
    let conn
    try {
      conn = JSON.parse(fs.readFileSync(path.join(dir, `backend-control-${port}.json`), 'utf8'))
    } catch (err) {
      resolve('')
      return
    }
    if (!conn || !Number.isInteger(conn.port) || conn.port < 1 || conn.port > 65535 || typeof conn.token !== 'string' || conn.token.length !== 64) {
      resolve('')
      return
    }
    const body = JSON.stringify({ action: 'auth-secret' })
    const req = http.request({
      hostname: '127.0.0.1', port: conn.port, path: '/', method: 'POST', timeout: 3000,
      headers: { 'Authorization': `Bearer ${conn.token}`, 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(body) },
    }, (res) => {
      let data = ''
      res.setEncoding('utf8')
      res.on('data', chunk => { if (data.length < 65536) data += chunk })
      res.on('end', () => {
        try {
          const parsed = JSON.parse(data)
          const secret = parsed?.result?.secret || ''
          resolve(/^[0-9a-f]{64}$/.test(secret) ? secret : '')
        } catch (err) { resolve('') }
      })
    })
    req.on('error', () => resolve(''))
    req.on('timeout', () => { req.destroy(); resolve('') })
    req.end(body)
  })
}

function waitForServer(retries = 50) {
  return new Promise((resolve, reject) => {
    let attempt = 0
    const check = () => {
      http.get(serverURL, (res) => {
        res.resume()
        resolve()
      }).on('error', () => {
        attempt++
        if (attempt >= retries) {
          reject(new Error('Server did not start in time'))
        } else {
          setTimeout(check, 100)
        }
      })
    }
    check()
  })
}

function registerLibroWebviewPreload(libroSession) {
  if (webviewPreloadRegistered.has(libroSession)) return

  const id = 'libro-webview-quirks'
  try {
    if (typeof libroSession.getPreloadScripts === 'function') {
      const existing = libroSession.getPreloadScripts().some((script) => script.id === id)
      if (existing) {
        webviewPreloadRegistered.add(libroSession)
        return
      }
    }
    libroSession.registerPreloadScript({
      id,
      type: 'frame',
      filePath: webviewPreloadPath,
    })
    webviewPreloadRegistered.add(libroSession)
  } catch (err) {
    console.error('Failed to register webview preload:', err.message)
  }
}

async function flushLibroSessionData() {
  for (const libroSession of libroSessions) {
    try {
      await libroSession.cookies.flushStore()
    } catch (err) {
      console.error('Failed to flush cookie store:', err.message)
    }
    try {
      await libroSession.flushStorageData()
    } catch (err) {
      console.error('Failed to flush session storage:', err.message)
    }
  }
}

ipcMain.handle('libro-focus-workspace', (event) => {
  if (!isMainFrameSender(event)) return
  mainWindow.webContents.focus()
})

async function quitApp() {
  if (isQuitting) return
  isQuitting = true
  await stopGoServer()
  await flushLibroSessionData()
  quitReady = true
  if (mainWindow && !mainWindow.isDestroyed()) {
    mainWindow.destroy()
    return
  }
  app.quit()
}

const libroSessions = new Set()
// Local files shown in a panel may load their own scripts, styles, and images,
// but their scripts must not read other local files.
function blocksLocalFileRead(details) {
  return ['xhr', 'subFrame', 'object'].includes(details.resourceType)
}

function configureLibroSession(libroSession) {
  if (libroSessions.has(libroSession)) return
  libroSessions.add(libroSession)
  registerLibroWebviewPreload(libroSession)
  libroSession.webRequest.onBeforeRequest({ urls: ['file:///*'] }, (details, callback) => {
    callback({ cancel: blocksLocalFileRead(details) })
  })

  // Embedded apps such as Teams need the camera, microphone and screen
  // sharing; the user allows them per site.
  libroSession.setPermissionRequestHandler((webContents, permission, callback, details) => {
    requestPermission(webContents, permission, details).then(callback, () => callback(false))
  })

  libroSession.setPermissionCheckHandler((webContents, permission, requestingOrigin) => {
    return permissionAllowed(webContents, permission, originOf(requestingOrigin))
  })

  // USB, serial and HID devices stay closed to pages.
  libroSession.setDevicePermissionHandler(() => false)

  libroSession.setDisplayMediaRequestHandler((request, callback) => {
    // Chromium uses the system picker when there is one. Otherwise the
    // requesting page may share its own frame once the user allows it.
    askPermission(originOf(request.securityOrigin || request.frame?.url), 'display-capture').then((allowed) => {
      callback(allowed && request.frame ? { video: request.frame } : {})
    }, () => callback({}))
  }, { useSystemPicker: true })
}

function createWindow() {
  mainWindow = new BrowserWindow({
    width: instance ? 1200 : 1920,
    height: instance ? 800 : 1080,
    show: false,
    frame: false,
    autoHideMenuBar: true,
    ...(appIconPath ? { icon: appIconPath } : {}),
    webPreferences: {
      webviewTag: true,
      nodeIntegration: false,
      contextIsolation: true,
      backgroundThrottling: false,
      preload: path.join(__dirname, 'preload.js'),
    },
  })

  mainWindow.webContents.on('will-attach-webview', (event, preferences, params) => {
    // Webview pages get only Libro's own preload and safe settings.
    for (const name of ['preload', 'preloadURL']) {
      if (!preferences[name]) continue
      let file = ''
      try { file = String(preferences[name]).startsWith('file:') ? url.fileURLToPath(preferences[name]) : String(preferences[name]) } catch (err) {}
      if (!file || path.resolve(file) !== webviewPreloadPath) delete preferences[name]
    }
    preferences.nodeIntegration = false
    preferences.nodeIntegrationInSubFrames = false
    preferences.contextIsolation = true
    preferences.webSecurity = true
    if (!webviewSourceAllowed(params.src)) {
      event.preventDefault()
      return
    }
    configureLibroSession(session.fromPartition(params.partition || preferences.partition))
  })

  // The window shows only Libro; links to other sites open in the default browser.
  mainWindow.webContents.on('will-navigate', (event, target) => {
    if (originOf(target) === serverOrigin) return
    event.preventDefault()
    if (isWebURL(target)) shell.openExternal(target).catch(() => {})
  })
  mainWindow.webContents.setWindowOpenHandler(({ url: target }) => {
    if (isWebURL(target)) shell.openExternal(target).catch(() => {})
    return { action: 'deny' }
  })

  // Dictation records in the trusted workspace, not in an embedded web page.
  configureLibroSession(mainWindow.webContents.session)

  if (!instance) mainWindow.maximize()
  mainWindow.show()

  // Attach the auth secret only on requests to Libro's exact host and port,
  // never as a host-wide cookie that other localhost ports could read.
  mainWindow.webContents.session.webRequest.onBeforeSendHeaders(
    { urls: [`http://localhost:${port}/*`, `ws://localhost:${port}/*`] },
    (details, callback) => {
      const requestHeaders = { ...details.requestHeaders, 'X-Libro-Auth': authSecret }
      callback({ requestHeaders })
    },
  )

  mainWindow.loadURL(serverURL).catch((err) => {
    if (err && err.code === 'ERR_ABORTED') return
    console.error(`Failed to load Libro UI at ${serverURL}:`, err && err.message ? err.message : err)
  })

  mainWindow.on('close', requestQuit)

  ipcMain.on('libro-browser-mode', (event, targetId, mode) => {
    if (!isMainFrameSender(event) || (mode !== 'insert' && mode !== 'normal')) return
    const target = webContents.fromId(Number(targetId))
    if (!target || target.isDestroyed() || target.getType() !== 'webview') return
    setExplicitBrowserMode(target, mode)
  })

  ipcMain.on('libro-workspace-shortcuts', (event, bindings) => {
    if (!isMainFrameSender(event)) return
    if (!Array.isArray(bindings) || !bindings.every(binding => typeof binding === 'string')) return
    workspaceShortcuts = new Set(bindings.filter(Boolean))
  })

  // Runs Libro's guest script in an isolated V8 world so page scripts cannot
  // inspect or monkey-patch nonces, message keys, console.log or tool handlers.
  ipcMain.handle('libro-webview-exec', async (event, targetId, code, options) => {
    if (!isMainFrameSender(event) || typeof code !== 'string') throw new Error('Invalid sender')
    const target = withWebContents(targetId)
    if (!target || target.getType() !== 'webview' || target.hostWebContents !== event.sender) throw new Error('Invalid browser')
    const key = options && typeof options.messageKey === 'string' ? options.messageKey : ''
    if (/^[0-9a-f]{32}$/.test(key) && !webviewMessageKeys.has(target.id)) {
      webviewMessageKeys.set(target.id, key)
    }
    return target.executeJavaScriptInIsolatedWorld(webviewIsolatedWorldId, [{ code }], !!(options && options.userGesture))
  })

  ipcMain.on('libro-force-close', (event) => {
    if (!isMainFrameSender(event)) return
    quitApp().catch((err) => {
      console.error('Failed to quit cleanly:', err.message)
      if (mainWindow && !mainWindow.isDestroyed()) mainWindow.destroy()
    })
  })

  // An agent asked to restart Libro, for example after installing a new build.
  ipcMain.on('libro-restart', (event) => {
    if (!isMainFrameSender(event)) return
    app.relaunch()
    quitApp().catch((err) => {
      console.error('Failed to restart cleanly:', err.message)
      app.exit()
    })
  })

  ipcMain.on('libro-toggle-devtools', (event) => {
    if (!isMainFrameSender(event)) return
    const contents = mainWindow.webContents
    if (contents.isDevToolsOpened()) {
      contents.closeDevTools()
      return
    }
    // Docked DevTools do not lay out reliably after renderer zoom changes.
    // Opening them detached keeps the inspected window zoomed while DevTools
    // stays at its own native scale.
    contents.openDevTools({ mode: 'detach', activate: false })
  })

  ipcMain.on('libro-toggle-maximize', (event) => {
    if (!isMainFrameSender(event)) return
    if (mainWindow.isMaximized()) {
      mainWindow.unmaximize()
      return
    }
    mainWindow.maximize()
  })

  ipcMain.on('libro-open-webview-devtools', (event, targetId, bounds, panel) => {
    if (!isMainFrameSender(event)) return
    const pair = ensureDevtoolsOverlay(targetId, bounds)
    if (!pair) return
    try {
      if (!pair.target.isDevToolsOpened()) {
        pair.target.openDevTools({ mode: 'detach', activate: false })
        pair.entry.opened = true
      }
      resetDevtoolsZoom(pair.devtools)
      selectDevToolsPanel(pair.devtools, panel)
      refocusDevtoolsTarget(pair.target)
    } catch (err) {
      console.error('Failed to open webview DevTools:', err.message)
    }
  })

  ipcMain.on('libro-close-webview-devtools', (event, targetId) => {
    if (!isMainFrameSender(event)) return
    const target = withWebContents(targetId)
    if (!target) return
    try {
      closeDevtoolsOverlay(target)
    } catch (err) {
      console.error('Failed to close webview DevTools:', err.message)
    }
  })

  ipcMain.on('libro-inspect-webview-element', (event, targetId, bounds, x, y) => {
    if (!isMainFrameSender(event)) return
    const pair = ensureDevtoolsOverlay(targetId, bounds)
    if (!pair) return
    try {
      if (!pair.target.isDevToolsOpened()) {
        pair.target.openDevTools({ mode: 'detach', activate: false })
        pair.entry.opened = true
      }
      resetDevtoolsZoom(pair.devtools)
      pair.target.inspectElement(Number(x) || 0, Number(y) || 0)
      selectDevToolsPanel(pair.devtools, 'elements')
      activateDevToolsPicker(pair.devtools)
      refocusDevtoolsTarget(pair.target)
    } catch (err) {
      console.error('Failed to inspect webview element:', err.message)
    }
  })

  ipcMain.on('libro-update-webview-devtools-bounds', (event, targetId, bounds) => {
    if (!isMainFrameSender(event)) return
    const target = withWebContents(targetId)
    const entry = target ? devtoolsOverlays.get(target.id) : null
    if (!entry || !entry.opened || !target.isDevToolsOpened()) return
    ensureDevtoolsOverlay(targetId, bounds)
  })

  ipcMain.handle('libro-capture-page-area', async (event, targetId, area) => {
    if (!isMainFrameSender(event)) throw new Error('Invalid sender')
    const target = withWebContents(targetId)
    if (!target || target.hostWebContents !== event.sender) throw new Error('Invalid browser')
    return require('./page-area').capturePageArea(target, area)
  })

  ipcMain.handle('libro-save-page-tool-images', async (event, targetId, images) => {
    if (!isMainFrameSender(event)) throw new Error('Invalid sender')
    const target = withWebContents(targetId)
    if (!target || target.hostWebContents !== event.sender) throw new Error('Invalid browser')
    return require('./page-area').pageToolImages(images)
  })

  ipcMain.handle('libro-open-link', (event, target) => {
    if (!isMainFrameSender(event)) return 'Invalid sender'
    return openLink(target)
  })

  ipcMain.on('libro-copy-clipboard', (event, text) => {
    if (isMainFrameSender(event) && typeof text === 'string' && text) {
      clipboard.writeText(text)
    }
  })

  ipcMain.on('libro-zoom-in', (event) => {
    if (isMainFrameSender(event)) adjustMainWindowZoom('in')
  })

  ipcMain.on('libro-zoom-out', (event) => {
    if (isMainFrameSender(event)) adjustMainWindowZoom('out')
  })

  ipcMain.on('libro-zoom-reset', (event) => {
    if (isMainFrameSender(event)) adjustMainWindowZoom('reset')
  })

  mainWindow.on('closed', () => {
    mainWindow = null
    if (isQuitting) {
      app.quit()
    }
  })
}

// Intercept keyboard shortcuts from webview guest pages in the main process.
// The renderer-side <webview> before-input-event is unreliable — this catches
// input at the webContents level before the guest page can consume it.
app.on('web-contents-created', (event, contents) => {
  // Intercept new window requests from webviews — open as a new browser app
  if (contents.getType() === 'webview') {
    const supportedUA = getSupportedBrowserUserAgent()
    if (supportedUA) {
      contents.setUserAgent(supportedUA)
    }

    // Track input focus state via console messages from the injected browser shortcuts script.
    // This lets the main process know whether to intercept plain keys (j/k/h/l etc.)
    // or let them through to text input fields.
    contents.on('console-message', (details, level, legacyMessage) => {
      // Electron 44 passes the message details as the first argument. Keep
      // the legacy argument fallback for older Electron runtimes.
      const text = typeof details?.message === 'string'
        ? details.message
        : typeof legacyMessage === 'string' ? legacyMessage : ''
      const key = webviewMessageKeys.get(contents.id)
      if (!key || !text.endsWith(':' + key)) return
      const message = text.slice(0, -key.length - 1)
      if (message === '__libro:passthrough') {
        webviewKeyboardPassthrough.set(contents.id, true)
        webviewInputFocused.set(contents.id, true)
        setWebviewBrowserMode('insert')
      } else if (message === '__libro:inputfocus') {
        webviewInputFocused.set(contents.id, true)
        setWebviewBrowserMode('insert')
      } else if (message === '__libro:inputblur') {
        if (webviewKeyboardPassthrough.get(contents.id)) {
          webviewInputFocused.set(contents.id, true)
          setWebviewBrowserMode('insert')
        } else {
          webviewInputFocused.set(contents.id, false)
          setWebviewBrowserMode(webviewExplicitInsert.get(contents.id) ? 'insert' : 'normal')
        }
      }
    })
    // Reset focus tracking only for real document navigations.
    // In-page navigations such as history.pushState should preserve passthrough
    // mode so apps like mail do not fall back to normal mode on j/k movement.
    contents.on('did-start-navigation', (_event, _url, isInPlace, isMainFrame) => {
      if (!isMainFrame || isInPlace) return
      webviewInputFocused.set(contents.id, false)
      webviewKeyboardPassthrough.delete(contents.id)
      webviewExplicitInsert.delete(contents.id)
      webviewMessageKeys.delete(contents.id)
      setWebviewBrowserMode('normal')
    })
    contents.on('destroyed', () => {
      webviewInputFocused.delete(contents.id)
      webviewBrowserMode.delete(contents.id)
      webviewKeyboardPassthrough.delete(contents.id)
      webviewExplicitInsert.delete(contents.id)
      webviewMessageKeys.delete(contents.id)
      destroyDevtoolsOverlay(contents.id)
    })

    contents.setWindowOpenHandler(({ url, disposition }) => {
      // Allow script-driven about:blank popups to open as native windows.
      // Some sites render generated content into the new window after calling
      // window.open(), so converting these to Libro tabs loses the content.
      if (url === 'about:blank') {
        return {
          action: 'allow',
          overrideBrowserWindowOptions: {
            autoHideMenuBar: true,
            parent: mainWindow || undefined,
            width: 960,
            height: 720
          }
        }
      }
      if (mainWindow && isWebURL(url)) {
        mainWindow.webContents.executeJavaScript(`
          if (window.__libroOpenNewTab) window.__libroOpenNewTab(${JSON.stringify(url)});
        `).catch(() => {})
      }
      return { action: 'deny' }
    })
  }

  const setWebviewBrowserMode = (mode) => setBrowserMode(contents, mode)

  contents.on('before-input-event', (e, input) => {
    if (input.type !== 'keyDown' && input.type !== 'rawKeyDown') return

    const key = (input.key || '').toLowerCase()
    const code = (input.code || '').toLowerCase()
    const isWebview = contents.getType() === 'webview'
    const isMainWindowContents = !!(mainWindow && !mainWindow.isDestroyed() && contents.id === mainWindow.webContents.id)

    // A browser tool can keep focus while dictation runs in the workspace.
    if (!isMainWindowContents && key === 'escape') {
      mainWindow?.webContents.executeJavaScript('window.libroVoice?.cancel()').catch(() => {})
    }

    // Native terminals live in the host BrowserWindow. Non-Super input should
    // go straight to the renderer/xterm instead of synchronously traversing the
    // main-process shortcut path on every typed character or control sequence.
    if (isMainWindowContents && !input.meta) return

    const shortcutSig = [
      code,
      key,
      input.meta ? 'meta' : '',
      input.control ? 'ctrl' : '',
      input.alt ? 'alt' : '',
      input.shift ? 'shift' : '',
    ].join('|')

    const shouldSkipDuplicateShortcut = () => {
      const now = Date.now()
      const last = shortcutEventDedup.get(contents.id)
      if (last && last.sig === shortcutSig && now-last.at < 80) {
        e.preventDefault()
        return true
      }
      shortcutEventDedup.set(contents.id, { sig: shortcutSig, at: now })
      return false
    }

    // Keep workspace navigation available while a browser tool has focus.
    if (!isMainWindowContents && isWorkspaceShortcut(input)) {
      if (shouldSkipDuplicateShortcut()) return
      e.preventDefault()
      mainWindow?.webContents.executeJavaScript(`
        window.dispatchEvent(new KeyboardEvent('keydown', {
          key: ${JSON.stringify(input.key)}, code: ${JSON.stringify(input.code || '')},
          ctrlKey: ${!!input.control}, altKey: ${!!input.alt}, metaKey: ${!!input.meta},
          shiftKey: ${!!input.shift}, repeat: ${!!input.isAutoRepeat}, bubbles: true, cancelable: true
        }));
      `).catch(() => {})
      return
    }

    const isZoomInKey = key === '+' || key === '=' || code === 'equal' || code === 'numpadadd'
    const isZoomOutKey = key === '-' || code === 'minus' || code === 'numpadsubtract'
    const isZoomResetKey = key === '0' || code === 'digit0' || code === 'numpad0'

    // Cmd/Super + Plus/Minus/0: zoom whole application
    if (input.meta && !input.control && !input.alt && (isZoomInKey || isZoomOutKey || isZoomResetKey)) {
      if (shouldSkipDuplicateShortcut()) return
      e.preventDefault()
      adjustMainWindowZoom(isZoomResetKey ? 'reset' : (isZoomOutKey ? 'out' : 'in'))
      return
    }

    // For the main window host page: directly invoke JS for a few Super shortcuts
    // that desktop environments or Chromium can intercept before the page sees them.
    if (isMainWindowContents) {
      // Super+Ctrl+U/I: move app left/right — must preventDefault to avoid
      // Chromium accelerators consuming the event before page JS sees it
      if (input.meta && input.control && (code === 'keyu' || code === 'keyi')) {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        if (mainWindow) {
          const direction = code === 'keyu' ? 'left' : 'right'
          mainWindow.webContents.executeJavaScript(`
            if (window.__libroMoveSelectedApp) {
              window.__libroMoveSelectedApp('${direction}');
            } else {
              document.dispatchEvent(new KeyboardEvent('keydown', {
                code: '${input.code || ''}',
                metaKey: true,
                ctrlKey: true,
                bubbles: true,
                cancelable: true
              }));
            }
          `)
        }
        return
      }
      if (input.meta && !input.control && code === 'keyn') {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        triggerProjectDialogShortcut()
        return
      }
      if (input.meta && !input.control && (code === 'enter' || key === 'enter')) {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        triggerTerminalAppShortcut()
        return
      }
      if (input.meta && !input.control && code === 'keyo') {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        if (mainWindow) {
          mainWindow.webContents.executeJavaScript(`
            if (window.libroWorkspace) window.libroWorkspace.launcher();
          `)
        }
        return
      }
      // Super+Ctrl+Y: move selected app to project popup
      if (input.meta && input.control && code === 'keyy') {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        if (mainWindow) {
          mainWindow.webContents.executeJavaScript(`
            if (window.__libroOpenMoveProject) window.__libroOpenMoveProject();
          `)
        }
        return
      }
      // Super+B: new browser with URL popup
      if (input.meta && !input.control && code === 'keyb') {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        if (mainWindow) {
          mainWindow.webContents.executeJavaScript(`
            if (window.__libroOpenBrowserApp) window.__libroOpenBrowserApp();
          `)
        }
        return
      }
      // Super+E: open nvim terminal app
      if (input.meta && !input.control && code === 'keye') {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        if (mainWindow) {
          mainWindow.webContents.executeJavaScript(`
            if (window.__libroOpenNvimApp) window.__libroOpenNvimApp();
          `)
        }
        return
      }
      // Super+Y: open Pi agent if available
      if (input.meta && !input.control && code === 'keyy') {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        if (mainWindow) {
          mainWindow.webContents.executeJavaScript(`
            if (window.__libroOpenPiAgentApp) window.__libroOpenPiAgentApp();
          `)
        }
        return
      }
      if (input.meta && !input.control && (code === 'comma' || code === 'period')) {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        if (mainWindow) {
          const safeKey = input.key.replace(/'/g, "\\'")
          const safeCode = (input.code || '').replace(/'/g, "\\'")
          mainWindow.webContents.executeJavaScript(`
            document.dispatchEvent(new KeyboardEvent('keydown', {
              key: '${safeKey}',
              code: '${safeCode}',
              metaKey: true,
              bubbles: true,
              cancelable: true
            }));
          `)
        }
        return
      }
      // Super+F: toggle maximize width on selected app
      if (input.meta && !input.control && code === 'keyf') {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        if (mainWindow) {
          mainWindow.webContents.executeJavaScript(`
            document.dispatchEvent(new KeyboardEvent('keydown', {
              key: 'f', code: 'KeyF', metaKey: true, bubbles: true, cancelable: true
            }));
          `)
        }
        return
      }
      return
    }

    // Guest contents (regular webviews and Chromium-managed child contents such as
    // PDF/document viewers opened from a webview) should forward app shortcuts to
    // the main host page. These child contents are not always reported as "webview",
    // so do not special-case them as host content.

    // Meta+Ctrl shortcuts: u, i, y (move app / open move-project popup)
    if (input.meta && input.control && ['keyu', 'keyi', 'keyy'].includes(code)) {
      if (shouldSkipDuplicateShortcut()) return
      e.preventDefault()
      if (mainWindow) {
        if (code === 'keyy') {
          mainWindow.webContents.executeJavaScript(`
            if (window.__libroOpenMoveProject) window.__libroOpenMoveProject();
          `)
        } else {
          const direction = code === 'keyu' ? 'left' : 'right'
          mainWindow.webContents.executeJavaScript(`
            if (window.__libroMoveSelectedApp) {
              window.__libroMoveSelectedApp('${direction}');
            } else {
              document.dispatchEvent(new KeyboardEvent('keydown', {
                code: '${input.code || ''}',
                metaKey: true,
                ctrlKey: true,
                bubbles: true,
                cancelable: true
              }));
            }
          `)
        }
      }
      return
    }

    // Meta (Super/Win) shortcuts: h, l, q, n, enter, o, f, g, r, y, ;, ,, .
    if (input.meta && !input.control && code === 'keyn') {
      if (shouldSkipDuplicateShortcut()) return
      e.preventDefault()
      triggerProjectDialogShortcut()
      return
    }
    if (input.meta && !input.control && (code === 'enter' || key === 'enter')) {
      if (shouldSkipDuplicateShortcut()) return
      e.preventDefault()
      triggerTerminalAppShortcut()
      return
    }
    if (input.meta && !input.control && (['h', 'l', 'q', 'b', 'e', 'o', 'f', 'g', 'r', 'y', ',', '.'].includes(key) || ['keyo', 'keyb', 'keye', 'keyy', 'comma', 'period'].includes(code))) {
      if (shouldSkipDuplicateShortcut()) return
      e.preventDefault()
      if (mainWindow) {
        const safeKey = input.key.replace(/'/g, "\\'")
        const safeCode = (input.code || '').replace(/'/g, "\\'")
        mainWindow.webContents.executeJavaScript(`
          document.dispatchEvent(new KeyboardEvent('keydown', {
            key: '${safeKey}',
            code: '${safeCode}',
            metaKey: true,
            bubbles: true,
            cancelable: true
          }));
        `)
      }
      return
    }

    if (input.meta && input.control && code === 'keyy') {
      if (shouldSkipDuplicateShortcut()) return
      e.preventDefault()
      if (mainWindow) {
        mainWindow.webContents.executeJavaScript(`
          if (window.__libroOpenMoveProject) window.__libroOpenMoveProject();
        `)
      }
      return
    }

    // Vim-style mode toggle: 'i' enters insert mode until the user leaves it.
    // Escape leaves insert mode that a text field started. Insert mode the user
    // chose sends Escape to the page, so it ends with Shift+Escape instead.
    // Shift+Escape always returns to view mode.
    // Source of truth lives here in the main process so the swap happens
    // before any other intercept can fire on the same event loop tick.
    if (isWebview && !input.meta && !input.control && !input.alt) {
      const currentMode = webviewBrowserMode.get(contents.id) || 'normal'
      if (!input.shift && currentMode !== 'insert' && key === 'i' && !webviewInputFocused.get(contents.id)) {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        setExplicitBrowserMode(contents, 'insert')
        return
      }
      if (currentMode === 'insert' && key === 'escape' && (input.shift || !webviewExplicitInsert.get(contents.id))) {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        contents.executeJavaScript('window.__libroPageToolPromptClose?.()').catch(() => {})
        setExplicitBrowserMode(contents, 'normal')
        return
      }
    }

    // Browser vim-style keys (j/k/h/l/g/G) for webview scrolling.
    // Handled here in the main process so they work even while the page is loading,
    // before the guest-injected browser shortcuts script is active.
    if (isWebview && !input.meta && !input.control && !input.alt && !webviewInputFocused.get(contents.id) && webviewBrowserMode.get(contents.id) !== 'insert') {
      // Shift+G = scroll to bottom
      if (input.shift && key === 'g') {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        contents.executeJavaScript("window.scrollTo({top:document.documentElement.scrollHeight,behavior:'smooth'})").catch(() => {})
        return
      }
      const browserKeyActions = {
        'j': "window.scrollBy({top:800,behavior:'smooth'})",
        'k': "window.scrollBy({top:-800,behavior:'smooth'})",
        'h': "window.scrollBy({left:-480,behavior:'smooth'})",
        'l': "window.scrollBy({left:480,behavior:'smooth'})",
        'g': "window.scrollTo({top:0,behavior:'smooth'})",
      }
      if (!input.shift && browserKeyActions[key]) {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        contents.executeJavaScript(browserKeyActions[key]).catch(() => {})
        return
      }
      // Bare 'a' annotates an element, 'd' draws a page area, 'p' opens the whole page for drawing and sending, 'o' opens URL popup,
      // 'r' reloads, 'm' cycles viewport size, and -/= /0 control page zoom.
      // Shift+M rotates the viewport.
      if ((!input.shift && (key === 'a' || key === 'd' || key === 'p' || key === 'o' || key === 'r' || key === 'm' || key === '-' || key === '=' || key === '0')) || (input.shift && key === 'm')) {
        if (shouldSkipDuplicateShortcut()) return
        e.preventDefault()
        if (mainWindow) {
          let js = ''
          if (!input.shift && key === 'a') js = `(function(){var a=window.__libroSelectedApp||'';if(a && window.__libroTogglePageTool) window.__libroTogglePageTool(a,'annotate');})();`
          else if (!input.shift && key === 'd') js = `(function(){var a=window.__libroSelectedApp||'';if(a && window.__libroTogglePageTool) window.__libroTogglePageTool(a,'area');})();`
          else if (!input.shift && key === 'p') js = `(function(){var a=window.__libroSelectedApp||'';if(a && window.__libroTogglePageTool) window.__libroTogglePageTool(a,'page');})();`
          else if (!input.shift && key === 'o') js = `if (window.__libroOpenURLPopup) window.__libroOpenURLPopup();`
          else if (!input.shift && key === 'r') js = `(function(){var a=window.__libroSelectedApp||'';if(a && window.__libroWvReload) window.__libroWvReload(a);})();`
          else if (key === '-' || key === '=' || key === '0') js = `(function(){var a=window.__libroSelectedApp||'';if(a && window.__libroWvZoom) window.__libroWvZoom(a,${key === '0' ? 0 : key === '-' ? -1 : 1});})();`
          else if (input.shift && key === 'm') js = `(function(){var a=window.__libroSelectedApp||'';if(a && window.__libroRotateSelectedBrowserViewport) window.__libroRotateSelectedBrowserViewport(a);})();`
          else js = `(function(){var a=window.__libroSelectedApp||'';if(a && window.__libroToggleSelectedBrowserMobile) window.__libroToggleSelectedBrowserMobile(a);})();`
          mainWindow.webContents.executeJavaScript(js).catch(() => {})
        }
        return
      }
    }
  })
})

app.on('ready', async () => {
  Menu.setApplicationMenu(null)
  await followLinuxTheme(app, nativeTheme)
  const alreadyRunning = await isServerRunning()
  if (!alreadyRunning) {
    startGoServer()
    try {
      await waitForServer()
    } catch (e) {
      console.error(`${e.message}; ${serverURL} is not accepting connections`)
      app.quit()
      return
    }
  } else if (!envAuthSecret) {
    const runningSecret = await fetchRunningAuthSecret()
    if (runningSecret) authSecret = runningSecret
  }
  createWindow()
  powerMonitor.on('resume', refreshTerminalFramesAfterResume)
})

app.on('before-quit', requestQuit)

app.on('window-all-closed', () => {
  if (isQuitting) {
    app.quit()
  }
})

app.on('will-quit', () => {
  stopGoServer()
})
