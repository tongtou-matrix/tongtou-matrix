'use strict'

const { app, BrowserWindow, session, protocol, powerMonitor } = require('electron')
const { spawn } = require('child_process')
const path = require('path')
const { sanitizeEnv } = require('./env_sanitize')
const { createLifecycle } = require('./lifecycle')
const { checkOpenExternal } = require('./allowlist')
const {
  cspHeader,
  classifyAppPath,
  allowNavigation,
  allowRequest,
} = require('./bridge_policy')
const { bootstrapLine, parseReadyFrame, createPinnedAgent } = require('./mtls_client')

protocol.registerSchemesAsPrivileged([
  { scheme: 'app', privileges: { standard: true, secure: true, supportFetchAPI: true } },
])

function launchCore(bin) {
  const child = spawn(bin, ['desktop-core'], {
    env: sanitizeEnv(process.env),
    stdio: ['pipe', 'pipe', 'pipe'],
  })
  child.stdin.write(bootstrapLine())
  return child
}

function attachGuards(win) {
  win.webContents.on('will-navigate', (event, url) => {
    if (!allowNavigation(url)) event.preventDefault()
  })
  win.webContents.setWindowOpenHandler(() => ({ action: 'deny' }))
  session.defaultSession.webRequest.onBeforeRequest((details, callback) => {
    if (allowRequest(details.url)) callback({})
    else callback({ cancel: true })
  })
  session.defaultSession.webRequest.onHeadersReceived((details, callback) => {
    const headers = Object.assign({}, details.responseHeaders)
    headers['Content-Security-Policy'] = [cspHeader()]
    callback({ responseHeaders: headers })
  })
}

app.whenReady().then(() => {
  session.defaultSession.setProxy({ mode: 'direct' })
  protocol.handle('app', (request) => {
    const url = new URL(request.url)
    const decision = classifyAppPath(url.pathname)
    if (!decision.ok) {
      return new Response('forbidden', { status: 403 })
    }
    return new Response('', { status: 204, headers: { 'Content-Security-Policy': cspHeader() } })
  })
  const win = new BrowserWindow({
    webPreferences: {
      preload: path.join(__dirname, 'preload.js'),
      sandbox: true,
      contextIsolation: true,
      nodeIntegration: false,
    },
  })
  attachGuards(win)
  const life = createLifecycle()
  app.on('before-quit', () => life.beginShutdown('quit'))
  app.on('session-end', () => life.onSessionEnd())
  app.on('second-instance', (_event, argv) => life.secondInstance(argv))
  powerMonitor.on('shutdown', () => life.onPower('shutdown'))
  powerMonitor.on('suspend', () => life.onPower('suspend'))
  win.loadURL('app://tongtou/')
  return { win, life, launchCore, parseReadyFrame, createPinnedAgent, checkOpenExternal }
})
