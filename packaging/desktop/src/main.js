'use strict'

const { app, BrowserWindow, session, protocol, powerMonitor, ipcMain, shell, dialog } = require('electron')
const { spawn } = require('child_process')
const path = require('path')
const { sanitizeEnv } = require('./env_sanitize')
const { createLifecycle, superviseCore, killProcessTree } = require('./lifecycle')
const { cspHeader, allowNavigation, allowRequest } = require('./bridge_policy')
const { startPinnedCore } = require('./core_launch')
const { forwardAppRequest } = require('./app_forward')
const { dispatchBridge, createGestureBroker, bindGestureInputs, bindSessionEnd } = require('./bridge_host')

protocol.registerSchemesAsPrivileged([
  { scheme: 'app', privileges: { standard: true, secure: true, supportFetchAPI: true } },
])

function resolveTongtouBin() {
  if (process.env.TONGTOU_BIN && process.env.TONGTOU_BIN.trim()) return process.env.TONGTOU_BIN.trim()
  return path.join(process.resourcesPath, 'tongtou')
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

function wireDesktop(life, launchControl) {
  let currentChild = null
  let win = null
  const slot = { agent: null }
  let wired = false
  const gesture = createGestureBroker()
  app.on('before-quit', (event) => life.interceptQuit(event))
  app.on('second-instance', (_event, argv) => life.secondInstance(argv))
  app.whenReady().then(async () => {
    await session.defaultSession.setProxy({ mode: 'direct' })
    powerMonitor.on('shutdown', () => life.onPower('shutdown'))
    powerMonitor.on('suspend', () => life.onPower('suspend'))
    const childEnv = sanitizeEnv(process.env)
    const launch = () => {
      const controller = new AbortController()
      launchControl.cancel = () => controller.abort()
      launchControl.inFlight = true
      return startPinnedCore({
        bin: resolveTongtouBin(),
        args: ['desktop-core'],
        spawn,
        env: childEnv,
        signal: controller.signal,
        shutdownBudget: () => life.shutdownBudget(),
        onSpawn(child) { currentChild = child },
      }).finally(() => { launchControl.inFlight = false })
    }
    try {
      await superviseCore(life, launch, async (core) => {
        currentChild = core.child
        slot.agent = core.agent
        if (!wired) {
          protocol.handle('app', (request) => forwardAppRequest(request, slot.agent))
          wired = true
          const auditFile = path.join(app.getPath('userData'), 'bridge-audit.log')
          ipcMain.handle('tongtou:bridge', (event, command, payload) => dispatchBridge(event, command, payload, {
            auditFile,
            consumeGesture: (token, spec) => gesture.consume(token, spec),
            openExternal: (url) => shell.openExternal(url),
            getVersion: () => app.getVersion(),
            coreStatus: () => life.state(),
            windowAction: (name) => {
              const focused = BrowserWindow.getFocusedWindow()
              if (!focused || !name) return false
              if (name === 'minimize') focused.minimize()
              else if (name === 'maximize') {
                if (focused.isMaximized()) focused.unmaximize()
                else focused.maximize()
              } else if (name === 'close') focused.close()
              else return false
              return true
            },
            pickDirectory: async () => {
              const picked = await dialog.showOpenDialog({ properties: ['openDirectory', 'createDirectory'] })
              if (picked.canceled || !picked.filePaths[0]) return ''
              return picked.filePaths[0]
            },
          }))
          win = new BrowserWindow({
            webPreferences: {
              preload: path.join(__dirname, 'preload.js'),
              sandbox: true,
              contextIsolation: true,
              nodeIntegration: false,
            },
          })
          attachGuards(win)
          bindSessionEnd(win, life)
          bindGestureInputs(win, gesture)
        }
        if (!win) throw new Error('window missing')
        await win.loadURL('app://tongtou/')
      })
    } catch (err) {
      process.stderr.write(String(err && err.message ? err.message : err) + '\n')
      if (life.state() === 'Running') app.exit(1)
    }
  })
  return { getChild: () => currentChild }
}

let wiredChild = () => null
const launchControl = { cancel() {}, inFlight: false }
const life = createLifecycle({
  app,
  getChild: () => wiredChild(),
  killTree: (child, deps) => killProcessTree(child, deps || {}),
  relaunch: (argv) => app.relaunch({ args: argv }),
  cancelLaunch: () => launchControl.cancel(),
  launchInFlight: () => launchControl.inFlight === true,
})
if (!life.acquireSingleInstanceLock()) {
  app.exit(0)
} else {
  const wired = wireDesktop(life, launchControl)
  wiredChild = wired.getChild
}
