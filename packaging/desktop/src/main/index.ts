import { app, BrowserWindow, dialog, ipcMain, powerMonitor, protocol, session, shell } from 'electron'
import { spawn } from 'child_process'
import * as path from 'path'
import { configureWaylandIME, sanitizeEnv } from './env_sanitize.js'
import { createLifecycle, killProcessTree, superviseCore } from './lifecycle.js'
import type { CoreChild } from './lifecycle.js'
import { allowNavigation, allowRequest, cspHeader } from './bridge_policy.js'
import { resolveTongtouBin, startPinnedCore } from './core_launch.js'
import { forwardAppRequest } from './app_forward.js'
import { bindGestureInputs, bindSessionEnd, closeBridgeIntake, closeOwnedWindow, createGestureBroker, dispatchBridge, drainAudit, pinShutdownAuditAnchor } from './bridge_host.js'

configureWaylandIME(process.platform, process.env, process.versions.electron, app.commandLine)
protocol.registerSchemesAsPrivileged([
  { scheme: 'app', privileges: { standard: true, secure: true, supportFetchAPI: true } },
])

function desktopBin(): string {
  return resolveTongtouBin({
    packaged: app.isPackaged === true,
    platform: process.platform,
    resourcesPath: process.resourcesPath,
    envBin: process.env.TONGTOU_BIN,
  })
}

function attachGuards(win: BrowserWindow): void {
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

function errorText(err: unknown): string {
  if (typeof err === 'object' && err !== null && 'message' in err && err.message) return String(err.message)
  return String(err)
}

function wireDesktop(life: ReturnType<typeof createLifecycle>, launchControl: { cancel: () => void; inFlight: boolean }) {
  let currentChild: CoreChild | null = null
  let win: BrowserWindow | null = null
  const slot: { agent: unknown } = { agent: null }
  let wired = false
  const gesture = createGestureBroker()
  app.on('before-quit', (event) => life.interceptQuit(event))
  app.on('second-instance', (_event, argv) => life.secondInstance(argv))
  app.whenReady().then(async () => {
    await session.defaultSession.setProxy({ mode: 'direct' })
    powerMonitor.on('shutdown', () => life.onPower('shutdown'))
    powerMonitor.on('suspend', () => life.onPower('suspend'))
    const childEnv = await sanitizeEnv(process.env)
    const launchEpoch = { current: 0 }
    const launch = () => {
      launchEpoch.current += 1
      const controller = new AbortController()
      launchControl.cancel = () => {
        launchEpoch.current += 1
        controller.abort()
      }
      launchControl.inFlight = true
      return startPinnedCore({
        bin: desktopBin(),
        args: ['desktop-core'],
        spawn: (bin, args, spawnOptions) => spawn(bin, args, spawnOptions as Parameters<typeof spawn>[2]) as CoreChild,
        env: childEnv,
        signal: controller.signal,
        launchEpoch,
        shutdownBudget: () => life.shutdownBudget(),
        onSpawn(child) { currentChild = child },
      }).finally(() => { launchControl.inFlight = false })
    }
    try {
      await superviseCore(life, launch, async (core) => {
        currentChild = core.child || null
        slot.agent = core.agent
        if (!wired) {
          protocol.handle('app', (request) => forwardAppRequest(request, slot.agent))
          wired = true
          const auditFile = path.join(app.getPath('userData'), 'bridge-audit.log')
          ipcMain.handle('tongtou:bridge', (event, command, payload) => dispatchBridge(event, command, payload, {
            auditFile,
            peekGesture: (token, spec) => gesture.peek(token, spec),
            consumeGesture: (token, spec) => gesture.consume(token, spec),
            openExternal: (url) => shell.openExternal(url),
            getVersion: () => app.getVersion(),
            coreStatus: () => life.state(),
            windowAction: async (name, context) => {
              const focused = BrowserWindow.getFocusedWindow()
              if (!focused || !name) return false
              if (name === 'minimize') focused.minimize()
              else if (name === 'maximize') {
                if (focused.isMaximized()) focused.unmaximize()
                else focused.maximize()
              } else if (name === 'close') {
                return closeOwnedWindow({
                  state: () => life.state(),
                  beginShutdown: (reason) => life.beginShutdown(reason),
                  shutdownBudget: () => life.shutdownBudget(),
                  failShutdown: (err) => life.failShutdown(err),
                  excludeEntry: context && context.excludeEntry,
                  closeWindow: () => focused.close(),
                })
              } else return false
              return true
            },
            pickDirectory: async () => {
              const picked = await dialog.showOpenDialog({ properties: ['openDirectory', 'createDirectory'] })
              const pickedDir = picked.filePaths[0]
              if (picked.canceled || !pickedDir) return ''
              return pickedDir
            },
          }))
          win = new BrowserWindow({
            webPreferences: {
              preload: path.join(__dirname, '..', 'preload', 'index.js'),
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
      process.stderr.write(errorText(err) + '\n')
      if (life.state() === 'Running') app.exit(1)
    }
  })
  return { getChild: () => currentChild }
}

let wiredChild: () => CoreChild | null = () => null
const launchControl = { cancel() {}, inFlight: false }
const life = createLifecycle({
  app: {
    requestSingleInstanceLock: () => app.requestSingleInstanceLock(),
    releaseSingleInstanceLock: () => app.releaseSingleInstanceLock(),
    exit(code?: number) {
      app.exit(code)
    },
  },
  getChild: () => wiredChild(),
  killTree: (child, deps) => killProcessTree(child, deps || {}),
  relaunch: (argv) => {
    app.relaunch({ args: argv })
  },
  cancelLaunch: () => launchControl.cancel(),
  launchInFlight: () => launchControl.inFlight === true,
  closeIntake: closeBridgeIntake,
  drainAudit: async (timeoutMs: number) => {
    pinShutdownAuditAnchor()
    closeBridgeIntake()
    await drainAudit(timeoutMs)
  },
})
if (!life.acquireSingleInstanceLock()) {
  app.exit(0)
} else {
  const wired = wireDesktop(life, launchControl)
  wiredChild = wired.getChild
}
