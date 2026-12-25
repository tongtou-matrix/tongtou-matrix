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
