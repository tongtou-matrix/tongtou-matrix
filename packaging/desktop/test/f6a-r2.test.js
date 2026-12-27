'use strict'

const assert = require('assert')
const crypto = require('crypto')
const { EventEmitter } = require('events')
const fs = require('fs')
const http = require('http')
const os = require('os')
const path = require('path')
const { PassThrough } = require('stream')
const { execFileSync } = require('child_process')
const test = require('node:test')

const root = path.join(__dirname, '..')
const mtls = require('../dist/main/mtls_client')
const life = require('../dist/main/lifecycle')
const { startPinnedCore } = require('../dist/main/core_launch')
const { forwardAppRequest } = require('../dist/main/app_forward')
const { dispatchBridge, createGestureBroker } = require('../dist/main/bridge_host')
const fuses = require('../scripts/apply-fuses')
const pack = require('../scripts/pack-linux')
const afterPack = require('../scripts/after-pack')

function readyBase(extra) {
  return Object.assign({
    status: 'READY',
    proto_ver: 'desktop-core.v1',
    transport: 'uds',
    endpoint: '/tmp/tongtou.sock',
    server_name: 'tongtou-core.internal',
    root_ca_cert_pem: 'ca',
    root_ca_spki_sha256: 'ab',
    server_cert_pem: 'srv',
    server_cert_fingerprint: 'cd',
    signed_client_cert_pem: 'cli',
  }, extra)
}

function fakeFuseApi(wire) {
  const order = []
  return {
    order,
    FuseVersion: { V1: '1' },
    FuseV1Options: {
      RunAsNode: 0,
      EnableCookieEncryption: 1,
      EnableNodeOptionsEnvironmentVariable: 2,
      EnableNodeCliInspectArguments: 3,
      EnableEmbeddedAsarIntegrityValidation: 4,
      OnlyLoadAppFromAsar: 5,
      LoadBrowserProcessSpecificV8Snapshot: 6,
      GrantFileProtocolExtraPrivileges: 7,
    },
    async flipFuses() { order.push('flip') },
    async getCurrentFuseWire() { order.push('read'); return wire },
  }
}

function goodWire() {
  const wire = {}
  const api = fakeFuseApi({}).FuseV1Options
  for (const [name, want] of Object.entries(fuses.REQUIRED)) {
    wire[api[name]] = want === 'on' ? fuses.FUSE_ON : fuses.FUSE_OFF
  }
  return wire
}

test('ready frame requires a non-empty absolute uds endpoint within 100 bytes', () => {
  assert.equal(mtls.parseReadyFrame(JSON.stringify(readyBase())).endpoint, '/tmp/tongtou.sock')
  assert.throws(() => mtls.parseReadyFrame(JSON.stringify(readyBase({ endpoint: '' }))))
  assert.throws(() => mtls.parseReadyFrame(JSON.stringify(readyBase({ endpoint: 'relative.sock' }))))
  assert.throws(() => mtls.parseReadyFrame(JSON.stringify(readyBase({ endpoint: '/' + 'a'.repeat(100) }))))
  const exact = '/' + 'a'.repeat(99)
  assert.equal(Buffer.byteLength(exact), 100)
  assert.equal(mtls.parseReadyFrame(JSON.stringify(readyBase({ endpoint: exact }))).endpoint, exact)
})

test('pinned agent delivers one socket only after secureConnect and the http write follows', async () => {
  const expected = Buffer.from('server-der-order')
  const fingerprint = mtls.sha256Hex(expected)
  const order = []
  const sock = new PassThrough()
  for (const name of ['setTimeout', 'setNoDelay', 'setKeepAlive', 'ref', 'unref']) sock[name] = () => sock
  sock.destroy = () => sock
  sock.getPeerCertificate = () => ({ raw: expected })
  sock.isSessionReused = () => false
  sock.connecting = false
  const origWrite = sock.write.bind(sock)
  sock.write = (chunk, enc, cb) => {
    order.push('write')
    return origWrite(chunk, enc, cb)
  }
  const agent = mtls.createPinnedAgent({
    socketPath: '/tmp/tongtou.sock',
    expectedServerCertDer: expected,
    serverCertFingerprint: fingerprint,
    connect() { order.push('connect'); return sock },
  })
  const inner = agent.createConnection
  agent.createConnection = function createConnection(opts, cb) {
    const ret = inner.call(this, opts, (err, delivered) => {
      order.push('callback')
      cb(err, delivered)
    })
    order.push('return:' + ret)
    return ret
  }
  const req = http.request({ agent, host: 'tongtou-core.internal', path: '/index.html', method: 'GET' })
  req.on('error', () => {})
  req.end()
  assert.equal(order.includes('callback'), false)
  sock.emit('secureConnect')
  await new Promise((resolve) => setImmediate(resolve))
  assert.equal(order[0], 'connect')
  assert.equal(order.includes('return:undefined'), true)
  assert.ok(order.indexOf('callback') < order.indexOf('write'))
  sock.destroy()
})

test('spawn receives the scrubbed env, one key, and a killed child when ready is bad', async () => {
  let seen = null
  const child = {
    fake: true,
    pid: 11,
    killed: null,
    stdin: new PassThrough(),
    stdout: new PassThrough(),
    stderr: new PassThrough(),
    kill(sig) { this.killed = sig },
  }
  await assert.rejects(() => startPinnedCore({
    bin: '/usr/bin/true',
    args: ['desktop-core'],
    env: {
      HOME: '/tmp/home',
      PATH: '/tmp/untrusted-f6a',
      DYLD_INSERT_LIBRARIES: '/tmp/evil.dylib',
      NODE_OPTIONS: '--inspect',
      SECRET_TOKEN: 'nope',
    },
    spawn(_bin, args, opts) {
      seen = { args, env: opts.env, detached: opts.detached }
      process.nextTick(() => child.stdout.end())
      return child
    },
  }))
  assert.deepEqual(seen.args, ['desktop-core'])
  assert.equal(seen.detached, process.platform !== 'win32')
  assert.equal(seen.env.HOME, '/tmp/home')
  assert.equal(Object.prototype.hasOwnProperty.call(seen.env, 'DYLD_INSERT_LIBRARIES'), false)
  assert.equal(Object.prototype.hasOwnProperty.call(seen.env, 'NODE_OPTIONS'), false)
  assert.equal(Object.prototype.hasOwnProperty.call(seen.env, 'SECRET_TOKEN'), false)
  assert.equal(seen.env.NO_PROXY, '127.0.0.1,localhost,.internal')
  assert.equal(seen.env.no_proxy, seen.env.NO_PROXY)
  assert.equal(seen.env.PATH.includes('/tmp/untrusted-f6a'), false)
  assert.equal(child.killed, 'SIGKILL')
})

test('launch pins the same key and endpoint, and stops a mismatched chain', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-r2-'))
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
  const root = new crypto.X509Certificate(fs.readFileSync(path.join(dir, 'ca.crt')))
  const server = new crypto.X509Certificate(fs.readFileSync(path.join(dir, 'server.crt')))
  const ready = readyBase({
    endpoint: '/tmp/f6a-r2.sock',
    root_ca_cert_pem: fs.readFileSync(path.join(dir, 'ca.crt'), 'utf8'),
    root_ca_spki_sha256: mtls.sha256Hex(root.publicKey.export({ type: 'spki', format: 'der' })),
    server_cert_pem: fs.readFileSync(path.join(dir, 'server.crt'), 'utf8'),
    server_cert_fingerprint: mtls.sha256Hex(server.raw),
    signed_client_cert_pem: fs.readFileSync(path.join(dir, 'client.crt'), 'utf8'),
  })
  let written = ''
  let connectPath = ''
  const child = {
    fake: true,
    pid: 12,
    killed: null,
    stdin: new PassThrough(),
    stdout: new PassThrough(),
    stderr: new PassThrough(),
    kill(sig) { this.killed = sig },
  }
  child.stdin.on('data', (chunk) => { written += chunk.toString('utf8') })
  const started = await startPinnedCore({
    bin: '/usr/bin/true',
    buildBootstrapFrame() {
      return {
        frame: {
          proto_ver: 'desktop-core.v1',
          client_pubkey_pem: publicKeyPem,
          bootstrap_token: 'ab'.repeat(32),
          parent_pid: process.pid,
        },
        key: { publicKey, privateKey, publicKeyPem, privateKeyPem },
      }
    },
    spawn() {
      process.nextTick(() => child.stdout.end(JSON.stringify(ready) + '\n'))
      return child
    },
    connect(opts) {
      connectPath = opts.path
      const sock = new PassThrough()
      sock.once = (event, fn) => { sock['on' + event] = fn; return sock }
      return sock
    },
    probeHealth(info) {
      assert.equal(info.path, '/api/v1/health')
      assert.equal(info.hostname, 'tongtou-core.internal')
      assert.equal(typeof info.agent.createConnection, 'function')
      return { statusCode: 200 }
    },
  })
  const frame = JSON.parse(written)
  assert.equal(frame.client_pubkey_pem, publicKeyPem)
  assert.equal(started.ready.endpoint, '/tmp/f6a-r2.sock')
  const returned = started.agent.createConnection({}, () => {})
  assert.equal(returned, undefined)
  assert.equal(connectPath, '/tmp/f6a-r2.sock')
  const bad = Object.assign({}, child, { killed: null, reclaimed: false, stdout: new PassThrough() })
  await assert.rejects(() => startPinnedCore({
    bin: '/usr/bin/true',
    buildBootstrapFrame() {
      const other = crypto.generateKeyPairSync('ec', { namedCurve: 'prime256v1' })
      return {
        frame: {
          proto_ver: 'desktop-core.v1',
          client_pubkey_pem: other.publicKey.export({ type: 'spki', format: 'pem' }),
          bootstrap_token: 'cd'.repeat(32),
          parent_pid: process.pid,
        },
        key: {
          publicKey: other.publicKey,
          privateKey: other.privateKey,
          publicKeyPem: other.publicKey.export({ type: 'spki', format: 'pem' }),
          privateKeyPem: other.privateKey.export({ type: 'pkcs8', format: 'pem' }),
        },
      }
    },
    spawn() {
      process.nextTick(() => bad.stdout.end(JSON.stringify(ready) + '\n'))
      return bad
    },
  }))
  assert.equal(bad.killed, 'SIGKILL')
  for (const name of fs.readdirSync(dir)) fs.rmSync(path.join(dir, name))
  fs.rmdirSync(dir)
})

test('five start failures trip, and a real lock releases only after core stop', async () => {
  const kids = []
  const gate = life.createLifecycle()
  await assert.rejects(
    () => life.bootWithLimit(gate, async () => {
      const child = { fake: true, pid: 4, killed: null, kill(sig) { this.killed = sig }, stdin: { end() {} } }
      kids.push(child)
      const err = new Error('boot')
      err.child = child
      throw err
    }),
    (err) => err.message === life.TRIP_MESSAGE,
  )
  assert.equal(kids.length, 5)
  assert.equal(kids.every((child) => child.killed === 'SIGKILL'), true)

  const calls = []
  let exitHandler = null
  const child = {
    stdin: { end() { calls.push('stdin-end') } },
    once(_event, fn) { exitHandler = fn },
  }
  const app = {
    requestSingleInstanceLock() { calls.push('lock'); return true },
    releaseSingleInstanceLock() { calls.push('release') },
    exit(code) { calls.push('exit:' + code) },
  }
  const running = life.createLifecycle({
    app,
    getChild: () => child,
    relaunch(argv) { calls.push('relaunch:' + argv.join(',')) },
    setTimer() { return 1 },
    clearTimer() {},
  })
  assert.equal(running.acquireSingleInstanceLock(), true)
  running.secondInstance(['--focus'])
  const event = { preventDefault() { calls.push('prevent') } }
  assert.equal(running.interceptQuit(event), true)
  assert.equal(calls.includes('prevent'), true)
  assert.equal(calls.includes('stdin-end'), true)
  assert.equal(running.lockHeld(), true)
  exitHandler()
  assert.equal(running.state(), 'Exit')
  assert.equal(running.lockHeld(), false)
  assert.ok(calls.indexOf('release') < calls.indexOf('exit:0'))
  assert.equal(calls.includes('relaunch:--focus'), true)

  const exits = []
  let launches = 0
  const supervised = life.createLifecycle({
    setTimer() { return 1 },
    clearTimer() {},
    getChild: () => ({ stdin: { end() {} }, once() {} }),
  })
  await life.superviseCore(supervised, async () => {
    launches += 1
    let onExit = () => {}
    const started = {
      fake: true,
      pid: 8,
      stdin: { end() {} },
      kill() {},
      once(_event, fn) { onExit = fn },
    }
    exits.push(() => onExit())
    return { child: started }
  }, () => {})
  for (let i = 0; i < 5; i += 1) {
    exits[i]()
    await new Promise((resolve) => setImmediate(resolve))
  }
  assert.equal(launches, 5)
  assert.equal(supervised.tripped(), true)
  assert.equal(supervised.state(), 'Draining')
})

test('app forward streams the index body and cancels the upstream request', async () => {
  const calls = []
  const html = await forwardAppRequest({
    url: 'app://tongtou/',
    method: 'GET',
    headers: { Accept: 'text/html' },
  }, {}, (opts, cb) => {
    const req = new PassThrough()
    const res = new PassThrough()
    calls.push(opts)
    process.nextTick(() => {
      cb(Object.assign(res, { statusCode: 200, headers: { 'content-type': 'text/html; charset=utf-8' } }))
      res.end('<main>tongtou</main>')
    })
    return req
  })
  assert.equal(html.status, 200)
  assert.equal(await html.text(), '<main>tongtou</main>')
  assert.equal(calls[0].path, '/')
  const denied = await forwardAppRequest({ url: 'app://tongtou/secret', method: 'GET' }, {}, () => {
    throw new Error('forwarded')
  })
  assert.equal(denied.status, 403)
  const controller = new AbortController()
  let destroyed = null
  const pending = forwardAppRequest({
    url: 'app://tongtou/events/stream?count=3',
    method: 'GET',
    headers: new Headers({ 'Last-Event-ID': '10' }),
    signal: controller.signal,
  }, {}, (opts, _cb) => {
    calls.push(opts)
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
  assert.equal(calls[1].headers['last-event-id'], '10')
  assert.equal(calls[1].path, '/events/stream?count=3')
})

test('bridge writes an audit line and checks origin, frame, and openExternal', async () => {
  const auditFile = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-audit-')), 'audit.log')
  const frame = { url: 'app://tongtou/index.html', parent: null }
  const event = { senderFrame: frame, sender: { id: 1, mainFrame: frame } }
  const opened = []
  const gesture = createGestureBroker()
  const deps = {
    auditFile,
    consumeGesture: (token, spec) => gesture.consume(token, spec),
    openExternal: async (url) => { opened.push(url) },
    getVersion: () => '1.1.0',
    coreStatus: () => 'Running',
    windowAction() {},
    pickDirectory: async () => '',
  }
  const denied = await dispatchBridge({ senderFrame: { url: 'https://evil.example/', parent: null }, sender: {} }, 'shell.openExternal', {
    url: 'https://github.com/docs',
    userGesture: true,
  }, deps)
  assert.equal(denied.reason, 'origin')
  const childFrame = { url: 'app://tongtou/index.html', parent: {} }
  const sub = await dispatchBridge({ senderFrame: childFrame, sender: { mainFrame: frame } }, 'app.getVersion', null, deps)
  assert.equal(sub.reason, 'origin')
  const noGesture = await dispatchBridge(event, 'shell.openExternal', {
    url: 'https://github.com/docs',
    gestureToken: 'forged',
  }, deps)
  assert.equal(noGesture.reason, 'no-gesture')
  const openedResult = await dispatchBridge(event, 'shell.openExternal', {
    url: 'https://github.com/docs',
    gestureToken: gesture.issue({ windowId: 1, action: 'shell.openExternal' }),
  }, deps)
  assert.equal(openedResult.ok, true)
  assert.deepEqual(opened, ['https://github.com/docs'])
  const lines = fs.readFileSync(auditFile, 'utf8').trim().split('\n').map((line) => JSON.parse(line))
  assert.equal(lines.some((line) => line.reason === 'origin'), true)
  assert.equal(lines.some((line) => line.reason === 'no-gesture'), true)
  assert.equal(lines.some((line) => line.ok === true && line.host === 'github.com'), true)
  fs.rmSync(auditFile)
  fs.rmdirSync(path.dirname(auditFile))
})

test('fuse readback blocks a pack, and linux staging wires AppRun plus the go binary', async () => {
  const dirs = []
  try {
  const binaryDir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-fuse-'))
  dirs.push(binaryDir)
  const binary = path.join(binaryDir, 'electron')
  fs.writeFileSync(binary, 'dL7pKGdnNz796PbbjQWNKmHXBZaB9tsX\x01\x0801001100')
  const api = fakeFuseApi(goodWire())
  const flipped = await fuses.applyFuses(binary, path.join(root, 'fuses.json'), { api })
  assert.deepEqual(api.order, ['flip', 'read'])
  assert.equal(flipped.fuses.RunAsNode, 'off')
  assert.equal(flipped.fuses.LoadBrowserProcessSpecificV8Snapshot, 'off')
  const bad = goodWire()
  bad[0] = fuses.FUSE_ON
  await assert.rejects(
    () => fuses.applyFuses(binary, path.join(root, 'fuses.json'), { api: fakeFuseApi(bad) }),
    /fuse readback mismatch: RunAsNode/,
  )
  const missing = JSON.parse(fs.readFileSync(path.join(root, 'fuses.json'), 'utf8'))
  delete missing.LoadBrowserProcessSpecificV8Snapshot
  const missingDir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-r2-fuse-'))
  dirs.push(missingDir)
  const missingFile = path.join(missingDir, 'fuses.json')
  fs.writeFileSync(missingFile, JSON.stringify(missing))
  assert.throws(() => fuses.loadFuses(missingFile), /LoadBrowserProcessSpecificV8Snapshot/)
  const reversed = JSON.parse(fs.readFileSync(path.join(root, 'fuses.json'), 'utf8'))
  reversed.LoadBrowserProcessSpecificV8Snapshot = 'on'
  const reversedDir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-r2-fuse-'))
  dirs.push(reversedDir)
  const reversedFile = path.join(reversedDir, 'fuses.json')
  fs.writeFileSync(reversedFile, JSON.stringify(reversed))
  assert.throws(() => fuses.loadFuses(reversedFile), /must be off/)
  const snapOn = goodWire()
  snapOn[6] = 0x31
  await assert.rejects(
    () => fuses.applyFuses(binary, path.join(root, 'fuses.json'), { api: fakeFuseApi(snapOn) }),
    /fuse readback mismatch: LoadBrowserProcessSpecificV8Snapshot/,
  )
  await assert.rejects(() => fuses.applyFuses(binary, undefined, {
    load() { throw new Error('injected missing @electron/fuses') },
  }), /refuse to pack/)

  const product = 'Tongtou Matrix'
  const out = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-pack-'))
  dirs.push(out)
  const macBin = path.join(out, product + '.app', 'Contents', 'MacOS', product)
  fs.mkdirSync(path.dirname(macBin), { recursive: true })
  fs.writeFileSync(macBin, 'elf')
  await assert.rejects(() => afterPack({
    appOutDir: out,
    electronPlatformName: 'darwin',
    packager: { appInfo: { productFilename: product }, executableName: 'tongtou-matrix' },
  }, {
    load() { throw new Error('injected missing @electron/fuses') },
  }), /refuse to pack/)

  const stage = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-stage-'))
  dirs.push(stage)
  const source = path.join(stage, 'source')
  const dest = path.join(stage, 'tongtou')
  fs.writeFileSync(source, 'go-bin')
  pack.stageTongtouBinary(source, dest)
  assert.equal(fs.readFileSync(dest, 'utf8'), 'go-bin')
  assert.equal(fs.statSync(dest).mode & 0o111, 0o111)
  const appDir = path.join(stage, 'app')
  fs.mkdirSync(appDir)
  fs.writeFileSync(path.join(appDir, 'tongtou-matrix'), 'ELF')
  fs.writeFileSync(path.join(appDir, 'tongtou-matrix.desktop'), 'Exec=tongtou-matrix %U\n')
  const installed = pack.installLinuxLaunchProbe(appDir, path.join(root, 'linux', 'AppRun'))
  const launcher = fs.readFileSync(installed.execPath, 'utf8')
  assert.equal(fs.readFileSync(installed.realPath, 'utf8'), 'ELF')
  assert.equal(launcher.includes('unshare -Ur true'), true)
  assert.equal(launcher.includes('tongtou-matrix.real'), true)
  assert.equal(launcher.includes('--no-sandbox'), false)
  assert.equal(launcher.includes('APPDIR'), false)
  assert.equal(fs.readFileSync(path.join(appDir, 'AppRun'), 'utf8').includes('"$APPDIR/tongtou-matrix.real"'), true)
  assert.equal(fs.readFileSync(path.join(appDir, 'tongtou-matrix.desktop'), 'utf8').includes('Exec=tongtou-matrix %U'), true)
  const postinst = fs.readFileSync(path.join(root, 'linux', 'deb-postinst'), 'utf8')
  const builder = fs.readFileSync(path.join(root, 'electron-builder.yml'), 'utf8')
  assert.equal(postinst.includes('/opt/tongtou-matrix'), true)
  assert.equal(postinst.includes('/etc/apparmor.d/tongtou-matrix'), true)
  assert.equal(postinst.includes('apparmor_parser -r'), true)
  assert.equal(builder.includes('extraResources:'), true)
  assert.equal(builder.includes('staging/tongtou'), true)
  assert.equal(builder.includes('staging/tongtou.exe'), true)
  assert.equal(builder.split('\n').some((line) => line.startsWith('extraResources:')), false)
  assert.equal(builder.includes('!scripts/**'), true)
  assert.equal(builder.includes('afterPack: scripts/after-pack.js'), true)
  assert.equal(builder.includes('afterInstall: linux/deb-postinst'), true)
  const main = fs.readFileSync(path.join(root, 'src', 'main', 'index.ts'), 'utf8')
  const proxyAt = main.indexOf('await session.defaultSession.setProxy({ mode: \'direct\' })')
  const handleAt = main.indexOf('protocol.handle(\'app\'')
  assert.ok(proxyAt >= 0 && handleAt > proxyAt)
  assert.equal(main.includes('forwardAppRequest'), true)
  assert.equal(main.includes('ipcMain.handle(\'tongtou:bridge\''), true)
  assert.equal(main.includes('superviseCore'), true)
  assert.equal(main.includes('acquireSingleInstanceLock'), true)
  assert.equal(main.includes('interceptQuit'), true)
  assert.equal(fs.readFileSync(path.join(root, 'src', 'main', 'lifecycle.ts'), 'utf8').includes('releaseSingleInstanceLock'), true)
  } finally {
    for (const dir of dirs) fs.rmSync(dir, { recursive: true, force: true })
  }
})

test('a real EventEmitter child restarts once after exit and does not restart after shutdown', async () => {
  const children = []
  let launches = 0
  const supervised = life.createLifecycle({
    timeoutMs: 40,
    getChild: () => children[children.length - 1] || null,
    app: {
      requestSingleInstanceLock() { return true },
      releaseSingleInstanceLock() {},
      exit() {},
    },
  })
  const launch = async () => {
    launches += 1
    const child = new EventEmitter()
    child.fake = true
    child.pid = 80 + launches
    child.stdin = { end() {} }
    child.kill = () => {}
    children.push(child)
    return { child }
  }
  await life.superviseCore(supervised, launch, async () => {})
  assert.equal(launches, 1)
  assert.equal(supervised.state(), 'Running')
  children[0].emit('exit', 1, null)
  await new Promise((resolve) => setImmediate(resolve))
  await new Promise((resolve) => setImmediate(resolve))
  assert.equal(launches, 2)
  assert.equal(supervised.state(), 'Running')
  supervised.beginShutdown('quit')
  children[1].emit('exit', 0, null)
  await new Promise((resolve) => setImmediate(resolve))
  assert.equal(launches, 2)
  assert.equal(supervised.state(), 'Exit')
})

test('a missing env falls back to process.env and a ready frame keeps extra fields', async () => {
  const parsed = mtls.parseReadyFrame(JSON.stringify(readyBase({ session_id: 'keep-me', attempt: 2 })))
  assert.equal(parsed.session_id, 'keep-me')
  assert.equal(parsed.attempt, 2)
  assert.equal(parsed.status, 'READY')
  assert.equal(parsed.endpoint, '/tmp/tongtou.sock')
  const previous = process.env.HOME
  process.env.HOME = '/tmp/f6a-default-home'
  const seen = []
  const child = {
    fake: true,
    pid: 21,
    stdin: new PassThrough(),
    stdout: new PassThrough(),
    stderr: new PassThrough(),
    kill() {},
  }
  const spawn = (_bin, _args, opts) => {
    seen.push(opts.env)
    process.nextTick(() => child.stdout.end())
    return child
  }
  try {
    await assert.rejects(() => startPinnedCore({ bin: '/usr/bin/true', env: null, spawn }))
    await assert.rejects(() => startPinnedCore({ bin: '/usr/bin/true', spawn }))
    await assert.rejects(() => startPinnedCore({ bin: '/usr/bin/true', env: {}, spawn }))
  } finally {
    if (previous === undefined) delete process.env.HOME
    else process.env.HOME = previous
  }
  assert.equal(seen[0].HOME, '/tmp/f6a-default-home')
  assert.equal(seen[1].HOME, '/tmp/f6a-default-home')
  assert.equal(Object.prototype.hasOwnProperty.call(seen[2], 'HOME'), false)
})

test('directory and openExternal execution failures return one audited execution-failed', async () => {
  const frame = { url: 'app://tongtou/index.html', parent: null }
  const event = { senderFrame: frame, sender: { id: 1, mainFrame: frame } }
  const base = () => ({
    getVersion: () => '1.1.0',
    coreStatus: () => 'Running',
    windowAction() { return true },
    pickDirectory: async () => '',
    openExternal: async () => {},
  })
  async function once(mutate, command, payload, prepare) {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-audit-'))
    const auditFile = path.join(dir, 'audit.log')
    const gesture = createGestureBroker()
    const deps = Object.assign(base(), mutate, {
      auditFile,
      consumeGesture: (token, spec) => gesture.consume(token, spec),
    })
    const body = prepare ? prepare(gesture) : payload
    const result = await dispatchBridge(event, command, body, deps)
    const text = fs.existsSync(auditFile) ? fs.readFileSync(auditFile, 'utf8').trim() : ''
    const lines = text ? text.split('\n').map((line) => JSON.parse(line)) : []
    fs.rmSync(dir, { recursive: true, force: true })
    const failed = lines.filter((line) => line.reason === 'execution-failed' && line.phase === 'execution')
    assert.equal(result.ok, false)
    assert.equal(result.reason, 'execution-failed')
    assert.equal(failed.length, 1)
  }
  await once({ pickDirectory() { throw new Error('sync dir') } }, 'dialog.pickDirectory', null)
  await once({ pickDirectory: async () => { throw new Error('async dir') } }, 'dialog.pickDirectory', undefined)
  await once({ openExternal() { throw new Error('sync open') } }, 'shell.openExternal', null, (gesture) => ({
    url: 'https://github.com/docs',
    gestureToken: gesture.issue({ windowId: 1, action: 'shell.openExternal' }),
  }))
  await once({ openExternal: async () => { throw new Error('async open') } }, 'shell.openExternal', null, (gesture) => ({
    url: 'https://github.com/docs',
    gestureToken: gesture.issue({ windowId: 1, action: 'shell.openExternal' }),
  }))
})

test('packaged sidecar ignores TONGTOU_BIN and dev mode keeps the override', () => {
  const { resolveTongtouBin } = require('../dist/main/core_launch')
  const staged = require('../scripts/stage-tongtou')
  const resources = '/resources'
  const cases = [
    [{ packaged: true, platform: 'win32', resourcesPath: resources, envBin: '/tmp/override' }, path.join(resources, 'tongtou.exe')],
    [{ packaged: true, platform: 'darwin', resourcesPath: resources, envBin: '/tmp/override' }, path.join(resources, 'tongtou')],
    [{ packaged: true, platform: 'linux', resourcesPath: resources, envBin: '' }, path.join(resources, 'tongtou')],
    [{ packaged: false, platform: 'win32', resourcesPath: resources, envBin: '  D:\\core\\tongtou.exe  ' }, 'D:\\core\\tongtou.exe'],
    [{ packaged: false, platform: 'darwin', resourcesPath: resources, envBin: '/opt/tongtou' }, '/opt/tongtou'],
    [{ packaged: false, platform: 'linux', resourcesPath: resources, envBin: '   ' }, path.join(resources, 'tongtou')],
  ]
  for (const [input, want] of cases) {
    assert.equal(resolveTongtouBin(input), want)
    assert.equal(staged.resolveTongtouBin(input), want)
  }
  const stage = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-sidecar-'))
  const source = path.join(stage, 'source')
  fs.writeFileSync(source, 'go-bin')
  for (const platform of ['darwin', 'linux', 'win32']) {
    const dest = staged.cliDest(path.join(stage, platform), ['--platform', platform])
    pack.stageTongtouBinary(source, dest)
    const lookup = staged.resolveTongtouBin({ packaged: true, platform, resourcesPath: '/resources', envBin: source })
    assert.equal(path.basename(dest), path.basename(lookup))
    assert.equal(fs.readFileSync(dest, 'utf8'), 'go-bin')
  }
  assert.equal(path.basename(staged.cliDest(stage, ['--platform=linux'])), 'tongtou')
  assert.equal(path.basename(staged.cliDest(stage, [], 'darwin')), 'tongtou')
  assert.throws(() => staged.cliDest(stage, ['--platform', 'freebsd']))
  fs.rmSync(stage, { recursive: true, force: true })
})

test('production main ships no e2e probe and packaged lookup ignores probe env', () => {
  const src = fs.readFileSync(path.join(root, 'src', 'main', 'index.ts'), 'utf8')
  const built = fs.readFileSync(path.join(root, 'dist', 'main', 'index.js'), 'utf8')
  const smoke = path.join(root, 'scripts', 'e2e-macos-smoke.js')
  assert.equal(fs.existsSync(smoke), true)
  assert.equal(fs.readFileSync(path.join(root, 'electron-builder.yml'), 'utf8').includes('!scripts/**'), true)
  for (const text of [src, built]) {
    assert.equal(text.includes('TONGTOU_E2E_REPORT'), false)
    assert.equal(text.includes('TONGTOU_E2E_MODE'), false)
    assert.equal(text.includes('runE2EProbe'), false)
    assert.equal(text.includes('writeFileSync'), false)
  }
  assert.equal(src.includes('app.relaunch({ args: argv })'), true)
  const report = path.join(os.tmpdir(), 'f6a-probe-absent-' + process.pid)
  const previousReport = process.env.TONGTOU_E2E_REPORT
  const previousMode = process.env.TONGTOU_E2E_MODE
  const previousBin = process.env.TONGTOU_BIN
  process.env.TONGTOU_E2E_REPORT = report
  process.env.TONGTOU_E2E_MODE = 'full'
  process.env.TONGTOU_BIN = '/tmp/not-the-packaged-bin'
  try {
    const { resolveTongtouBin } = require('../dist/main/core_launch')
    assert.equal(resolveTongtouBin({
      packaged: true,
      platform: 'darwin',
      resourcesPath: '/resources',
      envBin: process.env.TONGTOU_BIN,
    }), path.join('/resources', 'tongtou'))
    assert.equal(fs.existsSync(report), false)
  } finally {
    if (previousReport === undefined) delete process.env.TONGTOU_E2E_REPORT
    else process.env.TONGTOU_E2E_REPORT = previousReport
    if (previousMode === undefined) delete process.env.TONGTOU_E2E_MODE
    else process.env.TONGTOU_E2E_MODE = previousMode
    if (previousBin === undefined) delete process.env.TONGTOU_BIN
    else process.env.TONGTOU_BIN = previousBin
  }
})
