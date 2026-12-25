'use strict'

const assert = require('assert')
const fs = require('fs')
const os = require('os')
const path = require('path')
const test = require('node:test')

const host = require('../dist/main/bridge_host')
const env = require('../dist/main/env_sanitize')

test('async audit lines stay in call order after flush', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-async-audit-'))
  const file = path.join(dir, 'audit.log')
  host.appendAudit(file, { command: 'one', ok: true, phase: 'admit' })
  host.appendAudit(file, { command: 'two', ok: false, reason: 'later', phase: 'execution' })
  await host.flushAudit()
  const lines = fs.readFileSync(file, 'utf8').trim().split('\n').map((line) => JSON.parse(line))
  assert.deepEqual(lines.map((line) => line.command), ['one', 'two'])
  assert.equal(lines[1].reason, 'later')
  fs.rmSync(dir, { recursive: true, force: true })
})

test('async path scrub keeps the managed loopback flag', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-path-'))
  const trusted = path.join(dir, 'bin')
  fs.mkdirSync(trusted, { mode: 0o755 })
  const out = await env.sanitizeEnv({
    HOME: dir,
    PATH: path.join(dir, 'untrusted'),
    TONGTOU_DESKTOP_MANAGED_LOOPBACK: '0',
  }, 'linux', [trusted])
  assert.equal(out[env.MANAGED_LOOPBACK], '1')
  assert.equal(out.NO_PROXY, env.PROXY_BYPASS)
  assert.equal(out.PATH.includes('untrusted'), false)
  assert.equal(out.PATH.split(path.delimiter).includes(fs.realpathSync(trusted)), true)
  fs.rmSync(dir, { recursive: true, force: true })
})

test('a failed audit write blocks open and the next line still lands', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-audit-fail-'))
  const blocked = path.join(dir, 'not-a-directory')
  fs.writeFileSync(blocked, 'occupied')
  const auditFile = path.join(blocked, 'audit.log')
  const good = path.join(dir, 'good.log')
  const frame = { url: 'app://tongtou/index.html', parent: null }
  const event = { senderFrame: frame, sender: { id: 1, mainFrame: frame } }
  const opened = []
  const gesture = host.createGestureBroker()
  const seen = []
  const onRejection = (err) => seen.push(err)
  process.on('unhandledRejection', onRejection)
  try {
    const result = await host.dispatchBridge(event, 'shell.openExternal', {
      url: 'https://github.com/docs',
      gestureToken: gesture.issue({ windowId: 1, action: 'shell.openExternal' }),
    }, {
      auditFile,
      consumeGesture: (token, spec) => gesture.consume(token, spec),
      openExternal: async (url) => { opened.push(url) },
      getVersion: () => '1.1.0',
      coreStatus: () => 'Running',
      windowAction() { return false },
      pickDirectory: async () => '',
    })
    assert.equal(result.ok, false)
    assert.equal(result.reason, 'audit-failed')
    assert.deepEqual(opened, [])
    await host.appendAudit(good, { command: 'two', ok: true, phase: 'admit' })
    await host.flushAudit()
    const lines = fs.readFileSync(good, 'utf8').trim().split('\n').map((line) => JSON.parse(line))
    assert.deepEqual(lines.map((line) => line.command), ['two'])
    await new Promise((resolve) => setTimeout(resolve, 20))
    assert.equal(seen.length, 0)
  } finally {
    process.off('unhandledRejection', onRejection)
    fs.rmSync(dir, { recursive: true, force: true })
  }
})

test('a slow allowlist load rejects a stale gesture and a bad file can recover', async () => {
  const allow = require('../dist/main/allowlist')
  const orig = fs.promises.readFile
  const frame = { url: 'app://tongtou/index.html', parent: null }
  const event = { senderFrame: frame, sender: { id: 1, mainFrame: frame } }
  let release = () => {}
  let mode = 'slow'
  fs.promises.readFile = async (file, enc) => {
    if (!String(file).endsWith('allowlist.json')) return orig.call(fs.promises, file, enc)
    if (mode === 'slow') {
      await new Promise((resolve) => { release = resolve })
      return orig.call(fs.promises, file, enc)
    }
    if (mode === 'bad') return '{not json'
    if (mode === 'denied') throw Object.assign(new Error('unreadable'), { code: 'EACCES' })
    return orig.call(fs.promises, file, enc)
  }
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-allow-'))
  const auditFile = path.join(dir, 'audit.log')
  try {
    allow.resetAllowlistCache()
    let clock = 1000000
    const gesture = host.createGestureBroker({ ttlMs: 1000, now: () => clock })
    const opened = []
    const pending = host.dispatchBridge(event, 'shell.openExternal', {
      url: 'https://github.com/docs',
      gestureToken: gesture.issue({ windowId: 1, action: 'shell.openExternal' }),
    }, {
      auditFile,
      consumeGesture: (token, spec) => gesture.consume(token, spec),
      openExternal: async (url) => { opened.push(url) },
      getVersion: () => '1.1.0',
      coreStatus: () => 'Running',
      windowAction() { return false },
      pickDirectory: async () => '',
    })
    await new Promise((resolve) => setTimeout(resolve, 20))
    clock += 5000
    gesture.invalidate(1)
    release()
    const stale = await pending
    assert.equal(stale.reason, 'no-gesture')
    assert.deepEqual(opened, [])
    mode = 'bad'
    allow.resetAllowlistCache()
    const fresh = host.createGestureBroker()
    const bad = await host.dispatchBridge(event, 'shell.openExternal', {
      url: 'https://github.com/docs',
      gestureToken: fresh.issue({ windowId: 1, action: 'shell.openExternal' }),
    }, {
      auditFile,
      consumeGesture: (token, spec) => fresh.consume(token, spec),
      openExternal: async (url) => { opened.push(url) },
      getVersion: () => '1.1.0',
      coreStatus: () => 'Running',
      windowAction() { return false },
      pickDirectory: async () => '',
    })
    assert.equal(bad.reason, 'allowlist-unavailable')
    mode = 'denied'
    const denied = await host.dispatchBridge(event, 'shell.openExternal', {
      url: 'https://github.com/docs',
      gestureToken: fresh.issue({ windowId: 1, action: 'shell.openExternal' }),
    }, {
      auditFile,
      consumeGesture: (token, spec) => fresh.consume(token, spec),
      openExternal: async (url) => { opened.push(url) },
      getVersion: () => '1.1.0',
      coreStatus: () => 'Running',
      windowAction() { return false },
      pickDirectory: async () => '',
    })
    assert.equal(denied.reason, 'allowlist-unavailable')
    mode = 'good'
    const recoveredGesture = host.createGestureBroker()
    const recovered = await host.dispatchBridge(event, 'shell.openExternal', {
      url: 'https://github.com/docs',
      gestureToken: recoveredGesture.issue({ windowId: 1, action: 'shell.openExternal' }),
    }, {
      auditFile,
      consumeGesture: (token, spec) => recoveredGesture.consume(token, spec),
      openExternal: async (url) => { opened.push(url) },
      getVersion: () => '1.1.0',
      coreStatus: () => 'Running',
      windowAction() { return false },
      pickDirectory: async () => '',
    })
    assert.equal(recovered.ok, true)
    assert.deepEqual(opened, ['https://github.com/docs'])
    const lines = fs.readFileSync(auditFile, 'utf8')
    assert.equal(lines.includes('allowlist-unavailable'), true)
    assert.equal(lines.includes('{not json'), false)
  } finally {
    fs.promises.readFile = orig
    allow.resetAllowlistCache()
    fs.rmSync(dir, { recursive: true, force: true })
  }
})

test('abort during sanitizeEnv does not spawn or record a launch failure', async () => {
  const launch = require('../dist/main/core_launch')
  const life = require('../dist/main/lifecycle')
  const origReal = fs.promises.realpath
  const origStat = fs.promises.stat
  let release = () => {}
  let hold = false
  fs.promises.realpath = async (...args) => {
    while (hold) await new Promise((resolve) => { release = resolve })
    return origReal.apply(fs.promises, args)
  }
  fs.promises.stat = (...args) => origStat.apply(fs.promises, args)
  const epoch = { current: 1 }
  let spawned = 0
  const unblock = () => {
    hold = false
    release()
  }
  try {
    hold = true
    const ac = new AbortController()
    const pending = launch.startPinnedCore({
      bin: process.execPath,
      signal: ac.signal,
      launchEpoch: epoch,
      env: {},
      goos: 'linux',
      spawn() { spawned += 1; throw new Error('spawned') },
    })
    await new Promise((resolve) => setTimeout(resolve, 30))
    ac.abort()
    epoch.current += 1
    unblock()
    await assert.rejects(pending, /restart cancelled/)
    assert.equal(spawned, 0)
    hold = true
    const lc = life.createLifecycle({})
    const again = launch.startPinnedCore({
      bin: process.execPath,
      launchEpoch: epoch,
      env: {},
      goos: 'linux',
      spawn() { spawned += 1; throw new Error('spawned') },
    })
    await new Promise((resolve) => setTimeout(resolve, 20))
    epoch.current += 1
    unblock()
    await assert.rejects(life.superviseCore(lc, () => again), /restart cancelled/)
    assert.equal(spawned, 0)
    assert.equal(lc.failureCount(), 0)
  } finally {
    unblock()
    fs.promises.realpath = origReal
    fs.promises.stat = origStat
  }
})

test('bridge shutdown waits for a slow audit and reports a drain timeout', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-drain-'))
  const file = path.join(dir, 'audit.log')
  const orig = fs.promises.appendFile
  let release = () => {}
  fs.promises.appendFile = async (...args) => {
    await new Promise((resolve) => { release = resolve })
    return orig.apply(fs.promises, args)
  }
  try {
    const slow = host.appendAudit(file, { command: 'slow', ok: true, phase: 'admit' })
    await assert.rejects(host.drainAudit(40), /audit drain timed out/)
    release()
    await slow
    fs.promises.appendFile = async (...args) => {
      await new Promise((resolve) => setTimeout(resolve, 30))
      return orig.apply(fs.promises, args)
    }
    const ordered = host.appendAudit(file, { command: 'later', ok: true, phase: 'execution' })
    await host.drainAudit(1000)
    await ordered
    const lines = fs.readFileSync(file, 'utf8').trim().split('\n').map((line) => JSON.parse(line))
    assert.deepEqual(lines.map((line) => line.command), ['slow', 'later'])
  } finally {
    release()
    fs.promises.appendFile = orig
    fs.rmSync(dir, { recursive: true, force: true })
  }
})

function bridgeEvent() {
  const frame = { url: 'app://tongtou/index.html', parent: null }
  return { senderFrame: frame, sender: { id: 1, mainFrame: frame } }
}

function bridgeDeps(auditFile, extra) {
  return Object.assign({
    auditFile,
    openExternal: async () => {},
    getVersion: () => '1.1.0',
    coreStatus: () => 'Running',
    windowAction() { return true },
    pickDirectory: async () => '',
  }, extra)
}

test('a slow admitted action is drained through its final audit line', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-r3-slow-action-'))
  const auditFile = path.join(dir, 'audit.log')
  let release = () => {}
  const pending = host.dispatchBridge(bridgeEvent(), 'dialog.pickDirectory', null, bridgeDeps(auditFile, {
    pickDirectory: () => new Promise((resolve) => { release = () => resolve('/tmp/proj') }),
  }))
  await new Promise((resolve) => setTimeout(resolve, 30))
  let drained = false
  const draining = host.drainAudit(1000).then(() => { drained = true })
  await new Promise((resolve) => setTimeout(resolve, 40))
  assert.equal(drained, false)
  release()
  await draining
  const result = await pending
  assert.equal(result.ok, true)
  const lines = fs.readFileSync(auditFile, 'utf8').trim().split('\n').map((line) => JSON.parse(line))
  assert.equal(lines.some((line) => line.command === 'dialog.pickDirectory' && line.phase === 'execution' && line.ok === true), true)
  fs.rmSync(dir, { recursive: true, force: true })
})

test('a window action that lands keeps audit failure off execution-failed', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-r3-window-audit-'))
  const auditFile = path.join(dir, 'audit.log')
  const orig = fs.promises.appendFile
  fs.promises.appendFile = async (...args) => {
    if (String(args[1]).includes('"phase":"execution"')) throw new Error('disk')
    return orig.apply(fs.promises, args)
  }
  try {
    const result = await host.dispatchBridge(bridgeEvent(), 'window.minimize', null, bridgeDeps(auditFile, {
      windowAction() { return true },
    }))
    assert.equal(result.ok, false)
    assert.equal(result.reason, 'audit-failed')
    assert.equal(result.executed, true)
    const raw = fs.existsSync(auditFile) ? fs.readFileSync(auditFile, 'utf8') : ''
    assert.equal(raw.includes('execution-failed'), false)
  } finally {
    fs.promises.appendFile = orig
    fs.rmSync(dir, { recursive: true, force: true })
  }
})

test('window close drain does not wait on itself', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-r3-close-'))
  const auditFile = path.join(dir, 'audit.log')
  const started = Date.now()
  let saw = false
  const result = await host.dispatchBridge(bridgeEvent(), 'window.close', null, bridgeDeps(auditFile, {
    windowAction: async () => {
      await host.drainAudit(250)
      saw = true
      return true
    },
  }))
  assert.equal(saw, true)
  assert.equal(result.ok, true)
  assert.equal(Date.now() - started < 200, true)
  fs.rmSync(dir, { recursive: true, force: true })
})

test('an audit drain timeout does not exit 0 or relaunch', async () => {
  const life = require('../dist/main/lifecycle')
  const exits = []
  const relaunches = []
  const lc = life.createLifecycle({
    timeoutMs: 40,
    app: {
      requestSingleInstanceLock: () => true,
      releaseSingleInstanceLock: () => {},
      exit(code) { exits.push(code) },
    },
    getChild: () => null,
    relaunch() { relaunches.push(true) },
    drainAudit: async () => { throw new Error('audit drain timed out') },
  })
  lc.acquireSingleInstanceLock()
  lc.secondInstance(['--again'])
  lc.beginShutdown('quit')
  await new Promise((resolve) => setTimeout(resolve, 40))
  assert.deepEqual(relaunches, [])
  assert.deepEqual(exits, [1])
})

async function pauseAdmit(run) {
  const orig = fs.promises.appendFile
  let release = () => {}
  let held = false
  let markReady = () => {}
  const ready = new Promise((resolve) => { markReady = resolve })
  fs.promises.appendFile = async (...args) => {
    if (!held && String(args[1]).includes('"phase":"admit"')) {
      held = true
      markReady()
      await new Promise((resolve) => { release = resolve })
    }
    return orig.apply(fs.promises, args)
  }
  try {
    return await run(() => release(), ready)
  } finally {
    release()
    fs.promises.appendFile = orig
  }
}

test('a blur during admit audit does not open the external link', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-r3-blur-'))
  const auditFile = path.join(dir, 'audit.log')
  const gesture = host.createGestureBroker()
  const opened = []
  const event = bridgeEvent()
  await pauseAdmit(async (release, ready) => {
    const pending = host.dispatchBridge(event, 'shell.openExternal', {
      url: 'https://github.com/docs',
      gestureToken: gesture.issue({ windowId: 1, action: 'shell.openExternal' }),
    }, bridgeDeps(auditFile, {
      peekGesture: (token, spec) => gesture.peek(token, spec),
      consumeGesture: (token, spec) => gesture.consume(token, spec),
      openExternal: async (url) => { opened.push(url) },
    }))
    await ready
    gesture.invalidate(1)
    release()
    const result = await pending
    assert.equal(result.reason, 'no-gesture')
    assert.deepEqual(opened, [])
  })
  const lines = fs.readFileSync(auditFile, 'utf8').trim().split('\n').map((line) => JSON.parse(line))
  assert.equal(lines.at(-1).reason, 'no-gesture')
  fs.rmSync(dir, { recursive: true, force: true })
})

test('a navigation during admit audit does not open the external link', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-r3-nav-'))
  const auditFile = path.join(dir, 'audit.log')
  const gesture = host.createGestureBroker()
  const opened = []
  const event = bridgeEvent()
  await pauseAdmit(async (release, ready) => {
    const pending = host.dispatchBridge(event, 'shell.openExternal', {
      url: 'https://github.com/docs',
      gestureToken: gesture.issue({ windowId: 1, action: 'shell.openExternal' }),
    }, bridgeDeps(auditFile, {
      peekGesture: (token, spec) => gesture.peek(token, spec),
      consumeGesture: (token, spec) => gesture.consume(token, spec),
      openExternal: async (url) => { opened.push(url) },
    }))
    await ready
    event.senderFrame.url = 'https://evil.example/phish'
    release()
    const result = await pending
    assert.equal(result.reason, 'origin')
    assert.deepEqual(opened, [])
  })
  const lines = fs.readFileSync(auditFile, 'utf8').trim().split('\n').map((line) => JSON.parse(line))
  assert.equal(lines.at(-1).reason, 'origin')
  fs.rmSync(dir, { recursive: true, force: true })
})

test('an expired gesture during admit audit does not open the external link', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-r3-expire-'))
  const auditFile = path.join(dir, 'audit.log')
  let clock = 1000
  const gesture = host.createGestureBroker({ ttlMs: 1000, now: () => clock })
  const opened = []
  await pauseAdmit(async (release, ready) => {
    const pending = host.dispatchBridge(bridgeEvent(), 'shell.openExternal', {
      url: 'https://github.com/docs',
      gestureToken: gesture.issue({ windowId: 1, action: 'shell.openExternal' }),
    }, bridgeDeps(auditFile, {
      peekGesture: (token, spec) => gesture.peek(token, spec),
      consumeGesture: (token, spec) => gesture.consume(token, spec),
      openExternal: async (url) => { opened.push(url) },
    }))
    await ready
    clock += 5000
    release()
    const result = await pending
    assert.equal(result.reason, 'no-gesture')
    assert.deepEqual(opened, [])
  })
  const lines = fs.readFileSync(auditFile, 'utf8').trim().split('\n').map((line) => JSON.parse(line))
  assert.equal(lines.at(-1).reason, 'no-gesture')
  fs.rmSync(dir, { recursive: true, force: true })
})

test('a late cancelled launch releases the lock when no child remains', async () => {
  const launch = require('../dist/main/core_launch')
  const life = require('../dist/main/lifecycle')
  const origReal = fs.promises.realpath
  const origStat = fs.promises.stat
  let release = () => {}
  let hold = true
  fs.promises.realpath = async (...args) => {
    while (hold) await new Promise((resolve) => { release = resolve })
    return origReal.apply(fs.promises, args)
  }
  fs.promises.stat = (...args) => origStat.apply(fs.promises, args)
  const unblock = () => {
    hold = false
    release()
  }
  const epoch = { current: 1 }
  const ac = new AbortController()
  let spawned = 0
  let drains = 0
  let releases = 0
  const lc = life.createLifecycle({
    timeoutMs: 40,
    app: {
      requestSingleInstanceLock: () => true,
      releaseSingleInstanceLock: () => { releases += 1 },
      exit() {},
    },
    getChild: () => null,
    drainAudit: async () => { drains += 1 },
    cancelLaunch() {
      epoch.current += 1
      ac.abort()
    },
  })
  lc.acquireSingleInstanceLock()
  try {
    const pending = life.superviseCore(lc, () => launch.startPinnedCore({
      bin: process.execPath,
      signal: ac.signal,
      launchEpoch: epoch,
      env: {},
      goos: 'linux',
      spawn() { spawned += 1; throw new Error('spawned') },
    }))
    await new Promise((resolve) => setTimeout(resolve, 20))
    lc.beginShutdown('quit')
    await new Promise((resolve) => setTimeout(resolve, 80))
    assert.equal(lc.state(), 'ExitUnconfirmed')
    assert.equal(lc.lockHeld(), true)
    unblock()
    await assert.rejects(pending, /restart cancelled/)
    await new Promise((resolve) => setTimeout(resolve, 20))
    assert.equal(spawned, 0)
    assert.equal(lc.failureCount(), 0)
    assert.equal(drains, 1)
    assert.equal(releases, 1)
    assert.equal(lc.lockHeld(), false)
  } finally {
    unblock()
    fs.promises.realpath = origReal
    fs.promises.stat = origStat
  }
})

test('an unconfirmed child keeps the single instance lock', async () => {
  const life = require('../dist/main/lifecycle')
  let releases = 0
  const ghost = { pid: 9, once() {}, on() {}, kill() {} }
  const lc = life.createLifecycle({
    timeoutMs: 30,
    app: {
      requestSingleInstanceLock: () => true,
      releaseSingleInstanceLock: () => { releases += 1 },
      exit() {},
    },
    getChild: () => ghost,
    killTree: () => false,
    drainAudit: async () => {},
  })
  lc.acquireSingleInstanceLock()
  lc.beginShutdown('quit')
  lc.trackLaunch(1)
  lc.trackLaunch(-1)
  await new Promise((resolve) => setTimeout(resolve, 50))
  assert.equal(lc.lockHeld(), true)
  assert.equal(releases, 0)
  assert.notEqual(lc.state(), 'Exit')
})
