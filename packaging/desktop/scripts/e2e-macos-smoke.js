'use strict'

const { spawn, spawnSync } = require('child_process')
const fs = require('fs')
const os = require('os')
const path = require('path')

const desk = path.join(__dirname, '..')

function delay(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms))
}

function messageOf(err) {
  return String(err && err.message ? err.message : err)
}

function stopPid(pid) {
  if (!pid) throw new Error('stopPid missing pid')
  process.kill(Number(pid), 'SIGKILL')
}

function ackBody(ack) {
  return typeof ack.body === 'string' ? JSON.parse(ack.body) : ack.body
}

function safePositiveInteger(v) {
  return Number.isSafeInteger(v) && v > 0
}

function confirmAck(sse, ack) {
  const body = ackBody(ack)
  if (sse.status !== 200) throw new Error('sse status ' + sse.status)
  if (!safePositiveInteger(sse.bytes)) throw new Error('zero frame')
  if (ack.status !== 200 || !body || body.ok !== true) throw new Error('business failure')
  if (body.stream_id !== 'e2e') throw new Error('wrong stream')
  if (!Object.prototype.hasOwnProperty.call(body, 'acked_bytes')) throw new Error('acked bytes missing')
  if (!safePositiveInteger(body.acked_bytes) || body.acked_bytes !== sse.bytes) throw new Error('acked bytes')
}

function noteAck(sse, ack) {
  const body = ackBody(ack)
  if (sse.status !== 200) throw new Error('sse status ' + sse.status)
  if (!safePositiveInteger(sse.bytes)) throw new Error('zero frame')
  if (ack.status !== 200 || !body || body.ok !== true) throw new Error('business failure')
  if (body.stream_id !== 'e2e') throw new Error('wrong stream')
  if (!Object.prototype.hasOwnProperty.call(body, 'acked_bytes')) throw new Error('ack_bytes_echo_gap')
  if (!safePositiveInteger(body.acked_bytes) || body.acked_bytes !== sse.bytes) throw new Error('acked bytes')
  confirmAck(sse, ack)
  return { ack_bytes_echo_gap: false }
}

function handleAlive(handle) {
  return !!handle && handle.exitCode == null && handle.signalCode == null
}

function classifyPs(result) {
  if (!result || result.error) return { kind: 'error', error: messageOf(result && result.error ? result.error : 'ps failed') }
  if (result.signal) return { kind: 'error', error: 'ps signal ' + result.signal }
  const stderr = String(result.stderr || '')
  if (stderr.trim()) return { kind: 'error', error: 'ps stderr ' + stderr.trim() }
  const text = String(result.stdout || '').trim()
  if (result.status === 1 && !text) return { kind: 'gone' }
  if (result.status !== 0) return { kind: 'error', error: 'ps status ' + result.status }
  if (!text) return { kind: 'error', error: 'ps empty' }
  return { kind: 'text', text }
}

function parsePsText(text) {
  const match = String(text).match(/^(\d+)\s+(\w{3}\s+\w{3}\s+\d{1,2}\s+\d{2}:\d{2}:\d{2}\s+\d{4})\s+([\s\S]+)$/)
  if (!match) return null
  return { kind: 'row', pid: Number(match[1]), startTime: match[2], command: match[3] }
}

function positivePid(val) {
  return typeof val === 'number' && Number.isSafeInteger(val) && val > 0
}

function identityKnown(item, expectedRunId) {
  if (!item || item.verified !== true || !positivePid(item.pid)) return false
  if (!item.startTime || !item.command || !item.token || !item.smokeId) return false
  if (!String(item.command).includes(item.token)) return false
  if (!expectedRunId) return true
  if (item.runId !== expectedRunId || !String(item.token).includes(expectedRunId)) return false
  if (item.role === 'electron') return item.smokeId === expectedRunId
  return item.role === 'core' && positivePid(item.generation) && item.smokeId === expectedRunId + '-core-' + item.generation
}

function sameInstance(item, row, expectedRunId) {
  if (!identityKnown(item, expectedRunId) || !row || row.kind !== 'row') return false
  if (Number(row.pid) !== Number(item.pid)) return false
  if (!row.startTime || row.startTime !== item.startTime) return false
  if (!row.command || row.command !== item.command) return false
  if (!String(row.command).includes(item.token)) return false
  return true
}

function resolveQuery(item, query) {
  let row
  try {
    row = query(item)
  } catch (err) {
    return { kind: 'error', error: messageOf(err) }
  }
  if (row && row.kind === 'text') row = parsePsText(row.text) || { kind: 'error', error: 'ps unparsed' }
  if (!row || row.kind === 'gone') {
    if (handleAlive(item && item.handle)) return { kind: 'error', error: 'ps missed a live handle' }
    return { kind: 'gone' }
  }
  if (row.kind === 'error') return row
  if (row.kind !== 'row') return { kind: 'error', error: 'ps unparsed' }
  return row
}

function inspectOwned(tracked, query, expectedRunId) {
  const record = { leftovers: [], gone: [], reused: [], unverified: [], errors: [], queryError: '' }
  for (const item of tracked) {
    if (!identityKnown(item, expectedRunId)) {
      record.unverified.push(item && item.pid)
      continue
    }
    const row = resolveQuery(item, query)
    if (row.kind === 'error') {
      record.errors.push({ pid: item.pid, error: row.error || 'ps failed' })
      continue
    }
    if (row.kind === 'gone') {
      record.gone.push(item.pid)
      continue
    }
    if (!sameInstance(item, row, expectedRunId)) {
      record.reused.push(item.pid)
      continue
    }
    record.leftovers.push(item)
  }
  record.queryError = record.errors.map((item) => item.error).join('; ')
  const ok = record.leftovers.length === 0 && record.reused.length === 0 && record.unverified.length === 0 && record.errors.length === 0
  return { ok, record }
}

async function waitUntilGone(item, query, expectedRunId) {
  let last = { kind: 'row' }
  for (let attempt = 0; attempt < 20; attempt++) {
    last = resolveQuery(item, query)
    if (last.kind === 'error') return last
    if (!(last.kind === 'row' && sameInstance(item, last, expectedRunId))) return { kind: 'gone' }
    if (attempt < 19) await delay(50)
  }
  return last
}

async function forceClearOwned(tracked, query, kill, expectedRunId) {
  const killed = []
  const spared = []
  const reused = []
  const recheck = []
  const unverified = []
  const errors = []
  for (const item of tracked) {
    if (!identityKnown(item, expectedRunId)) {
      unverified.push(item && item.pid)
      continue
    }
    const row = resolveQuery(item, query)
    if (row.kind === 'error') {
      errors.push(row.error || 'ps failed')
      continue
    }
    if (row.kind === 'gone') {
      spared.push(item.pid)
      continue
    }
    if (!sameInstance(item, row, expectedRunId)) {
      reused.push(item.pid)
      errors.push('identity mismatch ' + item.pid)
      continue
    }
    try {
      kill(item.pid, item)
    } catch (err) {
      errors.push(messageOf(err))
      continue
    }
    killed.push(item.pid)
    const again = await waitUntilGone(item, query, expectedRunId)
    if (again.kind === 'error') {
      errors.push(again.error || 'ps failed')
      continue
    }
    if (again.kind !== 'gone') {
      errors.push('still alive ' + item.pid)
      continue
    }
    recheck.push({ pid: item.pid, gone: true })
  }
  const error = errors.join('; ')
  return {
    ok: errors.length === 0 && unverified.length === 0 && reused.length === 0,
    error,
    stopError: error,
    killed,
    spared,
    reused,
    recheck,
    unverified,
  }
}

async function settleOwned(tracked, query, kill, expectedRunId) {
  const natural = inspectOwned(tracked, query, expectedRunId)
  if (natural.ok) return { ok: true, natural, cleared: null }
  const cleared = natural.record.leftovers.length
    ? await forceClearOwned(natural.record.leftovers, query, kill, expectedRunId)
    : {
        ok: false,
        error: natural.record.queryError || (natural.record.unverified.length ? 'unverified identity' : 'reused pid'),
        stopError: natural.record.queryError || '',
        killed: [],
        spared: natural.record.reused.slice(),
        recheck: [],
        unverified: natural.record.unverified.slice(),
      }
  return { ok: false, natural, cleared }
}

function queryOwned(item) {
  const result = spawnSync('ps', ['-p', String(item.pid), '-o', 'pid=', '-o', 'lstart=', '-o', 'command='], { encoding: 'utf8' })
  const classified = classifyPs(result)
  if (classified.kind === 'gone') return classified
  if (classified.kind === 'text') return classified
  return { kind: 'error', error: classified.error || 'ps failed' }
}

function registerHandle(tracked, handle, smokeId) {
  if (!handle || !handle.pid) throw new Error('spawn missing pid')
  const entry = { handle, pid: Number(handle.pid), startTime: '', smokeId, verified: false }
  tracked.push(entry)
  return entry
}

function noteSpawn(tracked, handle, smokeId, sample, spec) {
  const extra = spec || {}
  const entry = {
    handle: handle || null,
    role: extra.role || '',
    generation: Number(extra.generation) || 0,
    pid: handle && handle.pid ? Number(handle.pid) : 0,
    startTime: '',
    command: '',
    smokeId: smokeId || '',
    runId: extra.runId || '',
    token: extra.token || '',
    verified: false,
  }
  if (tracked) tracked.push(entry)
  if (!entry.pid || !entry.smokeId || !entry.token || !handleAlive(handle) || typeof sample !== 'function') return entry
  let row
  try {
    row = sample(entry)
  } catch (err) {
    entry.sampleError = messageOf(err)
    return entry
  }
  if (!handleAlive(handle)) return entry
  if (row && row.kind === 'text') row = parsePsText(row.text)
  if (row && row.kind === 'row' && Number(row.pid) === entry.pid && row.startTime && row.command && String(row.command).includes(entry.token)) {
    entry.startTime = row.startTime
    entry.command = row.command
    entry.verified = true
  } else if (row && row.kind === 'error') {
    entry.sampleError = row.error || 'ps failed'
  }
  return entry
}

function ledgerLine(entry) {
  return JSON.stringify({
    role: entry.role || '',
    generation: Number(entry.generation) || 0,
    pid: entry.pid,
    startTime: entry.verified === true ? entry.startTime : '',
    command: entry.verified === true ? entry.command : '',
    smokeId: entry.smokeId,
    runId: entry.runId || '',
    token: entry.token || '',
    verified: entry.verified === true,
  })
}

function ledgerKey(row) {
  return [row.role, row.generation, row.runId, row.smokeId, row.pid, row.startTime, row.command, row.token].join('\0')
}

function ledgerRowError(row, expectedRunId, expectedCoreToken) {
  if (!row || typeof row !== 'object') return 'ledger fields'
  if (row.verified !== true) return 'ledger unverified'
  if (!positivePid(row.pid)) return 'ledger pid'
  if (!row.startTime || !row.command || !row.token || !row.smokeId) return 'ledger fields'
  if (!String(row.command).includes(String(row.token))) return 'ledger command'
  if (row.role === 'core' && !positivePid(row.generation)) return 'ledger generation'
  if (!expectedRunId) return ''
  if (row.runId !== expectedRunId) return 'ledger foreign run'
  if (!String(row.token).includes(expectedRunId)) return 'ledger token'
  if (row.role === 'electron') return row.smokeId === expectedRunId ? '' : 'ledger electron id'
  if (row.role !== 'core') return 'ledger role'
  if (expectedCoreToken && row.token !== expectedCoreToken) return 'ledger token'
  if (row.smokeId !== expectedRunId + '-core-' + row.generation) return 'ledger core id'
  return ''
}

function adoptCore(tracked, row) {
  tracked.push({
    handle: null,
    role: row.role || '',
    generation: Number.isSafeInteger(row.generation) ? row.generation : 0,
    pid: row.pid,
    startTime: String(row.startTime),
    command: String(row.command),
    smokeId: String(row.smokeId),
    runId: String(row.runId || ''),
    token: String(row.token),
    verified: true,
  })
}

function adoptLedger(tracked, text, expectedRunId, expectedCoreToken) {
  const errors = []
  const existingByGen = new Map()
  for (const item of tracked) {
    if (item && item.role === 'core' && positivePid(item.generation) && (!expectedRunId || item.runId === expectedRunId)) {
      existingByGen.set(item.generation, ledgerKey(item))
    }
  }
  const seenInFile = new Set()
  const currentCores = []
  for (const line of String(text || '').split('\n')) {
    if (!line.trim()) continue
    let row
    try {
      row = JSON.parse(line)
    } catch (err) {
      errors.push('ledger bad json')
      continue
    }
    const problem = ledgerRowError(row, expectedRunId, expectedCoreToken)
    if (problem) {
      errors.push(problem)
      continue
    }
    if (row.role === 'core' && positivePid(row.generation)) {
      const generation = row.generation
      if (seenInFile.has(generation)) {
        errors.push('ledger duplicate generation')
        continue
      }
      seenInFile.add(generation)
      if (existingByGen.has(generation)) {
        if (existingByGen.get(generation) === ledgerKey(row)) {
          currentCores.push(row)
          continue
        }
        errors.push('ledger duplicate generation')
        continue
      }
      adoptCore(tracked, row)
      existingByGen.set(generation, ledgerKey(row))
      currentCores.push(row)
      continue
    }
    if (tracked.some((item) => ledgerKey(item) === ledgerKey(row))) continue
    adoptCore(tracked, row)
  }
  for (const generation of existingByGen.keys()) {
    if (!seenInFile.has(generation)) errors.push('ledger missing previous generation')
  }
  return { tracked, errors, currentCores }
}

function requiredCoreSpec(spec) {
  if (spec && typeof spec === 'object' && !Array.isArray(spec) && Array.isArray(spec.pids)) {
    return { pids: spec.pids, requireAll: spec.requireAll === true }
  }
  if (Array.isArray(spec)) return { pids: spec, requireAll: false }
  if (spec === undefined) return { pids: [], requireAll: false }
  return { pids: [spec], requireAll: false }
}

function reconcileLedger(tracked, ledgerText, expectedRunId, requiredSpec, expectedCoreToken) {
  const errors = []
  let currentCores = []
  if (ledgerText == null) errors.push('ledger missing')
  else if (!String(ledgerText).trim()) errors.push('ledger empty')
  else {
    const adopted = adoptLedger(tracked, ledgerText, expectedRunId, expectedCoreToken)
    adopted.errors.forEach((item) => errors.push(item))
    currentCores = adopted.currentCores
  }
  if (!currentCores.length) errors.push('no verified core generation')
  const spec = requiredCoreSpec(requiredSpec)
  for (const value of spec.pids) {
    if (!spec.requireAll && (value === undefined || value === null)) continue
    if (!positivePid(value)) {
      errors.push('required core pid invalid')
      continue
    }
    if (!currentCores.some((item) => item.pid === value)) errors.push('ready child mismatch')
  }
  return { tracked, errors, currentCores }
}

async function teardownSmokeRun(options) {
  const tracked = options.tracked || []
  const query = options.query
  const kill = options.kill
  const runId = options.runId
  const hostClear = await forceClearOwned(options.host || [], query, kill, runId)
  const ledgerErrors = []
  let ledgerText = null
  let readFailed = false
  try {
    ledgerText = options.readLedger()
  } catch (err) {
    readFailed = true
    ledgerErrors.push('ledger read ' + messageOf(err))
  }
  if (!readFailed) {
    const spec = options.requiredCores || {
      pids: Object.prototype.hasOwnProperty.call(options, 'reportChild')
        ? [options.readyChild, options.reportChild]
        : [options.readyChild],
      requireAll: options.requireAll === true,
    }
    reconcileLedger(tracked, ledgerText, runId, spec, options.expectedCoreToken).errors.forEach((item) => ledgerErrors.push(item))
  }
  const cores = tracked.filter((item) => item.role === 'core' && (!runId || item.runId === runId))
  const coreClear = await forceClearOwned(cores, query, kill, runId)
  return { hostClear, coreClear, ledgerErrors, tracked }
}

function formatFinally(result) {
  return 'finally-clear ' + JSON.stringify(result)
}

function finishOwned(input) {
  const settled = input && input.settled
  const finallyClear = input && input.finallyClear
  const naturalOk = !!(settled && settled.ok === true)
  const finallyOk = !!(finallyClear && finallyClear.ok === true)
  const runError = input && input.runError ? String(input.runError) : ''
  const ledgerErrors = input && input.ledgerErrors || []
  const forcedKill = !!(finallyClear && Array.isArray(finallyClear.killed) && finallyClear.killed.length > 0)
  const ok = runError === '' && naturalOk && finallyOk && ledgerErrors.length === 0 && !forcedKill
  const finallyLine = formatFinally(finallyClear || { ok: false, error: 'not run' })
  const body = Object.assign({}, input && input.summary || {}, {
    ok,
    natural: naturalOk ? 'clear' : 'failed',
    finally: finallyOk ? 'clear' : 'failed',
  })
  return {
    ok,
    finallyLine,
    smokeLine: ok ? 'smoke ' + JSON.stringify(body) : '',
    failure: ok ? '' : (runError || 'smoke failed ' + JSON.stringify({ natural: settled, finally: finallyClear, ledgerErrors })),
  }
}

function emitSmokeReport(report, out, err) {
  err.push(report.finallyLine)
  if (!report.ok) {
    err.push(report.failure)
    return report
  }
  out.push(report.smokeLine)
  return report
}

function standInElectron(exits, relaunches) {
  function BrowserWindow() {
    this.webContents = {
      id: 1,
      on() {},
      setWindowOpenHandler() {},
      send() {},
    }
    this.on = function () {}
    this.loadURL = function () { return Promise.resolve() }
  }
  BrowserWindow.getFocusedWindow = function () { return null }
  return {
    app: {
      isPackaged: true,
      requestSingleInstanceLock() { return true },
      releaseSingleInstanceLock() {},
      exit(code) { exits.push(code === undefined ? null : code) },
      relaunch(opts) { relaunches.push(opts) },
      whenReady() { return Promise.resolve() },
      on() {},
      once() {},
      getPath() { return os.tmpdir() },
      getVersion() { return '1.1.0' },
    },
    BrowserWindow,
    dialog: {},
    ipcMain: { handle() {} },
    powerMonitor: { on() {} },
    protocol: { registerSchemesAsPrivileged() {}, handle() {} },
    session: { defaultSession: { webRequest: { onBeforeRequest() {}, onHeadersReceived() {} }, setProxy() { return Promise.resolve() } } },
    shell: {},
  }
}

function isolatedCoreLaunch(bins) {
  return async function (options) {
    bins.push(options && options.bin)
    const child = { pid: 4242, on() {}, once() {}, off() {} }
    if (options && typeof options.onSpawn === 'function') options.onSpawn(child)
    return { child, agent: {}, ready: { endpoint: '/tmp/packaged.sock', transport: 'uds' }, key: {} }
  }
}

async function loadProductionMain(env) {
  const Module = require('module')
  const indexPath = path.join(desk, 'dist', 'main', 'index.js')
  const fromIndex = Module.createRequire(indexPath)
  const exits = []
  const relaunches = []
  const bins = []
  const resourcesPath = '/packaged-resources'
  const electron = standInElectron(exits, relaunches)
  const saved = {}
  for (const key of ['TONGTOU_E2E_REPORT', 'TONGTOU_E2E_MODE', 'TONGTOU_BIN']) {
    saved[key] = process.env[key]
    if (!env || env[key] === undefined) delete process.env[key]
    else process.env[key] = env[key]
  }
  const savedResources = process.resourcesPath
  process.resourcesPath = resourcesPath
  const orig = Module.prototype.require
  const life = fromIndex('./lifecycle.js')
  const launchMod = fromIndex('./core_launch.js')
  const origCreate = life.createLifecycle
  const origStart = launchMod.startPinnedCore
  const origSupervise = life.superviseCore
  let captured = null
  let driven = false
  life.createLifecycle = function (options) {
    captured = options
    return origCreate.call(this, options)
  }
  launchMod.startPinnedCore = isolatedCoreLaunch(bins)
  life.superviseCore = async function () {
    const core = await origSupervise.apply(this, arguments)
    driven = true
    return core
  }
  Module.prototype.require = function (request) {
    if (request === 'electron') return electron
    return orig.apply(this, arguments)
  }
  try {
    delete require.cache[indexPath]
    fromIndex('./index.js')
    const readyDeadline = Date.now() + 2000
    while (!driven && Date.now() < readyDeadline) await new Promise((resolve) => setTimeout(resolve, 10))
    if (!driven) throw new Error('packaged ready path did not finish')
    if (captured && typeof captured.relaunch === 'function') captured.relaunch(['--restored'])
    const report = env && env.TONGTOU_E2E_REPORT
    return {
      exits: exits.slice(),
      relaunches: relaunches.slice(),
      reportExists: !!(report && fs.existsSync(report)),
      packaged: electron.app.isPackaged === true,
      bins: bins.slice(),
      resourcesPath,
      driven,
    }
  } finally {
    life.createLifecycle = origCreate
    launchMod.startPinnedCore = origStart
    life.superviseCore = origSupervise
    Module.prototype.require = orig
    delete require.cache[indexPath]
    if (savedResources === undefined) delete process.resourcesPath
    else process.resourcesPath = savedResources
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
    const childEnv = await sanitizeEnv(process.env)
    let wired = false
    let win = null
    let generation = 0
    const ledgerPath = process.env.TONGTOU_SMOKE_LEDGER || ''
    const baseId = process.env.TONGTOU_SMOKE_ID || ''
    const launch = () => {
      const controller = new AbortController()
      launchControl.cancel = () => controller.abort()
      launchControl.inFlight = true
      return startPinnedCore({
        bin: process.env.TONGTOU_BIN,
        args: ['desktop-core'],
        spawn: (bin, args, spawnOptions) => {
          const child = spawnChild(bin, args, spawnOptions)
          generation += 1
          const stagedBin = process.env.TONGTOU_BIN || ''
          const entry = noteSpawn(null, child, baseId + '-core-' + generation, queryOwned, {
            role: 'core',
            generation,
            runId: baseId,
            token: stagedBin,
          })
          if (ledgerPath) fs.appendFileSync(ledgerPath, ledgerLine(entry) + '\n')
          return child
        },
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
      const ackNote = noteAck({ status: sse.status, bytes: sse.bytes }, { status: ack.status, body: ack.body })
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
      facts.ack_bytes_echo_gap = ackNote.ack_bytes_echo_gap === true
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
  const ledgerPath = path.join(destRoot, 'ledger.jsonl')
  const stagedBin = path.join(destRoot, 'tongtou-' + smokeId)
  fs.copyFileSync(bin, stagedBin)
  fs.chmodSync(stagedBin, 0o755)
  const tracked = []
  let finallyClear = { ok: false, error: 'not run', stopError: '', killed: [], spared: [], reused: [], recheck: [], unverified: [] }
  let settled = null
  let runError = ''
  let summaryFields = null
  let readyChild
  let reportChild
  let earlyLedgerErrors = []
  let teardown = { hostClear: finallyClear, coreClear: finallyClear, ledgerErrors: ['ledger missing'] }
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
      TONGTOU_BIN: stagedBin,
      TONGTOU_SMOKE_REPORT: report,
      TONGTOU_SMOKE_READY: readyPath,
      TONGTOU_SMOKE_ID: smokeId,
      TONGTOU_SMOKE_LEDGER: ledgerPath,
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
    noteSpawn(tracked, child, smokeId, queryOwned, {
      role: 'electron',
      generation: 0,
      runId: smokeId,
      token: '--tongtou-smoke-id=' + smokeId,
    })
    child.stderr.on('data', (chunk) => {
      if (stderr.join('').length < 8000) stderr.push(String(chunk))
    })
    const exitPromise = waitForExit(child, 45000, tracked)
    exitPromise.catch(() => {})
    const ready = await waitForFile(readyPath, 25000)
    readyChild = ready.child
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
    reportChild = body.facts ? body.facts.child_pid : undefined
    await delay(400)
    const earlyText = fs.existsSync(ledgerPath) ? fs.readFileSync(ledgerPath, 'utf8') : null
    earlyLedgerErrors = reconcileLedger(tracked, earlyText, smokeId, {
      pids: [readyChild, reportChild],
      requireAll: true,
    }, stagedBin).errors
    settled = await settleOwned(tracked, queryOwned, stopPid, smokeId)
    summaryFields = {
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
      ack_bytes_echo_gap: body.facts.ack_bytes_echo_gap === true,
      probe: body.facts.probe,
      probe_body: body.facts.probe_body,
      events: body.events,
    }
  } catch (err) {
    runError = messageOf(err)
  } finally {
    try {
      teardown = await teardownSmokeRun({
        tracked,
        host: tracked.filter((item) => item.role === 'electron'),
        runId: smokeId,
        readyChild,
        reportChild,
        requireAll: runError === '',
        expectedCoreToken: stagedBin,
        readLedger() {
          if (!fs.existsSync(ledgerPath)) return null
          return fs.readFileSync(ledgerPath, 'utf8')
        },
        query: queryOwned,
        kill: stopPid,
      })
      const pieces = [teardown.hostClear.error, teardown.coreClear.error].concat(teardown.ledgerErrors).filter(Boolean)
      finallyClear = {
        ok: teardown.hostClear.ok === true && teardown.coreClear.ok === true && teardown.ledgerErrors.length === 0,
        error: pieces.join('; '),
        stopError: pieces.join('; '),
        killed: teardown.hostClear.killed.concat(teardown.coreClear.killed),
        spared: teardown.hostClear.spared.concat(teardown.coreClear.spared),
        reused: teardown.hostClear.reused.concat(teardown.coreClear.reused),
        recheck: teardown.hostClear.recheck.concat(teardown.coreClear.recheck),
        unverified: teardown.hostClear.unverified.concat(teardown.coreClear.unverified),
      }
    } catch (err) {
      finallyClear = { ok: false, error: messageOf(err), stopError: messageOf(err), killed: [], spared: [], reused: [], recheck: [], unverified: [] }
      teardown = { hostClear: finallyClear, coreClear: finallyClear, ledgerErrors: [messageOf(err)] }
    }
    try {
      fs.rmSync(destRoot, { recursive: true, force: true })
    } catch (err) {
      finallyClear.ok = false
      finallyClear.error = finallyClear.error ? finallyClear.error + '; ' + messageOf(err) : messageOf(err)
    }
  }
  const outcome = finishOwned({
    settled,
    finallyClear,
    runError,
    ledgerErrors: earlyLedgerErrors.concat(teardown.ledgerErrors || []),
    summary: summaryFields || {},
  })
  emitSmokeReport(outcome, {
    push(line) { process.stdout.write(line + '\n') },
  }, {
    push(line) { process.stderr.write(line + '\n') },
  })
  if (!outcome.ok) throw new Error(outcome.failure)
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
    const ackNote = noteAck(
      { status: facts.sse, bytes: facts.sse_bytes },
      { status: facts.ack, body: facts.ack_body },
    )
    if (ackNote.ack_bytes_echo_gap === true && facts.ack_bytes_echo_gap !== true) problems.push('ack echo gap not recorded')
    if (ackNote.ack_bytes_echo_gap === false && facts.ack_bytes_echo_gap === true) problems.push('ack echo gap with a count')
  } catch (err) {
    problems.push(messageOf(err))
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

function waitForExit(child, timeoutMs, tracked) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      const item = (tracked || []).find((row) => row.handle === child || row.pid === child.pid)
      if (!item || !item.startTime) {
        reject(new Error('electron timeout untracked'))
        return
      }
      forceClearOwned([item], queryOwned, stopPid).then(
        (cleared) => reject(new Error('electron timeout ' + JSON.stringify(cleared))),
        (err) => reject(err),
      )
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
  const off = ['OnlyLoadAppFromAsar', 'EnableEmbeddedAsarIntegrityValidation']
  const cfg = { version: FuseVersion.V1, resetAdHocDarwinSignature: true }
  const expect = {}
  for (const [name, want] of Object.entries(frozen)) {
    const index = FuseV1Options[name]
    if (typeof index !== 'number') throw new Error('fuse api missing ' + name)
    const enabled = off.includes(name) ? false : want === 'on'
    cfg[index] = enabled
    expect[name] = enabled ? 0x31 : 0x30
  }
  if (Object.keys(expect).length !== 8) throw new Error('fuse count ' + Object.keys(expect).length)
  await flipFuses(binary, cfg)
  const wire = await getCurrentFuseWire(binary)
  for (const [name, want] of Object.entries(expect)) {
    if (wire[FuseV1Options[name]] !== want) throw new Error('smoke fuse mismatch: ' + name)
  }
  if (wire[FuseV1Options.LoadBrowserProcessSpecificV8Snapshot] !== 0x30) {
    throw new Error('smoke fuse stayed on: LoadBrowserProcessSpecificV8Snapshot')
  }
  return off
}

module.exports = {
  confirmAck,
  noteAck,
  classifyPs,
  parsePsText,
  sameInstance,
  registerHandle,
  noteSpawn,
  ledgerLine,
  adoptLedger,
  reconcileLedger,
  teardownSmokeRun,
  formatFinally,
  finishOwned,
  emitSmokeReport,
  stopPid,
  inspectOwned,
  forceClearOwned,
  settleOwned,
  loadProductionMain,
}
