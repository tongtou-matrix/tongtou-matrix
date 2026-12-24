import { app, BrowserWindow, dialog, ipcMain, powerMonitor, protocol, session, shell } from 'electron'
import { spawn } from 'child_process'
import * as fs from 'fs'
import * as http from 'http'
import * as path from 'path'
import { sanitizeEnv } from './env_sanitize.js'
import { createLifecycle, killProcessTree, superviseCore } from './lifecycle.js'
import type { CoreChild } from './lifecycle.js'
import { allowNavigation, allowRequest, cspHeader } from './bridge_policy.js'
import { resolveTongtouBin, startPinnedCore } from './core_launch.js'
import { forwardAppRequest } from './app_forward.js'
import { bindGestureInputs, bindSessionEnd, createGestureBroker, dispatchBridge } from './bridge_host.js'

protocol.registerSchemesAsPrivileged([
  { scheme: 'app', privileges: { standard: true, secure: true, supportFetchAPI: true } },
])

const e2eReport = process.env.TONGTOU_E2E_REPORT || ''
const e2eMode = process.env.TONGTOU_E2E_MODE || ''
const e2eFacts: Record<string, unknown> = {}
let e2eTimer: ReturnType<typeof setTimeout> | undefined
if (e2eReport) {
  e2eTimer = setTimeout(() => {
    try { fs.writeFileSync(e2eReport, JSON.stringify({ ok: false, reason: 'deadline', facts: e2eFacts })) } catch { /* report path */ }
    app.exit(2)
  }, 20000)
}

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

function isAgent(value: unknown): value is http.Agent {
  return typeof value === 'object' && value !== null && 'addRequest' in value
}

function coreRequest(agent: http.Agent, method: string, requestPath: string, body?: string): Promise<{ status: number; body: string }> {
  return new Promise((resolve, reject) => {
    const headers: http.OutgoingHttpHeaders = {}
    if (body) {
      headers['content-type'] = 'application/json'
      headers['content-length'] = Buffer.byteLength(body)
    }
    const req = http.request({
      agent,
      protocol: 'http:',
      hostname: 'tongtou-core.internal',
      method,
      path: requestPath,
      headers,
    }, (res) => {
      const chunks: Buffer[] = []
      res.on('data', (chunk: Buffer) => chunks.push(chunk))
      res.on('end', () => resolve({ status: res.statusCode || 0, body: Buffer.concat(chunks).toString('utf8') }))
    })
    req.on('error', reject)
    req.setTimeout(4000, () => req.destroy(new Error('probe timeout')))
    if (body) req.end(body)
    else req.end()
  })
}

function openSSE(agent: http.Agent): Promise<{ status: number; close: () => void }> {
  return new Promise((resolve, reject) => {
    const req = http.request({
      agent,
      protocol: 'http:',
      hostname: 'tongtou-core.internal',
      method: 'GET',
      path: '/events/stream?stream_id=e2e',
    }, (res) => {
      resolve({ status: res.statusCode || 0, close: () => req.destroy() })
    })
    req.on('error', reject)
    req.setTimeout(4000, () => req.destroy(new Error('sse timeout')))
    req.end()
  })
}

async function runE2EProbe(win: BrowserWindow, core: { agent?: unknown; child?: { pid?: number } | null; ready?: { endpoint?: string; transport?: string } }, life: ReturnType<typeof createLifecycle>): Promise<void> {
  const pageRaw: unknown = await win.webContents.executeJavaScript('fetch("app://tongtou/").then((res) => String(res.status)).catch(() => "0")')
  const sandboxRaw: unknown = await win.webContents.executeJavaScript('JSON.stringify({ buffer: typeof Buffer, invoke: typeof (window.tongtou && window.tongtou.invoke) })')
  const ready = core.ready
  const endpoint = ready && typeof ready.endpoint === 'string' ? ready.endpoint : ''
  e2eFacts['page'] = String(pageRaw)
  e2eFacts['sandbox'] = typeof sandboxRaw === 'string' ? sandboxRaw : ''
  e2eFacts['endpoint'] = endpoint
  e2eFacts['endpoint_bytes'] = Buffer.byteLength(endpoint)
  e2eFacts['transport'] = ready && typeof ready.transport === 'string' ? ready.transport : ''
  e2eFacts['child_pid'] = core.child && typeof core.child.pid === 'number' ? core.child.pid : 0
  fs.writeFileSync(e2eReport + '.ready', JSON.stringify({ pid: process.pid, child: e2eFacts['child_pid'], endpoint }))
  if (e2eMode === 'full') {
    const sawSecond = await new Promise<boolean>((resolve) => {
      const timer = setTimeout(() => resolve(false), 7000)
      app.once('second-instance', () => {
        clearTimeout(timer)
        resolve(true)
      })
    })
    e2eFacts['second_instance'] = sawSecond
    e2eFacts['cached_argv'] = life.events().includes('cache-argv')
    const agent = core.agent
    if (!isAgent(agent)) throw new Error('desktop agent missing')
    const health = await coreRequest(agent, 'GET', '/api/v1/health')
    const sse = await openSSE(agent)
    const ack = await coreRequest(agent, 'POST', '/api/v1/flow/ack', JSON.stringify({ stream_id: 'e2e', acked_bytes: 0 }))
    sse.close()
    const probe = await coreRequest(agent, 'POST', '/api/v1/subprocess/probe', JSON.stringify({ action: 'git_version' }))
    e2eFacts['health'] = health.status
    e2eFacts['health_body'] = health.body
    e2eFacts['sse'] = sse.status
    e2eFacts['ack'] = ack.status
    e2eFacts['ack_body'] = ack.body
    e2eFacts['probe'] = probe.status
    e2eFacts['probe_body'] = probe.body
  }
  setImmediate(() => app.quit())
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
    const childEnv = sanitizeEnv(process.env)
    const launch = () => {
      const controller = new AbortController()
      launchControl.cancel = () => controller.abort()
      launchControl.inFlight = true
      return startPinnedCore({
        bin: desktopBin(),
        args: ['desktop-core'],
        spawn: (bin, args, spawnOptions) => spawn(bin, args, spawnOptions as Parameters<typeof spawn>[2]) as CoreChild,
        env: childEnv,
        signal: controller.signal,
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
        if (e2eReport) await runE2EProbe(win, core, life)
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
const lifeSlot: { current?: ReturnType<typeof createLifecycle> } = {}
const life = createLifecycle({
  app: {
    requestSingleInstanceLock: () => app.requestSingleInstanceLock(),
    releaseSingleInstanceLock: () => app.releaseSingleInstanceLock(),
    exit(code?: number) {
      if (e2eTimer) clearTimeout(e2eTimer)
      const current = lifeSlot.current
      if (e2eReport && current) {
        try {
          fs.writeFileSync(e2eReport, JSON.stringify({
            ok: code === 0,
            code: code ?? 0,
            state: current.state(),
            events: current.events(),
            lock_held: current.lockHeld(),
            facts: e2eFacts,
          }))
        } catch { /* report path */ }
      }
      app.exit(code)
    },
  },
  getChild: () => wiredChild(),
  killTree: (child, deps) => killProcessTree(child, deps || {}),
  relaunch: (argv) => {
    if (e2eReport) return
    app.relaunch({ args: argv })
  },
  cancelLaunch: () => launchControl.cancel(),
  launchInFlight: () => launchControl.inFlight === true,
})
lifeSlot.current = life
if (!life.acquireSingleInstanceLock()) {
  app.exit(0)
} else {
  const wired = wireDesktop(life, launchControl)
  wiredChild = wired.getChild
}
