'use strict'

const assert = require('assert')
const crypto = require('crypto')
const fs = require('fs')
const os = require('os')
const path = require('path')
const { EventEmitter } = require('events')
const { PassThrough } = require('stream')
const { execFileSync, spawn } = require('child_process')
const test = require('node:test')

const root = path.join(__dirname, '..')
const life = require('../dist/main/lifecycle')
const env = require('../dist/main/env_sanitize')
const bridge = require('../dist/main/bridge_policy')
const { startPinnedCore } = require('../dist/main/core_launch')
const { forwardAppRequest } = require('../dist/main/app_forward')
const { dispatchBridge, createGestureBroker } = require('../dist/main/bridge_host')
const pack = require('../scripts/pack-linux')
const mtls = require('../dist/main/mtls_client')

function fakeChild(pid) {
  const child = new EventEmitter()
  child.fake = true
  child.pid = pid
  child.killed = null
  child.stdin = new PassThrough()
  child.stdout = new PassThrough()
  child.stderr = new PassThrough()
  child.kill = function kill(sig) { this.killed = sig }
  return child
}

function countSystemReclaim(run) {
  const cp = require('child_process')
  const realKill = process.kill
  const realSpawn = cp.spawn
  let kills = 0
  let taskkills = 0
  process.kill = function countedKill() {
    kills += 1
    return true
  }
  cp.spawn = function countedSpawn(cmd) {
    if (cmd === 'taskkill') {
      taskkills += 1
      const killer = new EventEmitter()
      process.nextTick(() => killer.emit('error', new Error('taskkill blocked')))
      return killer
    }
    return realSpawn.apply(this, arguments)
  }
  return Promise.resolve()
    .then(run)
    .finally(() => {
      process.kill = realKill
      cp.spawn = realSpawn
    })
    .then(() => ({ kills, taskkills }))
}

function issueReady(dir) {
  const run = (args) => execFileSync('openssl', args, { cwd: dir })
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ec', { namedCurve: 'prime256v1' })
  const publicKeyPem = publicKey.export({ type: 'spki', format: 'pem' })
  const privateKeyPem = privateKey.export({ type: 'pkcs8', format: 'pem' })
  fs.writeFileSync(path.join(dir, 'client.key'), privateKeyPem)
  run(['genpkey', '-algorithm', 'EC', '-pkeyopt', 'ec_paramgen_curve:P-256', '-out', 'ca.key'])
  run(['req', '-new', '-x509', '-key', 'ca.key', '-subj', '/CN=tongtou-test-ca', '-days', '1', '-out', 'ca.crt'])
  run(['genpkey', '-algorithm', 'EC', '-pkeyopt', 'ec_paramgen_curve:P-256', '-out', 'server.key'])
  run(['req', '-new', '-key', 'server.key', '-subj', '/CN=tongtou-core.internal', '-out', 'server.csr'])
  run(['x509', '-req', '-in', 'server.csr', '-CA', 'ca.crt', '-CAkey', 'ca.key', '-CAcreateserial', '-days', '1', '-out', 'server.crt'])
  run(['req', '-new', '-key', 'client.key', '-subj', '/CN=tongtou-electron-main', '-out', 'client.csr'])
  run(['x509', '-req', '-in', 'client.csr', '-CA', 'ca.crt', '-CAkey', 'ca.key', '-CAcreateserial', '-days', '1', '-out', 'client.crt'])
  const rootCert = new crypto.X509Certificate(fs.readFileSync(path.join(dir, 'ca.crt')))
  const server = new crypto.X509Certificate(fs.readFileSync(path.join(dir, 'server.crt')))
  return {
    publicKey,
    privateKey,
    publicKeyPem,
    privateKeyPem,
    ready: {
      status: 'READY',
      proto_ver: 'desktop-core.v1',
      transport: 'uds',
      endpoint: '/tmp/f6a-r3.sock',
      server_name: 'tongtou-core.internal',
      root_ca_cert_pem: fs.readFileSync(path.join(dir, 'ca.crt'), 'utf8'),
      root_ca_spki_sha256: mtls.sha256Hex(rootCert.publicKey.export({ type: 'spki', format: 'der' })),
      server_cert_pem: fs.readFileSync(path.join(dir, 'server.crt'), 'utf8'),
      server_cert_fingerprint: mtls.sha256Hex(server.raw),
      signed_client_cert_pem: fs.readFileSync(path.join(dir, 'client.crt'), 'utf8'),
    },
  }
}

test('missing binary, early exit, stdin failure, and a failed first health probe never become ready', async () => {
  const reclaimed = await countSystemReclaim(async () => {
  const missing = fakeChild(41)
  const enoent = Object.assign(new Error('spawn missing'), { code: 'ENOENT' })
  await assert.rejects(() => startPinnedCore({
    bin: '/missing/tongtou',
    readyTimeoutMs: 200,
    spawn() {
      process.nextTick(() => missing.emit('error', enoent))
      return missing
    },
  }), (err) => err.code === 'ENOENT')
  assert.equal(missing.killed, 'SIGKILL')

  const missingReal = fakeChild(45)
  await assert.rejects(() => startPinnedCore({
    bin: '/missing/tongtou-real',
    readyTimeoutMs: 200,
    spawn() {
      process.nextTick(() => missingReal.emit('error', Object.assign(new Error('spawn missing'), { code: 'ENOENT' })))
      return missingReal
    },
  }), (err) => err.code === 'ENOENT')
  assert.equal(missingReal.killed, 'SIGKILL')

  const early = fakeChild(42)
  await assert.rejects(() => startPinnedCore({
    bin: '/usr/bin/true',
    readyTimeoutMs: 200,
    spawn() {
      process.nextTick(() => early.emit('exit', 2, null))
      return early
    },
  }), /core exited before ready: 2/)
  assert.equal(early.killed, 'SIGKILL')

  const brokenStdin = fakeChild(43)
  brokenStdin.stdin.write = (_line, cb) => {
    cb(Object.assign(new Error('EPIPE'), { code: 'EPIPE' }))
    return true
  }
  await assert.rejects(() => startPinnedCore({
    bin: '/usr/bin/true',
    readyTimeoutMs: 200,
    spawn() { return brokenStdin },
  }), (err) => err.code === 'EPIPE')
  assert.equal(brokenStdin.killed, 'SIGKILL')

  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-r3-'))
  const issued = issueReady(dir)
  const unhealthy = fakeChild(44)
  let probed = null
  await assert.rejects(() => startPinnedCore({
    bin: '/usr/bin/true',
    readyTimeoutMs: 1000,
    buildBootstrapFrame() {
      return {
        frame: {
          proto_ver: 'desktop-core.v1',
          client_pubkey_pem: issued.publicKeyPem,
          bootstrap_token: 'ab'.repeat(32),
          parent_pid: process.pid,
        },
        key: issued,
      }
    },
    spawn() {
      process.nextTick(() => unhealthy.stdout.end(JSON.stringify(issued.ready) + '\n'))
      return unhealthy
    },
    connect() {
      const sock = new PassThrough()
      sock.once = (event, fn) => { sock['on' + event] = fn; return sock }
      return sock
    },
    probeHealth(info) {
      probed = info
      return { statusCode: 503 }
    },
  }), /health probe failed: 503/)
  assert.equal(probed && probed.path, '/api/v1/health')
  assert.equal(probed.hostname, 'tongtou-core.internal')
  assert.equal(unhealthy.killed, 'SIGKILL')
  for (const name of fs.readdirSync(dir)) fs.rmSync(path.join(dir, name))
  fs.rmdirSync(dir)
  })
  assert.equal(reclaimed.kills, 0)
  assert.equal(reclaimed.taskkills, 0)
})

test('a missing binary still surfaces the real ENOENT from spawn', async () => {
  const missing = path.join(os.tmpdir(), 'f6a-r2-missing-' + process.pid + '-' + Date.now())
  await assert.rejects(() => startPinnedCore({
    bin: missing,
    readyTimeoutMs: 500,
  }), (err) => err && err.code === 'ENOENT')
})

test('loadURL failure reclaims the child and trips on the fifth try', async () => {
  const kids = []
  const lc = life.createLifecycle({ setTimer() { return 1 }, clearTimer() {} })
  await assert.rejects(() => life.superviseCore(lc, async () => {
    const child = {
      fake: true,
      pid: kids.length + 1,
      killed: null,
      kill(sig) { this.killed = sig },
      stdin: { end() {} },
      once() {},
    }
    kids.push(child)
    return { child }
  }, async () => {
    throw new Error('loadURL failed')
  }), (err) => err.message === life.TRIP_MESSAGE)
  assert.equal(kids.length, 5)
  assert.equal(kids.every((child) => child.killed === 'SIGKILL'), true)
  assert.equal(lc.tripped(), true)
  assert.equal(lc.state(), 'Exit')
  assert.equal(lc.lockHeld(), false)
  assert.equal(lc.events().includes('CoreStopped'), true)
  const main = fs.readFileSync(path.join(root, 'src', 'main', 'index.ts'), 'utf8')
  const host = fs.readFileSync(path.join(root, 'src', 'main', 'bridge_host.ts'), 'utf8')
  assert.equal(main.includes("await win.loadURL('app://tongtou/')"), true)
  assert.equal(main.includes('consumeGesture'), true)
  assert.equal(main.includes('bindGestureInputs(win, gesture)'), true)
  assert.equal(host.includes("before-mouse-event"), true)
  assert.equal(host.includes("mouse.type !== 'mouseDown'"), true)
  assert.equal(host.includes("input.type !== 'keyDown'"), true)
  assert.equal(main.includes('launchInFlight'), true)
})

test('null-body statuses and HEAD do not forward a body; construction and cancel return 502', async () => {
  async function once(status, method) {
    const res = await forwardAppRequest({
      url: 'app://tongtou/api/v1/health',
      method,
      headers: {},
    }, {}, (_opts, cb) => {
      const incoming = new PassThrough()
      process.nextTick(() => {
        cb(Object.assign(incoming, { statusCode: status, headers: { 'content-type': 'text/plain' } }))
        incoming.end('hidden')
      })
      return new PassThrough()
    })
    assert.equal(res.status, status)
    assert.equal(await res.text(), '')
  }
  await once(204, 'GET')
  await once(205, 'DELETE')
  await once(304, 'GET')
  await once(200, 'HEAD')

  const broken = await forwardAppRequest({
    url: 'app://tongtou/api/v1/health',
    method: 'GET',
  }, {}, (_opts, cb) => {
    process.nextTick(() => cb({ statusCode: 200, headers: {}, on() {}, destroy() {} }))
    return new PassThrough()
  })
  assert.equal(broken.status, 502)

  const controller = new AbortController()
  let destroyed = null
  const pending = forwardAppRequest({
    url: 'app://tongtou/events/stream',
    method: 'GET',
    signal: controller.signal,
  }, {}, () => {
    const req = new PassThrough()
    req.destroy = (err) => {
      destroyed = err
      req.emit('error', err)
      return req
    }
    return req
  })
  controller.abort()
  const aborted = await pending
  assert.equal(aborted.status, 502)
  assert.equal(destroyed && destroyed.message, 'aborted')
})

test('bridge requires an empty port and a main-process gesture token', async () => {
  assert.equal(bridge.isTongtouAppURL('app://tongtou/index.html'), true)
  assert.equal(bridge.isTongtouAppURL('app://tongtou:8443/'), false)
  assert.equal(bridge.isTongtouAppURL('app://tongtou:443/index.html'), false)
  const auditFile = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-r3-audit-')), 'audit.log')
  const frame = { url: 'app://tongtou/index.html', parent: null }
  const event = { senderFrame: frame, sender: { id: 1, mainFrame: frame } }
  const gesture = createGestureBroker()
  const opened = []
  const deps = {
    auditFile,
    consumeGesture: (token, spec) => gesture.consume(token, spec),
    openExternal: async (url) => { opened.push(url) },
    getVersion: () => '1.1.0',
    coreStatus: () => 'Running',
    windowAction() {},
    pickDirectory: async () => '',
  }
  const port = await dispatchBridge({
    senderFrame: { url: 'app://tongtou:8443/index.html', parent: null },
    sender: { mainFrame: { url: 'app://tongtou:8443/index.html' } },
  }, 'shell.openExternal', {
    url: 'https://github.com/docs',
    gestureToken: gesture.issue({ windowId: 1, action: 'shell.openExternal' }),
  }, deps)
  assert.equal(port.reason, 'origin')
  const forged = await dispatchBridge(event, 'shell.openExternal', {
    url: 'https://github.com/docs',
    userGesture: true,
  }, deps)
  assert.equal(forged.reason, 'command')
  assert.deepEqual(opened, [])
  const token = gesture.issue({ windowId: 1, action: 'shell.openExternal' })
  const ok = await dispatchBridge(event, 'shell.openExternal', {
    url: 'https://github.com/docs',
    gestureToken: token,
  }, deps)
  assert.equal(ok.ok, true)
  const replay = await dispatchBridge(event, 'shell.openExternal', {
    url: 'https://github.com/docs',
    gestureToken: token,
  }, deps)
  assert.equal(replay.reason, 'no-gesture')
  const check = await dispatchBridge(event, 'update.check', null, deps)
  const apply = await dispatchBridge(event, 'update.apply', {}, deps)
  assert.deepEqual(check, { ok: false, reason: 'unavailable' })
  assert.deepEqual(apply, { ok: false, reason: 'unavailable' })
  deps.openExternal = async () => { throw new Error('blocked') }
  const failed = await dispatchBridge(event, 'shell.openExternal', {
    url: 'https://github.com/docs',
    gestureToken: gesture.issue({ windowId: 1, action: 'shell.openExternal' }),
  }, deps)
  assert.equal(failed.reason, 'execution-failed')
  const lines = fs.readFileSync(auditFile, 'utf8').trim().split('\n').map((line) => JSON.parse(line))
  const updates = lines.filter((line) => line.command === 'update.check' || line.command === 'update.apply')
  assert.equal(updates.some((line) => line.phase === 'admit' && line.ok === true), true)
  assert.equal(updates.some((line) => line.phase === 'execution' && line.ok === false && line.reason === 'unavailable'), true)
  assert.equal(lines.some((line) => line.phase === 'execution' && line.reason === 'execution-failed'), true)
  assert.equal(lines.some((line) => line.accepted === true), false)
  const preload = fs.readFileSync(path.join(root, 'src', 'preload', 'index.ts'), 'utf8')
  assert.equal(preload.includes('tongtou:gesture-token'), true)
  assert.equal(preload.includes('userGesture'), false)
  fs.rmSync(auditFile)
  fs.rmdirSync(path.dirname(auditFile))
})

test('draining blocks a second quit, cancels an in-flight launch, and refuses an unconfirmed exit', async () => {
  let release
  const gate = new Promise((resolve) => { release = resolve })
  const child = {
    fake: true,
    pid: 9,
    killed: null,
    kill(sig) { this.killed = sig },
    stdin: { end() {} },
    once() {},
  }
  const lc = life.createLifecycle({ setTimer() { return 1 }, clearTimer() {} })
  const pending = life.superviseCore(lc, async () => {
    await gate
    return { child }
  }, async () => {})
  const first = { preventDefault() { first.hit = true } }
  assert.equal(lc.interceptQuit(first), true)
  assert.equal(first.hit, true)
  const again = { preventDefault() { again.hit = true } }
  assert.equal(lc.interceptQuit(again), false)
  assert.equal(again.hit, true)
  assert.equal(lc.events().includes('repeat-quit-blocked'), true)
  release()
  await assert.rejects(pending, /restart cancelled/)
  assert.equal(child.killed, 'SIGKILL')
  assert.equal(lc.tripped(), false)
  assert.equal(lc.lockHeld(), true)
  assert.equal(lc.events().includes('CoreStopped'), false)

  const stuck = new EventEmitter()
  stuck.pid = 77
  stuck.stdin = { end() {} }
  let armed = null
  const timed = life.createLifecycle({
    timeoutMs: 20,
    setTimer(fn) { armed = fn; return 2 },
    clearTimer() {},
    getChild: () => stuck,
    killTree: async () => false,
  })
  timed.beginShutdown('quit')
  await armed()
  assert.equal(timed.state(), 'ExitUnconfirmed')
  assert.equal(timed.lockHeld(), true)
  assert.equal(timed.events().includes('exit-unconfirmed'), true)
  assert.equal(timed.events().includes('CoreStopped'), false)
  assert.equal(timed.events().includes('release-lock'), false)

  const winChild = new EventEmitter()
  winChild.pid = 55
  const killer = new EventEmitter()
  let settled = 'pending'
  const waiting = life.killProcessTree(winChild, {
    platform: 'win32',
    timeoutMs: 200,
    spawn(cmd, argv) {
      assert.equal(cmd, 'taskkill')
      assert.deepEqual(argv, ['/PID', '55', '/T', '/F'])
      return killer
    },
  })
  waiting.then((ok) => { settled = ok })
  await new Promise((resolve) => setImmediate(resolve))
  assert.equal(settled, 'pending')
  killer.emit('exit', 0)
  await new Promise((resolve) => setImmediate(resolve))
  assert.equal(settled, 'pending')
  winChild.emit('exit', 1, null)
  assert.equal(await waiting, true)

  const expired = new EventEmitter()
  expired.pid = 56
  const late = life.killProcessTree(expired, {
    platform: 'win32',
    timeoutMs: 30,
    spawn() {
      const done = new EventEmitter()
      process.nextTick(() => done.emit('exit', 0))
      return done
    },
  })
  assert.equal(await late, false)
})

test('a hung health probe trips on the fifth failure', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-slice0-probe-'))
  const issued = issueReady(dir)
  let probes = 0
  const lc = life.createLifecycle({ setTimer() { return 1 }, clearTimer() {} })
  await assert.rejects(() => life.superviseCore(lc, () => startPinnedCore({
    bin: '/usr/bin/true',
    probeTimeoutMs: 40,
    buildBootstrapFrame() {
      return {
        frame: {
          proto_ver: 'desktop-core.v1',
          client_pubkey_pem: issued.publicKeyPem,
          bootstrap_token: 'ab'.repeat(32),
          parent_pid: process.pid,
        },
        key: issued,
      }
    },
    spawn() {
      const child = fakeChild(80 + probes)
      process.nextTick(() => child.stdout.end(JSON.stringify(issued.ready) + '\n'))
      return child
    },
    connect() {
      const sock = new PassThrough()
      sock.once = (event, fn) => { sock['on' + event] = fn; return sock }
      return sock
    },
    probeHealth() {
      probes += 1
      return new Promise(() => {})
    },
  }), async () => {}), (err) => err.message === life.TRIP_MESSAGE)
  assert.equal(probes, 5)
  assert.equal(lc.tripped(), true)
  for (const name of fs.readdirSync(dir)) fs.rmSync(path.join(dir, name))
  fs.rmdirSync(dir)
})

test('an exit during load counts once, and spawn registers the child before ready', async () => {
  let seen = null
  const early = fakeChild(3)
  const pendingReady = startPinnedCore({
    bin: '/usr/bin/true',
    readyTimeoutMs: 40,
    onSpawn(child) { seen = child },
    spawn() { return early },
  })
  await assert.rejects(pendingReady, /ready frame/)
  assert.equal(seen, early)

  let launches = 0
  let first = null
  const lc = life.createLifecycle({ setTimer() { return 1 }, clearTimer() {} })
  const pending = life.superviseCore(lc, async () => {
    launches += 1
    const child = fakeChild(200 + launches)
    if (!first) first = child
    return { child }
  }, () => new Promise(() => {}))
  await new Promise((resolve) => setTimeout(resolve, 20))
  assert.equal(launches, 1)
  first.emit('exit', 1, null)
  await new Promise((resolve) => setTimeout(resolve, 30))
  assert.equal(launches, 2)
  assert.equal(lc.tripped(), false)
  pending.catch(() => {})
})

test('quit during a hung start runs the shared deadline and holds the lock until exit', async () => {
  let armed = null
  let quietExit = null
  const quiet = life.createLifecycle({
    timeoutMs: 3000,
    setTimer(fn, ms) {
      armed = fn
      assert.fail('no-child quit armed a timer at ' + ms)
    },
    clearTimer() {},
    getChild: () => null,
    app: {
      releaseSingleInstanceLock() {},
      exit(code) { quietExit = code },
    },
  })
  quiet.beginShutdown('quit')
  assert.equal(armed, null)
  assert.equal(quiet.state(), 'Exit')
  assert.equal(quiet.lockHeld(), false)
  assert.equal(quietExit, 0)
  assert.equal(quiet.events().includes('CoreStopped'), true)

  const tripped = life.createLifecycle({
    setTimer() { assert.fail('tripped quit armed a timer') },
    clearTimer() {},
    getChild: () => null,
    app: { releaseSingleInstanceLock() {}, exit() {} },
  })
  for (let i = 0; i < 5; i += 1) tripped.recordStartFailure()
  tripped.beginShutdown('quit')
  assert.equal(tripped.state(), 'Exit')
  assert.equal(tripped.lockHeld(), false)

  const child = new EventEmitter()
  child.pid = 41
  child.stdin = { end() {} }
  let current = null
  let fired = null
  let released = false
  const live = life.createLifecycle({
    timeoutMs: 3000,
    setTimer(fn, ms) {
      assert.equal(ms, Math.floor(3000 / 2))
      fired = fn
      return 5
    },
    clearTimer() {},
    getChild: () => current,
    killTree: async () => false,
    app: { releaseSingleInstanceLock() { released = true } },
  })
  const hung = life.superviseCore(live, async () => {
    current = child
    await new Promise(() => {})
  }, async () => {})
  await new Promise((resolve) => setTimeout(resolve, 20))
  assert.equal(current, child)
  live.interceptQuit({ preventDefault() {} })
  await fired()
  assert.equal(live.state(), 'ExitUnconfirmed')
  assert.equal(live.lockHeld(), true)
  assert.equal(released, false)
  child.emit('exit', 0, null)
  assert.equal(live.events().includes('CoreStopped'), true)
  assert.equal(released, true)
  assert.equal(live.lockHeld(), false)
  hung.catch(() => {})
})

test('taskkill wait is bounded by the shared budget', async () => {
  const child = new EventEmitter()
  child.pid = 70
  const started = Date.now()
  const result = await life.killProcessTree(child, {
    platform: 'win32',
    timeoutMs: 40,
    spawn() { return new EventEmitter() },
  })
  assert.equal(result, false)
  assert.equal(Date.now() - started < 500, true)

  const killer = new EventEmitter()
  let killedKiller = false
  killer.kill = () => { killedKiller = true }
  const hung = new EventEmitter()
  hung.pid = 71
  const stopped = await life.killProcessTree(hung, {
    platform: 'win32',
    timeoutMs: 30,
    spawn() { return killer },
  })
  assert.equal(stopped, false)
  assert.equal(killedKiller, true)
})

test('shutdown grace and kill share one deadline', async () => {
  const child = new EventEmitter()
  child.pid = 81
  child.stdin = { end() {} }
  let killBudget = null
  const timeoutMs = 80
  const started = Date.now()
  const lc = life.createLifecycle({
    timeoutMs,
    getChild: () => child,
    killTree(_child, deps) {
      killBudget = deps.timeoutMs
      return new Promise((resolve) => setTimeout(() => resolve(false), deps.timeoutMs))
    },
  })
  lc.beginShutdown('quit')
  while (lc.state() === 'Draining' && Date.now() - started < 150) {
    await new Promise((resolve) => setTimeout(resolve, 5))
  }
  const elapsed = Date.now() - started
  assert.equal(lc.state(), 'ExitUnconfirmed')
  assert.equal(lc.lockHeld(), true)
  assert.equal(killBudget <= Math.floor(timeoutMs / 2) + 15, true)
  assert.equal(elapsed < timeoutMs * 2, true)
  assert.equal(elapsed >= Math.floor(timeoutMs / 2), true)
})

test('a restart waits until the previous child is reclaimed', async () => {
  const first = new EventEmitter()
  first.pid = 4242
  first.stdin = { end() {} }
  first.kill = () => { first.killed = true }
  let releaseReclaim
  const reclaimed = new Promise((resolve) => { releaseReclaim = resolve })
  let second = false
  const lc = life.createLifecycle({
    setTimer() { return 1 },
    clearTimer() {},
    reclaim(child) {
      child.kill('SIGKILL')
      return reclaimed.then(() => true)
    },
  })
  const pending = life.bootWithLimit(lc, async () => {
    if (!second && first.killed) {
      second = true
      return { child: fakeChild(2) }
    }
    if (second) return { child: fakeChild(3) }
    const err = new Error('boot')
    err.child = first
    throw err
  })
  await new Promise((resolve) => setTimeout(resolve, 30))
  assert.equal(second, false)
  assert.equal(first.killed, true)
  releaseReclaim()
  const core = await pending
  assert.equal(second, true)
  assert.equal(core.child.fake, true)
})

test('a false reclaim with no exit does not start the next generation', async () => {
  let launches = 0
  const child = new EventEmitter()
  child.pid = 5150
  child.stdin = { end() {} }
  const lc = life.createLifecycle({
    setTimer() { return 1 },
    clearTimer() {},
    reclaim() { return false },
  })
  await assert.rejects(() => life.bootWithLimit(lc, async () => {
    launches += 1
    const err = new Error('boot')
    err.child = child
    throw err
  }), /restart cancelled/)
  assert.equal(launches, 1)
  assert.equal(lc.state(), 'ExitUnconfirmed')
  assert.equal(lc.lockHeld(), true)
  assert.equal(lc.events().includes('CoreStopped'), false)
  assert.equal(lc.events().includes('release-lock'), false)
  assert.equal(lc.failureCount(), 0)
})

test('a cancelled launch reclaims on the shutdown deadline', async () => {
  let release
  const gate = new Promise((resolve) => { release = resolve })
  let seen = null
  const child = new EventEmitter()
  child.pid = 88
  child.stdin = { end() {} }
  const lc = life.createLifecycle({
    timeoutMs: 80,
    setTimer() { return 1 },
    clearTimer() {},
    reclaim(_child, deps) {
      seen = deps
      return true
    },
  })
  const pending = life.bootWithLimit(lc, async () => {
    await gate
    return { child }
  })
  await new Promise((resolve) => setTimeout(resolve, 10))
  lc.beginShutdown('quit')
  release()
  await assert.rejects(pending, /restart cancelled/)
  assert.equal(seen != null && seen.timeoutMs <= 80, true)
  assert.equal(seen.timeoutMs === 3000, false)
})

test('a delayed cancel on the failure path reclaims once inside the original deadline', async () => {
  const child = new EventEmitter()
  child.fake = true
  child.pid = 6161
  child.kill = (sig) => { child.killed = sig }
  let current = null
  let releaseWrite
  const writeGate = new Promise((resolve) => { releaseWrite = resolve })
  child.stdin = {
    end() {},
    write(_line, cb) {
      writeGate.then(() => {
        if (typeof cb === 'function') cb(new Error('stdin write failed'))
      })
    },
  }
  child.stdout = new PassThrough()
  let reclaimCalls = 0
  let seen = null
  let armed = null
  const reclaim = (target, deps) => {
    reclaimCalls += 1
    seen = { timeoutMs: deps && deps.timeoutMs, deadline: deps && deps.deadline, target }
    return true
  }
  const lc = life.createLifecycle({
    timeoutMs: 80,
    getChild: () => current,
    setTimer(fn) { armed = fn; return 1 },
    clearTimer() {},
    reclaim,
  })
  const started = Date.now()
  const pending = life.bootWithLimit(lc, () => startPinnedCore({
    bin: '/usr/bin/true',
    readyTimeoutMs: 50,
    shutdownBudget: () => lc.shutdownBudget(),
    reclaim,
    spawn() {
      current = child
      return child
    },
  }))
  await new Promise((resolve) => setTimeout(resolve, 15))
  lc.beginShutdown('quit')
  const budget = lc.shutdownBudget()
  releaseWrite()
  await assert.rejects(pending, /restart cancelled/)
  assert.equal(reclaimCalls, 1)
  assert.equal(seen.deadline, budget.deadline)
  assert.equal(typeof seen.timeoutMs, 'number')
  assert.equal(seen.timeoutMs <= 80, true)
  assert.equal(seen.timeoutMs <= budget.timeoutMs, true)
  assert.equal(seen.timeoutMs === 3000, false)
  assert.equal(seen.target, child)
  if (armed) await armed()
  assert.equal(reclaimCalls, 1)
  assert.equal(Date.now() - started < 1000, true)
})

test('a late exit after an unconfirmed failure releases the lock once', async () => {
  let launches = 0
  const child = new EventEmitter()
  child.pid = 5252
  child.stdin = { end() {} }
  const lc = life.createLifecycle({
    setTimer() { return 1 },
    clearTimer() {},
    reclaim() { return false },
  })
  await assert.rejects(() => life.bootWithLimit(lc, async () => {
    launches += 1
    const err = new Error('boot')
    err.child = child
    throw err
  }), /restart cancelled/)
  assert.equal(launches, 1)
  assert.equal(lc.state(), 'ExitUnconfirmed')
  assert.equal(lc.lockHeld(), true)
  assert.equal(lc.events().includes('release-lock'), false)
  assert.equal(lc.events().includes('CoreStopped'), false)
  child.emit('exit', 1, null)
  assert.equal(lc.state(), 'Exit')
  assert.equal(lc.lockHeld(), false)
  assert.equal(lc.events().filter((name) => name === 'release-lock').length, 1)
  assert.equal(lc.events().filter((name) => name === 'CoreStopped').length, 1)
  assert.equal(lc.events().filter((name) => name === 'Exit').length, 1)
  child.emit('exit', 1, null)
  lc.interceptQuit({ preventDefault() {} })
  assert.equal(launches, 1)
  assert.equal(lc.events().filter((name) => name === 'release-lock').length, 1)
  assert.equal(lc.failureCount(), 0)
})

test('an already observed exit at an unconfirmed failure finishes once', async () => {
  const child = new EventEmitter()
  child.pid = 5253
  child.exited = true
  child.exitCode = 0
  const lc = life.createLifecycle({
    setTimer() { return 1 },
    clearTimer() {},
  })
  lc.keepUnconfirmed(child)
  assert.equal(lc.state(), 'Exit')
  assert.equal(lc.lockHeld(), false)
  assert.equal(lc.events().includes('exit-unconfirmed'), true)
  assert.equal(lc.events().filter((name) => name === 'release-lock').length, 1)
  assert.equal(lc.events().filter((name) => name === 'CoreStopped').length, 1)
  assert.equal(lc.failureCount(), 0)
  lc.keepUnconfirmed(child)
  child.emit('exit', 0, null)
  assert.equal(lc.events().filter((name) => name === 'release-lock').length, 1)
  assert.equal(lc.interceptQuit({ preventDefault() {} }), false)
})

test('an exit on the handoff turn counts exactly one failure', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-r2-handoff-'))
  const issued = issueReady(dir)
  let launches = 0
  let first = null
  let failureCalls = 0
  const lc = life.createLifecycle({ setTimer() { return 1 }, clearTimer() {} })
  const origRecord = lc.recordStartFailure
  lc.recordStartFailure = () => {
    failureCalls += 1
    return origRecord()
  }
  const pending = life.superviseCore(lc, () => {
    launches += 1
    if (launches > 1) return new Promise(() => {})
    return startPinnedCore({
      bin: '/usr/bin/true',
      probeTimeoutMs: 1000,
      buildBootstrapFrame() {
        return {
          frame: {
            proto_ver: 'desktop-core.v1',
            client_pubkey_pem: issued.publicKeyPem,
            bootstrap_token: 'ab'.repeat(32),
            parent_pid: process.pid,
          },
          key: issued,
        }
      },
      spawn() {
        const child = fakeChild(90)
        first = child
        process.nextTick(() => child.stdout.end(JSON.stringify(issued.ready) + '\n'))
        return child
      },
      connect() {
        const sock = new PassThrough()
        sock.once = (event, fn) => { sock['on' + event] = fn; return sock }
        return sock
      },
      probeHealth() { return { statusCode: 200 } },
    }).then((core) => {
      core.child.emit('exit', 4, null)
      return core
    })
  }, async () => {})
  await new Promise((resolve) => setTimeout(resolve, 50))
  assert.equal(launches, 2)
  await new Promise((resolve) => setTimeout(resolve, 30))
  assert.equal(launches, 2)
  assert.equal(failureCalls, 1)
  assert.equal(lc.failureCount(), 1)
  assert.equal(lc.tripped(), false)
  assert.equal(first.killed, 'SIGKILL')
  pending.catch(() => {})
  for (const name of fs.readdirSync(dir)) fs.rmSync(path.join(dir, name))
  fs.rmdirSync(dir)
})

test('mouse and key gestures stay separate, and session-end is a window event', async () => {
  let now = 1000
  const gesture = createGestureBroker({ ttlMs: 1000, now: () => now })
  const sent = []
  const listeners = { win: {}, wc: {} }
  const win = {
    id: 1,
    on(event, fn) { listeners.win[event] = fn },
    webContents: {
      id: 7,
      on(event, fn) {
        listeners.wc[event] = listeners.wc[event] || []
        listeners.wc[event].push(fn)
      },
      send(_channel, token) { sent.push(token) },
    },
  }
  const host = require('../dist/main/bridge_host')
  host.bindGestureInputs(win, gesture)
  assert.equal(listeners.wc['before-mouse-event'].length, 1)
  assert.equal(listeners.wc['before-input-event'].length, 1)
  listeners.wc['before-mouse-event'][0](null, { type: 'mouseDown' })
  assert.equal(gesture.consume(sent.at(-1), { windowId: 7, action: 'shell.openExternal' }), true)
  assert.equal(gesture.consume(sent.at(-1), { windowId: 1, action: 'shell.openExternal' }), false)
  listeners.wc['before-input-event'][0](null, { type: 'keyDown', key: 'k' })
  assert.equal(gesture.consume(sent.at(-1), { windowId: 7, action: 'shell.openExternal' }), false)
  listeners.wc['before-mouse-event'][0](null, { type: 'mouseDown' })
  const fresh = sent.at(-1)
  listeners.win.blur()
  assert.equal(gesture.consume(fresh, { windowId: 7, action: 'shell.openExternal' }), false)
  listeners.wc['before-mouse-event'][0](null, { type: 'mouseDown' })
  const nav = sent.at(-1)
  listeners.wc['will-navigate'][0]()
  assert.equal(gesture.consume(nav, { windowId: 7, action: 'shell.openExternal' }), false)
  listeners.wc['before-mouse-event'][0](null, { type: 'mouseDown' })
  const later = sent.at(-1)
  now = 3000
  assert.equal(gesture.consume(later, { windowId: 7, action: 'shell.openExternal' }), false)
  listeners.wc['before-mouse-event'][0](null, { type: 'mouseDown' })
  const bridged = sent.at(-1)
  const frame = { url: 'app://tongtou/index.html', parent: null }
  const auditGesture = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-r2-gesture-')), 'audit.log')
  const deps = {
    auditFile: auditGesture,
    consumeGesture: (token, spec) => gesture.consume(token, spec),
    openExternal: async () => {},
    getVersion: () => '1.1.0',
    coreStatus: () => 'Running',
    windowAction() { return true },
    pickDirectory: async () => '',
  }
  const allowed = await dispatchBridge({
    senderFrame: frame,
    sender: { id: 7, mainFrame: frame },
  }, 'shell.openExternal', {
    url: 'https://github.com/docs',
    gestureToken: bridged,
  }, deps)
  assert.equal(allowed.ok, true)
  listeners.wc['before-mouse-event'][0](null, { type: 'mouseDown' })
  const foreignToken = sent.at(-1)
  const foreign = await dispatchBridge({
    senderFrame: frame,
    sender: { id: 1, mainFrame: frame },
  }, 'shell.openExternal', {
    url: 'https://github.com/docs',
    gestureToken: foreignToken,
  }, deps)
  assert.equal(foreign.ok, false)
  assert.equal(foreign.reason, 'no-gesture')
  fs.rmSync(auditGesture)
  fs.rmdirSync(path.dirname(auditGesture))

  const auditFile = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-slice0-audit-')), 'audit.log')
  const event = { senderFrame: frame, sender: { id: 7, mainFrame: frame } }
  const closed = await dispatchBridge(event, 'window.close', null, {
    auditFile,
    consumeGesture() { return false },
    openExternal: async () => {},
    getVersion: () => '1.1.0',
    coreStatus: () => 'Running',
    windowAction() { return false },
    pickDirectory: async () => '',
  })
  assert.deepEqual(closed, { ok: false, reason: 'unavailable' })
  const lines = fs.readFileSync(auditFile, 'utf8').trim().split('\n').map((line) => JSON.parse(line))
  assert.equal(lines.some((line) => line.phase === 'execution' && line.ok === false && line.reason === 'unavailable'), true)
  assert.equal(lines.some((line) => line.phase === 'execution' && line.ok === true), false)
  fs.rmSync(auditFile)
  fs.rmdirSync(path.dirname(auditFile))

  const calls = []
  const windowEvents = new EventEmitter()
  host.bindSessionEnd(windowEvents, { onSessionEnd() { calls.push('end') } })
  windowEvents.emit('session-end')
  assert.deepEqual(calls, ['end'])
  const mainSrc = fs.readFileSync(path.join(root, 'src', 'main', 'index.ts'), 'utf8')
  assert.equal(mainSrc.includes("app.on('session-end'"), false)
  assert.equal(mainSrc.includes('bindSessionEnd(win, life)'), true)
})

test('deb and AppImage wrappers differ, and AppArmor matches the deb entry', () => {
  const stage = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-r3-pack-'))
  const appDir = path.join(stage, 'app')
  fs.mkdirSync(appDir)
  fs.writeFileSync(path.join(appDir, 'tongtou-matrix'), 'ELF')
  fs.writeFileSync(path.join(appDir, 'tongtou-matrix.desktop'), 'Exec=tongtou-matrix %U\n')
  const installed = pack.installLinuxLaunchProbe(appDir, path.join(root, 'linux', 'AppRun'))
  const deb = fs.readFileSync(installed.execPath, 'utf8')
  const appRun = fs.readFileSync(installed.appRunDest, 'utf8')
  assert.equal(deb.includes('APPDIR'), false)
  assert.equal(deb.includes('dirname'), false)
  assert.equal(deb.includes('while [ -L "$SOURCE" ]'), true)
  assert.equal(deb.includes('readlink'), true)
  assert.equal(deb.includes('|| exit 1'), true)
  assert.equal(deb.includes('"$HERE/tongtou-matrix.real"'), true)
  assert.equal(appRun.includes('APPDIR'), true)
  assert.equal(appRun.includes('"$APPDIR/tongtou-matrix.real"'), true)
  assert.equal(deb.includes('--no-sandbox') || appRun.includes('--no-sandbox'), false)
  assert.equal(deb.includes('sysctl') || appRun.includes('sysctl'), false)
  assert.equal(fs.readFileSync(path.join(appDir, 'tongtou-matrix.desktop'), 'utf8').includes('Exec=tongtou-matrix %U'), true)
  const profile = fs.readFileSync(path.join(root, 'linux', 'tongtou-matrix-deb.apparmor'), 'utf8')
  assert.equal(profile.includes('profile tongtou-matrix-deb /opt/tongtou-matrix/tongtou-matrix'), true)
  assert.equal(profile.includes('/opt/tongtou-matrix/tongtou-matrix rix,'), true)
  assert.equal(profile.includes('/opt/tongtou-matrix/tongtou-matrix.real rix,'), true)
  assert.equal(profile.includes('/opt/tongtou-matrix/resources/tongtou mrix,'), true)
  assert.equal(profile.includes(' mr,'), false)
  assert.equal(profile.includes('EVIDENCE_GAP'), true)
  assert.equal(profile.includes('/bin/readlink rix,'), true)
  assert.equal(profile.includes('/usr/bin/readlink rix,'), true)
  assert.equal(profile.includes('dirname'), false)
  for (const name of fs.readdirSync(appDir)) fs.rmSync(path.join(appDir, name))
  fs.rmdirSync(appDir)
  fs.rmdirSync(stage)
})

test('a deb symlink entry executes the real program under the install directory', () => {
  const stage = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-slice0-link-'))
  const install = path.join(stage, 'opt', 'tongtou-matrix')
  const linkDir = path.join(stage, 'bin')
  fs.mkdirSync(install, { recursive: true })
  fs.mkdirSync(linkDir)
  const wrapper = path.join(install, 'tongtou-matrix')
  const real = path.join(install, 'tongtou-matrix.real')
  fs.copyFileSync(path.join(root, 'linux', 'deb-exec.sh'), wrapper)
  fs.chmodSync(wrapper, 0o755)
  fs.writeFileSync(real, '#!/bin/sh\necho REAL:$0\n', { mode: 0o755 })
  const link = path.join(linkDir, 'tongtou-matrix')
  fs.symlinkSync(wrapper, link)
  const out = execFileSync(link, [], {
    encoding: 'utf8',
    env: { PATH: '/usr/bin:/bin:/usr/sbin:/sbin' },
  })
  assert.equal(out.trim(), 'REAL:' + real)
  assert.equal(out.includes(path.join(linkDir, 'tongtou-matrix.real')), false)
  const plain = execFileSync('tongtou-matrix', [], {
    cwd: install,
    encoding: 'utf8',
    env: { PATH: install + ':/usr/bin:/bin:/usr/sbin:/sbin' },
  })
  assert.equal(plain.trim(), 'REAL:' + real)
  const stubBin = path.join(stage, 'stub-bin')
  fs.mkdirSync(stubBin)
  fs.writeFileSync(path.join(stubBin, 'readlink'), '#!/bin/sh\necho no-such-dir/x\n', { mode: 0o755 })
  let failed = null
  try {
    execFileSync(link, [], {
      encoding: 'utf8',
      env: { PATH: stubBin + ':/usr/bin:/bin' },
    })
  } catch (err) {
    failed = err
  }
  assert.equal(failed && failed.status, 1)
  fs.rmSync(path.join(stubBin, 'readlink'))
  fs.rmdirSync(stubBin)
  fs.rmSync(link)
  fs.rmSync(wrapper)
  fs.rmSync(real)
  fs.rmdirSync(linkDir)
  fs.rmdirSync(install)
  fs.rmdirSync(path.join(stage, 'opt'))
  fs.rmdirSync(stage)
})

test('windows PATH candidates are the system dirs plus explicit dirs, never the inherited PATH', async () => {
  const inherited = 'C:\\Users\\evil\\bin;D:\\temp'
  const input = {
    SystemRoot: 'D:\\Win',
    ProgramFiles: 'D:\\PF',
    PATH: inherited,
    HOME: 'C:\\Users\\me',
  }
  assert.deepEqual(env.windowsPathCandidates(input, ['D:\\Approved']), [
    'D:\\Win\\System32',
    'D:\\Win',
    'D:\\PF\\Git\\cmd',
    'D:\\PF\\Git\\usr\\bin',
    'D:\\Approved',
  ])
  assert.deepEqual(env.windowsPathCandidates({ systemroot: 'E:\\Windows', programfiles: 'E:\\Programs' }, []), [
    'E:\\Windows\\System32',
    'E:\\Windows',
    'E:\\Programs\\Git\\cmd',
    'E:\\Programs\\Git\\usr\\bin',
  ])
  assert.deepEqual(env.windowsPathCandidates({}, []), [
    'C:\\Windows\\System32',
    'C:\\Windows',
    'C:\\Program Files\\Git\\cmd',
    'C:\\Program Files\\Git\\usr\\bin',
  ])
  const out = await env.sanitizeEnv(input, 'windows', ['D:\\Approved'])
  const rendered = String(out.PATH || '')
  assert.equal(rendered.includes('evil'), false)
  assert.equal(rendered.includes('D:\\temp'), false)
  assert.equal(rendered.includes(inherited), false)
  assert.equal(out.HOME, 'C:\\Users\\me')
})
