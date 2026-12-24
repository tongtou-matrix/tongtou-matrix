'use strict'

const { spawn, spawnSync } = require('child_process')
const fs = require('fs')
const os = require('os')
const path = require('path')

const desk = path.join(__dirname, '..')

function delay(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms))
}

function stopPid(pid) {
  if (!pid) return
  try { process.kill(Number(pid), 'SIGKILL') } catch { /* already gone */ }
}

function confirmAck(sse, ack) {
  const body = typeof ack.body === 'string' ? JSON.parse(ack.body) : ack.body
  const request = typeof ack.requestBody === 'string' ? JSON.parse(ack.requestBody) : (ack.requestBody || {})
  if (sse.status !== 200) throw new Error('sse status ' + sse.status)
  if (!(Number(sse.bytes) > 0)) throw new Error('zero frame')
  if (ack.status !== 200 || !body || body.ok !== true) throw new Error('business failure')
  if (body.stream_id !== 'e2e') throw new Error('wrong stream')
  const counted = Object.prototype.hasOwnProperty.call(body, 'acked_bytes') ? body.acked_bytes : request.acked_bytes
  if (Number(counted) !== Number(sse.bytes)) throw new Error('acked bytes')
}

function inspectOwned(tracked, query) {
  const record = { leftovers: [], gone: [], reused: [], queryError: '' }
  for (const item of tracked) {
    let row
    try {
      row = query(item.pid)
    } catch (err) {
      record.queryError = String(err && err.message ? err.message : err)
      return { ok: false, record }
    }
    if (!row) {
      record.gone.push(item.pid)
      continue
    }
    if (row.identity !== item.identity) {
      record.reused.push(item.pid)
      continue
    }
    record.leftovers.push({ pid: item.pid, identity: item.identity })
  }
  return { ok: record.leftovers.length === 0, record }
}

function forceClearOwned(tracked, query, kill) {
  const killed = []
  const spared = []
  for (const item of tracked) {
    let row
    try {
      row = query(item.pid)
    } catch (err) {
      return { ok: false, error: String(err && err.message ? err.message : err), killed, spared }
    }
    if (!row || row.identity !== item.identity) {
      spared.push(item.pid)
      continue
    }
    kill(item.pid)
    killed.push(item.pid)
  }
  return { ok: true, killed, spared }
}

function settleOwned(tracked, query, kill) {
  const natural = inspectOwned(tracked, query)
  if (natural.ok) return { ok: true, natural, cleared: null }
  const cleared = forceClearOwned(natural.record.leftovers, query, kill)
  return { ok: false, natural, cleared }
}

function queryOwned(pid, identity) {
  const result = spawnSync('ps', ['-p', String(pid), '-o', 'pid=', '-o', 'command='], { encoding: 'utf8' })
  if (result.error) throw result.error
  const text = String(result.stdout || '').trim()
  if (result.status !== 0) {
    if (!text) return null
    throw new Error('ps status ' + result.status)
  }
  if (!text) return null
  const command = text.replace(/^\d+\s+/, '')
  if (!identity || !command.includes(identity)) return { identity: '', command }
  return { identity, command }
}

function loadProductionMain(env) {
  const Module = require('module')
  const indexPath = path.join(desk, 'dist', 'main', 'index.js')
  const fromIndex = Module.createRequire(indexPath)
  const exits = []
  const relaunches = []
  const electron = {
    app: {
      requestSingleInstanceLock() { return true },
      releaseSingleInstanceLock() {},
      exit(code) { exits.push(code === undefined ? null : code) },
      relaunch(opts) { relaunches.push(opts) },
      whenReady() { return new Promise(() => {}) },
      on() {},
      once() {},
      getPath() { return os.tmpdir() },
      getVersion() { return '1.1.0' },
    },
    BrowserWindow: function BrowserWindow() {},
    dialog: {},
    ipcMain: { handle() {} },
    powerMonitor: { on() {} },
    protocol: { registerSchemesAsPrivileged() {}, handle() {} },
    session: { defaultSession: { webRequest: { onBeforeRequest() {}, onHeadersReceived() {} }, setProxy() { return Promise.resolve() } } },
    shell: {},
  }
  const saved = {}
  for (const key of ['TONGTOU_E2E_REPORT', 'TONGTOU_E2E_MODE', 'TONGTOU_BIN']) {
    saved[key] = process.env[key]
    if (!env || env[key] === undefined) delete process.env[key]
    else process.env[key] = env[key]
  }
  const orig = Module.prototype.require
  const life = fromIndex('./lifecycle.js')
  const origCreate = life.createLifecycle
  let captured = null
  life.createLifecycle = function (options) {
    captured = options
    return origCreate.call(this, options)
  }
  Module.prototype.require = function (request) {
    if (request === 'electron') return electron
    return orig.apply(this, arguments)
  }
  try {
    delete require.cache[indexPath]
    fromIndex('./index.js')
    if (captured && typeof captured.relaunch === 'function') captured.relaunch(['--restored'])
    const report = env && env.TONGTOU_E2E_REPORT
    return {
      exits: exits.slice(),
      relaunches: relaunches.slice(),
      reportExists: !!(report && fs.existsSync(report)),
    }
  } finally {
    life.createLifecycle = origCreate
    Module.prototype.require = orig
    delete require.cache[indexPath]
    for (const key of Object.keys(saved)) {
      if (saved[key] === undefined) delete process.env[key]
      else process.env[key] = saved[key]
    }
  }
}

if (require.main === module) {
  if (process.versions && process.versions.electron) runInsideElectron()
  else {
    runOutside().catch((err) => {
      process.stderr.write(String(err && err.stack ? err.stack : err) + '\n')
      process.exit(1)
    })
  }
}

function runInsideElectron() {
  const { app, BrowserWindow, protocol, session } = require('electron')
  const http = require('http')
  const { spawn: spawnChild } = require('child_process')
  const { startPinnedCore } = require(path.join(desk, 'dist', 'main', 'core_launch.js'))
  const { createLifecycle, killProcessTree, superviseCore } = require(path.join(desk, 'dist', 'main', 'lifecycle.js'))
  const { sanitizeEnv } = require(path.join(desk, 'dist', 'main', 'env_sanitize.js'))
  const { forwardAppRequest } = require(path.join(desk, 'dist', 'main', 'app_forward.js'))
  const report = process.env.TONGTOU_SMOKE_REPORT || ''
  const readyPath = process.env.TONGTOU_SMOKE_READY || ''
  const facts = {}

  if (process.env.TONGTOU_SMOKE_SECOND === '1') {
    const held = app.requestSingleInstanceLock() === true
    if (held) app.releaseSingleInstanceLock()
    app.exit(held ? 3 : 0)
    return
  }

  protocol.registerSchemesAsPrivileged([
    { scheme: 'app', privileges: { standard: true, secure: true, supportFetchAPI: true } },
  ])

  function writeReport(code) {
    if (!report) return
    const body = {
      ok: code === 0 && facts.second_instance === true && Number(facts.sse_bytes) > 0,
      code: code || 0,
      state: life.state(),
      events: life.events(),
      lock_held: life.lockHeld(),
      facts,
    }
    fs.writeFileSync(report, JSON.stringify(body))
  }

  const life = createLifecycle({
    app: {
      requestSingleInstanceLock: () => app.requestSingleInstanceLock(),
      releaseSingleInstanceLock: () => app.releaseSingleInstanceLock(),
      exit(code) {
        try { writeReport(code || 0) } catch (err) { process.stderr.write(String(err) + '\n') }
        app.exit(code)
      },
    },
    getChild: () => currentChild,
    killTree: (child, deps) => killProcessTree(child, deps || {}),
    relaunch() {},
    cancelLaunch: () => { if (launchControl.cancel) launchControl.cancel() },
    launchInFlight: () => launchControl.inFlight === true,
  })
  let currentChild = null
  const launchControl = { cancel() {}, inFlight: false }
  const slot = { agent: null }
  app.on('second-instance', (_event, argv) => life.secondInstance(argv))
  app.on('before-quit', (event) => life.interceptQuit(event))
  const second = new Promise((resolve) => {
    const timer = setTimeout(() => resolve(false), 20000)
    app.once('second-instance', () => {
      clearTimeout(timer)
      resolve(true)
    })
  })
  const deadline = setTimeout(() => {
    facts.reason = 'deadline'
    app.quit()
  }, 30000)
  process.on('uncaughtException', (err) => {
    facts.crash = String(err && err.stack ? err.stack : err)
    try { writeReport(1) } catch { /* report path */ }
    app.exit(1)
  })

  function coreRequest(agent, method, requestPath, body) {
    return new Promise((resolve, reject) => {
      const headers = {}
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
        const chunks = []
        res.on('data', (chunk) => chunks.push(chunk))
        res.on('end', () => resolve({ status: res.statusCode || 0, body: Buffer.concat(chunks).toString('utf8') }))
      })
      req.on('error', reject)
      req.setTimeout(8000, () => req.destroy(new Error('probe timeout')))
      if (body) req.end(body)
      else req.end()
    })
  }

  function openSSE(agent) {
    return new Promise((resolve, reject) => {
      let settled = false
      const req = http.request({
        agent,
        protocol: 'http:',
        hostname: 'tongtou-core.internal',
        method: 'GET',
        path: '/events/stream?stream_id=e2e',
      }, (res) => {
        const chunks = []
        res.on('data', (chunk) => {
          if (settled) return
          chunks.push(chunk)
          const text = Buffer.concat(chunks).toString('utf8')
          const at = text.indexOf('\n\n')
          if (at < 0) return
          settled = true
          const frame = text.slice(0, at + 2)
          resolve({
            status: res.statusCode || 0,
            frame,
            bytes: Buffer.byteLength(frame),
            close() { req.destroy() },
          })
        })
      })
      req.on('error', (err) => { if (!settled) reject(err) })
      req.setTimeout(8000, () => req.destroy(new Error('sse timeout')))
      req.end()
    })
  }

  if (!life.acquireSingleInstanceLock()) {
    app.exit(0)
    return
  }
  app.whenReady().then(async () => {
    await session.defaultSession.setProxy({ mode: 'direct' })
    const childEnv = sanitizeEnv(process.env)
    let wired = false
    let win = null
    const launch = () => {
      const controller = new AbortController()
      launchControl.cancel = () => controller.abort()
      launchControl.inFlight = true
      return startPinnedCore({
        bin: process.env.TONGTOU_BIN,
        args: ['desktop-core'],
        spawn: (bin, args, spawnOptions) => spawnChild(bin, args, spawnOptions),
        env: childEnv,
        signal: controller.signal,
      }).finally(() => { launchControl.inFlight = false })
    }
    await superviseCore(life, launch, async (core) => {
      currentChild = core.child || null
      slot.agent = core.agent
      facts.child_pid = currentChild && currentChild.pid ? currentChild.pid : 0
      facts.endpoint = core.ready && core.ready.endpoint ? core.ready.endpoint : ''
      facts.endpoint_bytes = Buffer.byteLength(String(facts.endpoint))
      facts.transport = core.ready && core.ready.transport ? core.ready.transport : ''
      if (!wired) {
        protocol.handle('app', (request) => forwardAppRequest(request, slot.agent))
        wired = true
        win = new BrowserWindow({
          show: false,
          webPreferences: {
            preload: path.join(desk, 'dist', 'preload', 'index.js'),
            sandbox: true,
            contextIsolation: true,
            nodeIntegration: false,
          },
        })
        win.webContents.setWindowOpenHandler(() => ({ action: 'deny' }))
      }
      await win.loadURL('app://tongtou/')
      facts.page = String(await win.webContents.executeJavaScript('fetch("app://tongtou/").then((res) => String(res.status)).catch(() => "0")'))
      facts.sandbox = String(await win.webContents.executeJavaScript('JSON.stringify({ buffer: typeof Buffer, invoke: typeof (window.tongtou && window.tongtou.invoke) })'))
      if (readyPath) fs.writeFileSync(readyPath, JSON.stringify({ pid: process.pid, child: facts.child_pid, endpoint: facts.endpoint }))
      const agent = core.agent
      if (!agent || typeof agent.addRequest !== 'function') throw new Error('desktop agent missing')
      const health = await coreRequest(agent, 'GET', '/api/v1/health')
      const sse = await openSSE(agent)
      const requestBody = JSON.stringify({ stream_id: 'e2e', acked_bytes: sse.bytes })
      const ack = await coreRequest(agent, 'POST', '/api/v1/flow/ack', requestBody)
      confirmAck({ status: sse.status, bytes: sse.bytes }, { status: ack.status, body: ack.body, requestBody })
      sse.close()
      const probe = await coreRequest(agent, 'POST', '/api/v1/subprocess/probe', JSON.stringify({ action: 'git_version' }))
      facts.health = health.status
      facts.health_body = health.body
      facts.sse = sse.status
      facts.sse_frame = sse.frame
      facts.sse_bytes = sse.bytes
      facts.ack = ack.status
      facts.ack_body = ack.body
      facts.ack_request = requestBody
      facts.probe = probe.status
      facts.probe_body = probe.body
      facts.second_instance = await second
      clearTimeout(deadline)
      setImmediate(() => app.quit())
    })
  }).catch((err) => {
    facts.crash = String(err && err.stack ? err.stack : err)
    process.stderr.write(facts.crash + '\n')
    try { writeReport(1) } catch { /* report path */ }
    app.exit(1)
  })
}

async function runOutside() {
  const bin = process.env.TONGTOU_BIN
  if (!bin || !fs.existsSync(bin)) throw new Error('TONGTOU_BIN missing')
  const electronPkg = JSON.parse(fs.readFileSync(path.join(desk, 'node_modules', 'electron', 'package.json'), 'utf8'))
  if (electronPkg.version !== '45.8.2') throw new Error('electron version ' + electronPkg.version)
  const srcApp = path.join(desk, 'node_modules', 'electron', 'dist', 'Electron.app')
  if (!fs.existsSync(srcApp)) throw new Error('Electron.app missing; run node node_modules/electron/install.js')
  const started = Date.now()
  const destRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'tt-slice2-r2-electron-'))
  const userData = path.join(destRoot, 'user-data')
  const report = path.join(destRoot, 'report.json')
  const readyPath = path.join(destRoot, 'ready.json')
  fs.mkdirSync(userData)
  const smokeId = 'tt-smoke-' + process.pid + '-' + Date.now()
  const tracked = []
  let electronPid = 0
  let childPid = 0
  try {
    const destApp = path.join(destRoot, 'Electron.app')
    const copied = spawnSync('ditto', [srcApp, destApp], { encoding: 'utf8' })
    if (copied.status !== 0) throw new Error(copied.stderr || 'ditto failed')
    const binary = path.join(destApp, 'Contents', 'MacOS', 'Electron')
    const fuseNote = await loosenBootFuses(binary)
    const appDir = path.join(destRoot, 'app')
    fs.mkdirSync(appDir)
    fs.writeFileSync(path.join(appDir, 'package.json'), JSON.stringify({
      name: 'tongtou-matrix-desktop-smoke',
      private: true,
      main: path.join(desk, 'scripts', 'e2e-macos-smoke.js'),
    }))
    const env = Object.assign({}, process.env, {
      TONGTOU_BIN: bin,
      TONGTOU_SMOKE_REPORT: report,
      TONGTOU_SMOKE_READY: readyPath,
    })
    delete env.ELECTRON_RUN_AS_NODE
    delete env.NODE_OPTIONS
    const stderr = []
    const child = spawn(binary, [appDir, '--user-data-dir=' + userData, '--tongtou-smoke-id=' + smokeId], {
      cwd: appDir,
      env,
      detached: true,
      stdio: ['ignore', 'pipe', 'pipe'],
    })
    electronPid = child.pid
    if (electronPid) tracked.push({ pid: electronPid, identity: smokeId })
    child.stderr.on('data', (chunk) => {
      if (stderr.join('').length < 8000) stderr.push(String(chunk))
    })
    const exitPromise = waitForExit(child, 45000)
    const ready = await waitForFile(readyPath, 25000)
    childPid = ready && ready.child ? ready.child : 0
    if (childPid) tracked.push({ pid: childPid, identity: bin })
    const twinEnv = Object.assign({}, env, { TONGTOU_SMOKE_SECOND: '1' })
    const twin = spawnSync(binary, [appDir, '--user-data-dir=' + userData, '--tongtou-smoke-id=' + smokeId + '-twin'], {
      cwd: appDir,
      env: twinEnv,
      encoding: 'utf8',
      timeout: 10000,
    })
    const exitCode = await exitPromise
    if (!fs.existsSync(report)) throw new Error('smoke report missing stderr=' + stderr.join(''))
    const body = JSON.parse(fs.readFileSync(report, 'utf8'))
    assertSmoke(body, twin.status, exitCode)
    await delay(400)
    const query = (pid) => {
      const item = tracked.find((row) => row.pid === pid)
      return queryOwned(pid, item ? item.identity : '')
    }
    const settled = settleOwned(tracked, query, stopPid)
    if (!settled.ok) throw new Error('natural exit failed ' + JSON.stringify(settled))
    const summary = {
      electron: electronPkg.version,
      frozen_config: false,
      fuses_off: fuseNote,
      ready_ms: ready.at - started,
      exit: exitCode,
      twin_exit: twin.status,
      second_instance: body.facts.second_instance,
      page: body.facts.page,
      sandbox: body.facts.sandbox,
      endpoint_bytes: body.facts.endpoint_bytes,
      health: body.facts.health,
      health_body: body.facts.health_body,
      sse: body.facts.sse,
      sse_bytes: body.facts.sse_bytes,
      sse_frame: body.facts.sse_frame,
      ack: body.facts.ack,
      ack_body: body.facts.ack_body,
      probe: body.facts.probe,
      probe_body: body.facts.probe_body,
      events: body.events,
      natural: 'clear',
    }
    process.stdout.write('smoke ' + JSON.stringify(summary) + '\n')
  } finally {
    const query = (pid) => {
      const item = tracked.find((row) => row.pid === pid)
      return queryOwned(pid, item ? item.identity : '')
    }
    forceClearOwned(tracked, query, stopPid)
    fs.rmSync(destRoot, { recursive: true, force: true })
  }
}

function assertSmoke(body, twinStatus, exitCode) {
  const facts = body.facts || {}
  const problems = []
  if (exitCode !== 0) problems.push('exit ' + exitCode)
  if (twinStatus !== 0) problems.push('twin ' + twinStatus)
  if (body.ok !== true) problems.push('report not ok')
  if (facts.second_instance !== true) problems.push('second instance')
  if (String(facts.page) !== '200') problems.push('page ' + facts.page)
  const sandbox = JSON.parse(facts.sandbox || '{}')
  if (sandbox.buffer !== 'undefined' || sandbox.invoke !== 'function') problems.push('sandbox ' + facts.sandbox)
  if (!String(facts.sse_frame || '').includes('event: status') || !String(facts.sse_frame).includes('Running')) {
    problems.push('sse frame ' + facts.sse_frame)
  }
  try {
    confirmAck(
      { status: facts.sse, bytes: facts.sse_bytes },
      { status: facts.ack, body: facts.ack_body, requestBody: facts.ack_request },
    )
  } catch (err) {
    problems.push(String(err && err.message ? err.message : err))
  }
  if (facts.health !== 200) problems.push('health ' + facts.health_body)
  const health = JSON.parse(facts.health_body || '{}')
  if (health.tls_version !== 772 || health.peer_cn !== 'tongtou-electron-main' || health.proto_ver !== 'desktop-core.v1') {
    problems.push('health fields ' + facts.health_body)
  }
  if (facts.probe !== 200 || !String(facts.probe_body || '').includes('git version')) problems.push('probe ' + facts.probe_body)
  for (const name of ['lock-acquired', 'cache-argv', 'stdin-close', 'CoreStopped', 'release-lock', 'Exit']) {
    if (!body.events || !body.events.includes(name)) problems.push('event ' + name)
  }
  if (problems.length) throw new Error(problems.join('; ') + ' report=' + JSON.stringify(body))
}

async function waitForFile(file, timeoutMs) {
  const start = Date.now()
  while (Date.now() - start < timeoutMs) {
    if (fs.existsSync(file)) {
      const body = JSON.parse(fs.readFileSync(file, 'utf8'))
      body.at = Date.now()
      return body
    }
    await delay(50)
  }
  throw new Error('ready file timeout')
}

function waitForExit(child, timeoutMs) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      stopPid(child.pid)
      reject(new Error('electron timeout'))
    }, timeoutMs)
    child.on('exit', (code) => {
      clearTimeout(timer)
      resolve(code)
    })
  })
}

async function loosenBootFuses(binary) {
  const { flipFuses, getCurrentFuseWire, FuseVersion, FuseV1Options } = require('@electron/fuses')
  const frozen = JSON.parse(fs.readFileSync(path.join(desk, 'fuses.json'), 'utf8'))
  const off = ['OnlyLoadAppFromAsar', 'EnableEmbeddedAsarIntegrityValidation', 'LoadBrowserProcessSpecificV8Snapshot']
  const cfg = { version: FuseVersion.V1, resetAdHocDarwinSignature: true }
  for (const [name, want] of Object.entries(frozen)) {
    const index = FuseV1Options[name]
    if (typeof index !== 'number') throw new Error('fuse api missing ' + name)
    cfg[index] = off.includes(name) ? false : want === 'on'
  }
  await flipFuses(binary, cfg)
  const wire = await getCurrentFuseWire(binary)
  for (const name of off) {
    if (wire[FuseV1Options[name]] !== 0x30) throw new Error('smoke fuse stayed on: ' + name)
  }
  return off
}

module.exports = {
  confirmAck,
  inspectOwned,
  forceClearOwned,
  settleOwned,
  loadProductionMain,
}
