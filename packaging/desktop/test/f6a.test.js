'use strict'

const assert = require('assert')
const crypto = require('crypto')
const fs = require('fs')
const http = require('http')
const os = require('os')
const path = require('path')
const { execFileSync } = require('child_process')
const test = require('node:test')

const root = path.join(__dirname, '..')
const allowlist = require('../dist/main/allowlist')
const env = require('../dist/main/env_sanitize')
const bridge = require('../dist/main/bridge_policy')
const life = require('../dist/main/lifecycle')
const mtls = require('../dist/main/mtls_client')
const fuses = require('../scripts/apply-fuses')

test('T-OX-01 rejects non-allowlist, http, missing gesture, ip, userinfo, and odd ports', async () => {
  const hosts = await allowlist.loadAllowlist()
  assert.throws(() => hosts.push('evil.example'))
  assert.deepEqual(await allowlist.checkOpenExternal('https://github.com/docs', { userGesture: true }), {
    ok: true,
    host: 'github.com',
  })
  assert.equal((await allowlist.checkOpenExternal('https://github.com:443/docs', { userGesture: true })).ok, true)
  for (const [input, reason] of [
    ['https://github.com', 'no-gesture'],
    ['http://github.com', 'scheme'],
    ['https://user:secret@github.com/', 'userinfo'],
    ['https://github.com:8443/', 'port'],
    ['https://127.0.0.1/', 'ip'],
    ['https://[::1]/', 'ip'],
    ['https://docs.github.com/', 'host'],
    ['https://evil.example/', 'host'],
  ]) {
    const got = await allowlist.checkOpenExternal(input, { userGesture: input !== 'https://github.com' })
    assert.equal(got.ok, false, input)
    assert.equal(got.reason, reason, input)
    assert.equal(got.audited, true)
  }
})

test('environment scrub strips loader variables and rebuilds the allowlisted env', async () => {
  const out = await env.sanitizeEnv({
    PATH: '/tmp/untrusted-f6a',
    HOME: '/tmp/home',
    ELECTRON_RUN_AS_NODE: '1',
    electron_run_as_node: '1',
    NODE_OPTIONS: '--inspect',
    NODE_DEBUG: 'http',
    NODE_EXTRA_CA_CERTS: '/tmp/ca.pem',
    INSPECT: '1',
    INSPECT_PORT: '9229',
    V8_FLAGS: '--trace',
    DYLD_INSERT_LIBRARIES: '/tmp/evil.dylib',
    LD_PRELOAD: '/tmp/evil.so',
    SSLKEYLOGFILE: '/tmp/keys.log',
    SECRET_TOKEN: 'nope',
    HTTP_PROXY: 'http://127.0.0.1:9',
    NO_PROXY: 'evil.com',
  }, 'darwin')
  assert.equal(out.HOME, '/tmp/home')
  assert.equal(out.HTTP_PROXY, 'http://127.0.0.1:9')
  assert.equal(Object.prototype.hasOwnProperty.call(out, 'SECRET_TOKEN'), false)
  assert.equal(out.PATH.includes('/tmp/untrusted-f6a'), false)
  assert.equal(out.PATH.includes('/usr/bin'), true)
  for (const key of ['ELECTRON_RUN_AS_NODE', 'electron_run_as_node', 'NODE_OPTIONS', 'NODE_DEBUG', 'NODE_EXTRA_CA_CERTS', 'INSPECT', 'INSPECT_PORT', 'V8_FLAGS', 'DYLD_INSERT_LIBRARIES', 'LD_PRELOAD', 'SSLKEYLOGFILE']) {
    assert.equal(Object.prototype.hasOwnProperty.call(out, key), false, key)
  }
  assert.equal(env.PROXY_BYPASS, '127.0.0.1,localhost,.internal')
  assert.equal(out.NO_PROXY, env.PROXY_BYPASS)
  assert.equal(out.no_proxy, env.PROXY_BYPASS)
  assert.equal(out[env.MANAGED_LOOPBACK], '1')
})

test('eight fuses match the frozen on/off map', () => {
  const loaded = fuses.loadFuses(path.join(root, 'fuses.json'))
  assert.deepEqual(loaded, fuses.REQUIRED)
  assert.equal(Object.keys(loaded).length, 8)
})

test('a missing or reversed snapshot fuse is rejected', async () => {
  const dirs = []
  try {
    const raw = JSON.parse(fs.readFileSync(path.join(root, 'fuses.json'), 'utf8'))
    assert.equal(raw.LoadBrowserProcessSpecificV8Snapshot, 'off')
    assert.equal(raw.RunAsNode, 'off')
    assert.equal(raw.EnableNodeOptionsEnvironmentVariable, 'off')
    assert.equal(raw.EnableNodeCliInspectArguments, 'off')
    assert.equal(raw.EnableCookieEncryption, 'on')
    assert.equal(raw.EnableEmbeddedAsarIntegrityValidation, 'on')
    assert.equal(raw.OnlyLoadAppFromAsar, 'on')
    assert.equal(raw.GrantFileProtocolExtraPrivileges, 'off')
    function write(next) {
      const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-fuse-literal-'))
      dirs.push(dir)
      const dest = path.join(dir, 'fuses.json')
      fs.writeFileSync(dest, JSON.stringify(next))
      return dest
    }
    const missing = Object.assign({}, raw)
    delete missing.LoadBrowserProcessSpecificV8Snapshot
    assert.throws(() => fuses.loadFuses(write(missing)), /LoadBrowserProcessSpecificV8Snapshot/)
    assert.throws(() => fuses.loadFuses(write(Object.assign({}, raw, { LoadBrowserProcessSpecificV8Snapshot: 'on' }))), /must be off/)
    const wireDir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-fuse-wire-'))
    dirs.push(wireDir)
    const binary = path.join(wireDir, 'electron')
    fs.writeFileSync(binary, 'dL7pKGdnNz796PbbjQWNKmHXBZaB9tsX\x01\x0801001100')
    const wire = { 0: 0x30, 1: 0x31, 2: 0x30, 3: 0x30, 4: 0x31, 5: 0x31, 6: 0x31, 7: 0x30 }
    await assert.rejects(() => fuses.applyFuses(binary, path.join(root, 'fuses.json'), {
      api: {
        FuseVersion: { V1: '1' },
        FuseV1Options: {
          RunAsNode: 0, EnableCookieEncryption: 1, EnableNodeOptionsEnvironmentVariable: 2,
          EnableNodeCliInspectArguments: 3, EnableEmbeddedAsarIntegrityValidation: 4,
          OnlyLoadAppFromAsar: 5, LoadBrowserProcessSpecificV8Snapshot: 6, GrantFileProtocolExtraPrivileges: 7,
        },
        async flipFuses() {},
        async getCurrentFuseWire() { return wire },
      },
    }), /LoadBrowserProcessSpecificV8Snapshot/)
  } finally {
    for (const dir of dirs) fs.rmSync(dir, { recursive: true, force: true })
  }
})

test('bridge, app scheme, and CSP stay on the frozen lists', () => {
  for (const command of bridge.COMMANDS) assert.equal(bridge.isAllowedCommand(command), true)
  assert.equal(bridge.isAllowedCommand('fs.readFile'), false)
  assert.equal(bridge.classifyAppPath('/assets/app.js').ok, true)
  assert.equal(bridge.classifyAppPath('/css/app.css').ok, true)
  assert.equal(bridge.classifyAppPath('/js/app.js').ok, true)
  assert.equal(bridge.classifyAppPath('/favicon.ico').ok, true)
  assert.equal(bridge.classifyAppPath('/api/status').ok, true)
  assert.equal(bridge.classifyAppPath('/events/stream').ok, true)
  assert.equal(bridge.classifyAppPath('/secret').status, 403)
  assert.equal(bridge.classifyAppPath('/assets/../secret').status, 403)
  assert.equal(bridge.allowNavigation('app://tongtou/'), true)
  assert.equal(bridge.allowNavigation('https://github.com'), false)
  assert.equal(bridge.allowWindowOpen(), false)
  assert.equal(bridge.allowRequest('https://example.com'), false)
  const csp = bridge.cspHeader()
  assert.equal(csp.includes('unsafe-eval'), false)
  assert.equal(csp.includes("default-src 'self' app:"), true)
  assert.equal(csp.includes("connect-src app:"), true)
})

test('shutdown walks four states in 3s and releases the lock last', async () => {
  let armed = null
  const held = { stdin: { end() {} }, once() {} }
  const lc = life.createLifecycle({
    getChild: () => held,
    setTimer(fn, ms) {
      assert.equal(ms, Math.floor(life.SHUTDOWN_MS / 2))
      armed = fn
      return 1
    },
    clearTimer() {
      armed = null
    },
  })
  lc.secondInstance(['--focus'])
  lc.beginShutdown('quit')
  assert.equal(lc.state(), 'Draining')
  assert.equal(lc.stdinOpen(), false)
  assert.equal(lc.lockHeld(), true)
  lc.markCoreStopped()
  assert.equal(armed, null)
  assert.equal(lc.state(), 'Exit')
  assert.equal(lc.lockHeld(), false)
  const events = lc.events()
  assert.ok(events.indexOf('Draining') < events.indexOf('stdin-close'))
  assert.ok(events.indexOf('CoreStopped') < events.indexOf('release-lock'))
  assert.ok(events.indexOf('release-lock') < events.indexOf('Exit'))
  assert.equal(events.at(-1), 'relaunch')
  assert.equal(events.includes('kill-tree'), false)

  let killed = false
  let exited = null
  const timed = life.createLifecycle({
    setTimer(fn) {
      armed = fn
      return 2
    },
    killTree() {
      killed = true
    },
    app: {
      releaseSingleInstanceLock() {},
      exit(code) { exited = code },
    },
  })
  timed.beginShutdown('quit')
  assert.equal(killed, false)
  assert.equal(armed, null)
  assert.equal(timed.state(), 'Exit')
  assert.equal(timed.lockHeld(), false)
  assert.equal(exited, 0)
  assert.equal(timed.events().includes('CoreStopped'), true)
  assert.equal(timed.events().includes('release-lock'), true)
})

test('session end and power events enter the same machine; five failures trip', () => {
  const shell = { stdin: { end() {} }, once() {} }
  const lc = life.createLifecycle({
    getChild: () => shell,
    setTimer() { return 1 },
    clearTimer() {},
  })
  lc.onSessionEnd()
  assert.equal(lc.state(), 'Draining')
  const power = life.createLifecycle({
    getChild: () => shell,
    setTimer() { return 1 },
    clearTimer() {},
  })
  power.onPower('suspend')
  assert.equal(power.events()[1], 'reason:power:suspend')
  const gate = life.createLifecycle()
  for (let i = 0; i < 4; i += 1) assert.equal(gate.recordStartFailure(), null)
  const msg = gate.recordStartFailure()
  assert.equal(msg, life.TRIP_MESSAGE)
  assert.equal(gate.tripped(), true)
  assert.equal(gate.recordStartFailure(), life.TRIP_MESSAGE)
})

test('bootstrap frame has no timestamp and the ready frame rejects tcp and .local', () => {
  const built = mtls.buildBootstrapFrame()
  const line = mtls.bootstrapLine(built)
  assert.equal(line.endsWith('\n'), true)
  const frame = JSON.parse(line)
  assert.deepEqual(Object.keys(frame).sort(), ['bootstrap_token', 'client_pubkey_pem', 'parent_pid', 'proto_ver'])
  assert.equal(frame.proto_ver, 'desktop-core.v1')
  assert.equal(frame.parent_pid, process.pid)
  assert.match(frame.bootstrap_token, /^[0-9a-f]{64}$/)
  assert.equal(frame.client_pubkey_pem.includes('BEGIN PUBLIC KEY'), true)
  const ready = {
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
  }
  assert.equal(mtls.parseReadyFrame(JSON.stringify(ready)).transport, 'uds')
  assert.throws(() => mtls.parseReadyFrame(JSON.stringify({ ...ready, transport: 'tcp' })))
  assert.throws(() => mtls.parseReadyFrame(JSON.stringify({ ...ready, server_name: 'tongtou.local' })))
})

test('offline X.509 chain accepts a real pair and rejects a tampered server cert', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-cert-'))
  const run = (args) => execFileSync('openssl', args, { cwd: dir })
  run(['genpkey', '-algorithm', 'EC', '-pkeyopt', 'ec_paramgen_curve:P-256', '-out', 'ca.key'])
  run(['req', '-new', '-x509', '-key', 'ca.key', '-subj', '/CN=tongtou-test-ca', '-days', '1', '-out', 'ca.crt'])
  run(['genpkey', '-algorithm', 'EC', '-pkeyopt', 'ec_paramgen_curve:P-256', '-out', 'server.key'])
  run(['req', '-new', '-key', 'server.key', '-subj', '/CN=tongtou-core.internal', '-out', 'server.csr'])
  run(['x509', '-req', '-in', 'server.csr', '-CA', 'ca.crt', '-CAkey', 'ca.key', '-CAcreateserial', '-days', '1', '-out', 'server.crt'])
  run(['genpkey', '-algorithm', 'EC', '-pkeyopt', 'ec_paramgen_curve:P-256', '-out', 'client.key'])
  run(['req', '-new', '-key', 'client.key', '-subj', '/CN=tongtou-client', '-out', 'client.csr'])
  run(['x509', '-req', '-in', 'client.csr', '-CA', 'ca.crt', '-CAkey', 'ca.key', '-CAcreateserial', '-days', '1', '-out', 'client.crt'])
  const rootPem = fs.readFileSync(path.join(dir, 'ca.crt'))
  const serverPem = fs.readFileSync(path.join(dir, 'server.crt'))
  const clientPem = fs.readFileSync(path.join(dir, 'client.crt'))
  const localPublicKey = crypto.createPublicKey(fs.readFileSync(path.join(dir, 'client.key')))
  const root = new crypto.X509Certificate(rootPem)
  const server = new crypto.X509Certificate(serverPem)
  const spec = {
    rootCaPem: rootPem,
    serverCertPem: serverPem,
    clientCertPem: clientPem,
    rootCaSpkiSha256: mtls.sha256Hex(root.publicKey.export({ type: 'spki', format: 'der' })),
    serverCertFingerprint: mtls.sha256Hex(server.raw),
    localPublicKey,
  }
  const ok = mtls.verifyOfflineChain(spec)
  assert.equal(ok.fingerprint, spec.serverCertFingerprint)
  const flipped = Buffer.from(serverPem)
  const at = flipped.indexOf('M')
  flipped[at] = flipped[at] === 0x41 ? 0x42 : 0x41
  assert.throws(() => mtls.verifyOfflineChain({ ...spec, serverCertPem: flipped }))
  for (const name of fs.readdirSync(dir)) fs.rmSync(path.join(dir, name))
  fs.rmdirSync(dir)
})

test('mtls agent assigns createConnection and refuses tcp, reuse, and a swapped peer', async () => {
  const agent = mtls.createPinnedAgent({})
  assert.equal(Object.prototype.hasOwnProperty.call(agent, 'createConnection'), true)
  assert.notStrictEqual(agent.createConnection, http.Agent.prototype.createConnection)
  const failed = await new Promise((resolve) => {
    const sock = agent.createConnection({}, (err) => resolve(err))
    assert.equal(sock, undefined)
  })
  assert.equal(failed.message, 'tcp fallback refused')

  const expected = Buffer.from('server-der')
  const fingerprint = mtls.sha256Hex(expected)
  const destroyed = []
  const base = {
    destroy(err) { destroyed.push(err.message) },
    getPeerCertificate() { return { raw: expected } },
    isSessionReused() { return false },
  }
  assert.equal(mtls.assertSecurePeer(base, expected, fingerprint), true)
  assert.equal(mtls.assertSecurePeer({ ...base, isSessionReused: () => true, destroy: base.destroy }, expected, fingerprint), false)
  assert.equal(destroyed.includes('session reused'), true)
  assert.equal(mtls.assertSecurePeer(base, Buffer.from('other'), fingerprint), false)
})

test('shell sources keep the sandbox, direct proxy, and linux probe contract', () => {
  const main = fs.readFileSync(path.join(root, 'src', 'main', 'index.ts'), 'utf8')
  const preload = fs.readFileSync(path.join(root, 'src', 'preload', 'index.ts'), 'utf8')
  const builder = fs.readFileSync(path.join(root, 'electron-builder.yml'), 'utf8')
  const appRun = fs.readFileSync(path.join(root, 'linux', 'AppRun'), 'utf8')
  for (const needle of ['sandbox: true', 'contextIsolation: true', 'nodeIntegration: false', "setProxy({ mode: 'direct' })", "protocol.handle('app'", 'will-navigate', 'setWindowOpenHandler', 'onBeforeRequest', 'desktop-core', 'sanitizeEnv']) {
    assert.equal(main.includes(needle), true, needle)
  }
  assert.equal(preload.includes('contextBridge'), true)
  assert.equal(builder.includes('disableAsarIntegrity: false'), true)
  assert.equal(builder.includes('hardenedRuntime: true'), true)
  assert.equal(builder.includes('perMachine: false'), true)
  assert.equal(builder.includes('from: linux/tongtou-matrix-deb.apparmor'), true)
  assert.equal(appRun.includes('unshare -Ur true'), true)
  assert.equal(appRun.includes('--no-sandbox'), false)
  assert.equal(appRun.includes('sysctl'), false)
})
