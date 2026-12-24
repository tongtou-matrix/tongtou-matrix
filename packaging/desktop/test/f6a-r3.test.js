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
const life = require('../src/lifecycle')
const env = require('../src/env_sanitize')
const bridge = require('../src/bridge_policy')
const { startPinnedCore } = require('../src/core_launch')
const { forwardAppRequest } = require('../src/app_forward')
const { dispatchBridge, createGestureBroker } = require('../src/bridge_host')
const pack = require('../scripts/pack-linux')
const mtls = require('../src/mtls_client')

function fakeChild(pid) {
  const child = new EventEmitter()
  child.pid = pid
  child.killed = null
  child.stdin = new PassThrough()
  child.stdout = new PassThrough()
  child.stderr = new PassThrough()
  child.kill = function kill(sig) { this.killed = sig }
  return child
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

  const realBin = path.join(os.tmpdir(), 'tongtou-f6a-r3-missing-' + process.pid)
  let realErr = null
  await assert.rejects(() => startPinnedCore({
    bin: realBin,
    readyTimeoutMs: 1000,
    spawn(bin, args, opts) {
      const child = spawn(bin, args, opts)
      child.once('error', (err) => { realErr = err })
      return child
    },
  }))
  await new Promise((resolve) => setImmediate(resolve))
  assert.equal(realErr && realErr.code, 'ENOENT')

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
  assert.equal(lc.state(), 'Draining')
  const main = fs.readFileSync(path.join(root, 'src', 'main.js'), 'utf8')
  assert.equal(main.includes("await win.loadURL('app://tongtou/')"), true)
  assert.equal(main.includes('consumeGesture'), true)
  assert.equal(main.includes('before-input-event'), true)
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
  const event = { senderFrame: frame, sender: { mainFrame: frame } }
  const gesture = createGestureBroker()
  const opened = []
  const deps = {
    auditFile,
    consumeGesture: (token) => gesture.consume(token),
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
    gestureToken: gesture.issue(),
  }, deps)
  assert.equal(port.reason, 'origin')
  const forged = await dispatchBridge(event, 'shell.openExternal', {
    url: 'https://github.com/docs',
    userGesture: true,
  }, deps)
  assert.equal(forged.reason, 'command')
  assert.deepEqual(opened, [])
  const token = gesture.issue()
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
    gestureToken: gesture.issue(),
  }, deps)
  assert.equal(failed.reason, 'execution-failed')
  const lines = fs.readFileSync(auditFile, 'utf8').trim().split('\n').map((line) => JSON.parse(line))
  const updates = lines.filter((line) => line.command === 'update.check' || line.command === 'update.apply')
  assert.equal(updates.some((line) => line.phase === 'admit' && line.ok === true), true)
  assert.equal(updates.some((line) => line.phase === 'execution' && line.ok === false && line.reason === 'unavailable'), true)
  assert.equal(lines.some((line) => line.phase === 'execution' && line.reason === 'execution-failed'), true)
  assert.equal(lines.some((line) => line.accepted === true), false)
  const preload = fs.readFileSync(path.join(root, 'src', 'preload.js'), 'utf8')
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
  assert.equal(deb.includes('dirname'), true)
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
  for (const name of fs.readdirSync(appDir)) fs.rmSync(path.join(appDir, name))
  fs.rmdirSync(appDir)
  fs.rmdirSync(stage)
})

test('windows PATH candidates are the system dirs plus explicit dirs, never the inherited PATH', () => {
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
  const out = env.sanitizeEnv(input, 'windows', ['D:\\Approved'])
  const rendered = String(out.PATH || '')
  assert.equal(rendered.includes('evil'), false)
  assert.equal(rendered.includes('D:\\temp'), false)
  assert.equal(rendered.includes(inherited), false)
  assert.equal(out.HOME, 'C:\\Users\\me')
})
