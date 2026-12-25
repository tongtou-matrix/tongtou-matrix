'use strict'

const assert = require('assert')
const fs = require('fs')
const os = require('os')
const path = require('path')
const test = require('node:test')

const root = path.join(__dirname, '..')
const smoke = require('../scripts/e2e-macos-smoke')

test('smoke ack requires status 200, a positive frame, and the same stream byte count', () => {
  const sse = { status: 200, bytes: 47 }
  const requestBody = JSON.stringify({ stream_id: 'e2e', acked_bytes: 47 })
  const body = JSON.stringify({ ok: true, stream_id: 'e2e', acked_bytes: 47, paused: false })
  const missing = JSON.stringify({ ok: true, stream_id: 'e2e', paused: false })
  assert.doesNotThrow(() => smoke.confirmAck(sse, { status: 200, body, requestBody }))
  assert.equal(smoke.noteAck(sse, { status: 200, body, requestBody }).ack_bytes_echo_gap, false)
  assert.throws(() => smoke.noteAck(sse, { status: 200, body: missing, requestBody }), /ack_bytes_echo_gap/)
  assert.throws(() => smoke.confirmAck(sse, { status: 200, body: missing, requestBody }), /acked bytes missing/)
  assert.throws(() => smoke.noteAck(sse, {
    status: 200,
    body: JSON.stringify({ ok: true, stream_id: 'e2e', acked_bytes: 0, paused: false }),
    requestBody,
  }), /acked bytes/)
  assert.throws(() => smoke.noteAck(sse, {
    status: 200,
    body: JSON.stringify({ ok: true, stream_id: 'e2e', acked_bytes: '47', paused: false }),
    requestBody,
  }), /acked bytes/)
  assert.throws(() => smoke.confirmAck(sse, {
    status: 200,
    body: JSON.stringify({ ok: true, stream_id: 'e2e', acked_bytes: '47' }),
    requestBody,
  }), /acked bytes/)
  assert.throws(() => smoke.confirmAck(sse, {
    status: 200,
    body: JSON.stringify({ ok: true, stream_id: 'other', acked_bytes: 47 }),
    requestBody,
  }), /wrong stream/)
  assert.throws(() => smoke.confirmAck({ status: 200, bytes: 0 }, {
    status: 200,
    body,
    requestBody: JSON.stringify({ stream_id: 'e2e', acked_bytes: 0 }),
  }), /zero frame/)
  assert.throws(() => smoke.confirmAck(sse, {
    status: 200,
    body: JSON.stringify({ ok: false, stream_id: 'e2e', acked_bytes: 47 }),
    requestBody,
  }), /business failure/)
  assert.throws(() => smoke.confirmAck({ status: 500, bytes: 47 }, { status: 200, body, requestBody }), /sse status/)
  assert.throws(() => smoke.confirmAck(sse, {
    status: 200,
    body: JSON.stringify({ ok: true, stream_id: 'e2e', acked_bytes: 1 }),
    requestBody,
  }), /acked bytes/)
  const unsafe = Number.MAX_SAFE_INTEGER + 1
  const unsafeAck = {
    status: 200,
    body: JSON.stringify({ ok: true, stream_id: 'e2e', acked_bytes: unsafe, paused: false }),
    requestBody: JSON.stringify({ stream_id: 'e2e', acked_bytes: unsafe }),
  }
  assert.throws(() => smoke.confirmAck({ status: 200, bytes: unsafe }, unsafeAck), /zero frame/)
  assert.throws(() => smoke.noteAck({ status: 200, bytes: unsafe }, unsafeAck), /zero frame/)
})

test('production main loaded by an electron stand-in writes nothing and still relaunches', async () => {
  const source = fs.readFileSync(path.join(root, 'scripts', 'e2e-macos-smoke.js'), 'utf8')
  assert.equal(source.includes('pgrep'), false)
  assert.equal(source.includes('request.acked_bytes'), false)
  const report = path.join(os.tmpdir(), 'f6a-standin-report-' + process.pid)
  fs.rmSync(report, { force: true })
  const loaded = await smoke.loadProductionMain({
    TONGTOU_E2E_REPORT: report,
    TONGTOU_E2E_MODE: 'full',
    TONGTOU_BIN: '/tmp/not-the-packaged-bin',
  })
  assert.equal(loaded.reportExists, false)
  assert.equal(fs.existsSync(report), false)
  assert.deepEqual(loaded.exits, [])
  assert.equal(loaded.packaged, true)
  assert.equal(loaded.driven, true)
  const packagedBin = path.join('/packaged-resources', process.platform === 'win32' ? 'tongtou.exe' : 'tongtou')
  assert.deepEqual(loaded.bins, [packagedBin])
  assert.notEqual(loaded.bins[0], '/tmp/not-the-packaged-bin')
  assert.deepEqual(loaded.relaunches, [{ args: ['--restored'] }])
})

test('smoke cleanup spares a same-path peer, records query failure, and stays failed after the kill', async () => {
  const killed = []
  const ledger = []
  const handle = { pid: 77, exitCode: null, signalCode: null }
  const entry = smoke.registerHandle(ledger, handle, 'smoke-77')
  assert.equal(entry.handle, handle)
  assert.equal(entry.pid, 77)
  assert.equal(entry.startTime, '')
  entry.startTime = 'Thu Dec 25 04:10:01 2026'
  entry.verified = true
  entry.command = '/tmp/tongtou-same-path --tongtou-smoke-id=smoke-77'
  entry.token = '--tongtou-smoke-id=smoke-77'
  entry.role = 'electron'
  entry.runId = 'smoke-77'
  const parsed = smoke.parsePsText('77 Thu Dec 25 04:10:01 2026 /tmp/tongtou-same-path --tongtou-smoke-id=smoke-77')
  assert.equal(parsed.pid, 77)
  assert.equal(parsed.startTime, 'Thu Dec 25 04:10:01 2026')
  assert.equal(smoke.sameInstance(entry, parsed), true)
  assert.equal(smoke.sameInstance(
    Object.assign({}, entry, { startTime: 'Thu Dec 25 05:00:00 2026' }),
    parsed,
  ), false)
  const reused = await smoke.settleOwned(
    [entry],
    () => ({ kind: 'row', pid: 77, startTime: 'Thu Dec 25 05:00:00 2026', command: '/tmp/tongtou-same-path --tongtou-smoke-id=smoke-77' }),
    (pid) => killed.push(pid),
  )
  assert.equal(reused.ok, false)
  assert.deepEqual(reused.natural.record.reused, [77])
  assert.deepEqual(killed, [])
  assert.deepEqual(reused.cleared.killed, [])

  const signaled = smoke.classifyPs({ status: null, signal: 'SIGTERM', stdout: '', stderr: '' })
  assert.equal(signaled.kind, 'error')
  assert.match(signaled.error, /SIGTERM/)
  assert.equal(smoke.classifyPs({ status: 1, signal: null, stdout: '', stderr: '' }).kind, 'gone')
  assert.equal(smoke.classifyPs({ status: 1, signal: null, stdout: '', stderr: 'ps: denied' }).kind, 'error')
  assert.equal(smoke.classifyPs({ status: 0, signal: null, stdout: '', stderr: '' }).kind, 'error')
  assert.equal(smoke.classifyPs({ error: new Error('spawn ps ENOENT'), status: null, stdout: '', stderr: '' }).kind, 'error')
  const failedQuery = await smoke.settleOwned(
    [{ pid: 30, startTime: 'T1', smokeId: 'ours', command: 'ours', token: 'ours', verified: true, handle: { exitCode: null, signalCode: null } }],
    () => signaled,
    (pid) => killed.push(pid),
  )
  assert.equal(failedQuery.ok, false)
  assert.equal(failedQuery.natural.record.queryError, signaled.error)
  assert.deepEqual(failedQuery.cleared.killed, [])
  assert.deepEqual(killed, [])
  const missed = await smoke.settleOwned(
    [{ pid: 13, startTime: 'T1', smokeId: 'ours', command: 'ours', token: 'ours', verified: true, handle: { exitCode: null, signalCode: null } }],
    () => ({ kind: 'gone' }),
    (pid) => killed.push(pid),
  )
  assert.equal(missed.natural.record.queryError, 'ps missed a live handle')
  assert.deepEqual(killed, [])

  const owned = [{ pid: 10, startTime: 'T1', smokeId: 'peer-bin', command: '/tmp/tongtou-same-path desktop-core', token: '/tmp/tongtou-same-path', verified: true, handle: null }]
  const world = new Map([[10, { kind: 'row', pid: 10, startTime: 'T1', command: '/tmp/tongtou-same-path desktop-core' }]])
  const settled = await smoke.settleOwned(
    owned,
    (item) => {
      if (item.pid === 20) throw new Error('peer must not be queried')
      return world.get(item.pid) || { kind: 'gone' }
    },
    (pid) => {
      killed.push(pid)
      world.delete(pid)
    },
  )
  assert.equal(settled.ok, false)
  assert.deepEqual(killed, [10])
  assert.equal(killed.includes(20), false)
  assert.equal(settled.cleared.ok, true)
  assert.deepEqual(settled.cleared.recheck, [{ pid: 10, gone: true }])
  const finallyClear = await smoke.forceClearOwned(
    owned,
    (item) => {
      if (item.pid === 20) throw new Error('peer must not be queried')
      return { kind: 'gone' }
    },
    () => { throw new Error('finally kill') },
  )
  assert.notEqual(finallyClear, settled.cleared)
  assert.equal(finallyClear.ok, true)
  assert.deepEqual(finallyClear.killed, [])
  assert.equal(settled.ok, false)
  assert.equal(smoke.formatFinally(finallyClear).startsWith('finally-clear '), true)
  assert.equal(JSON.parse(smoke.formatFinally(settled).slice('finally-clear '.length)).ok, false)

  const stuck = new Map([[11, { kind: 'row', pid: 11, startTime: 'T1', command: 'smoke-11' }]])
  const stopFail = await smoke.forceClearOwned(
    [{ pid: 11, startTime: 'T1', smokeId: 'smoke-11', command: 'smoke-11', token: 'smoke-11', verified: true, handle: null }],
    (item) => stuck.get(item.pid) || { kind: 'gone' },
    () => { throw new Error('kill failed') },
  )
  assert.equal(stopFail.ok, false)
  assert.deepEqual(stopFail.killed, [])
  assert.match(stopFail.stopError, /kill failed/)
  assert.throws(() => smoke.stopPid(2147483647), (err) => err && err.code === 'ESRCH')
})

test('a sidecar spawn is registered before ready and a dead generation stays unverified', async () => {
  const source = fs.readFileSync(path.join(root, 'scripts', 'e2e-macos-smoke.js'), 'utf8')
  assert.equal(source.includes('fillStartTime'), false)
  assert.equal(source.includes('registerPid'), false)
  const ready = path.join(os.tmpdir(), 'f6a-no-ready-' + process.pid)
  fs.rmSync(ready, { force: true })
  const ledger = []
  const live = { pid: 57, exitCode: null, signalCode: null }
  smoke.noteSpawn(ledger, live, 'core-57', () => ({ kind: 'row', pid: 57, startTime: 'T-live', command: 'core-57 desktop-core' }), {
    role: 'core', generation: 1, runId: 'run-57', token: 'core-57',
  })
  assert.equal(fs.existsSync(ready), false)
  assert.equal(ledger[0].handle, live)
  assert.equal(ledger[0].startTime, 'T-live')
  assert.equal(ledger[0].verified, true)
  const dead = { pid: 56, exitCode: 1, signalCode: null }
  let sampled = 0
  smoke.noteSpawn(ledger, dead, 'core-56', () => {
    sampled += 1
    return { kind: 'row', pid: 56, startTime: 'T-reuse', command: 'core-56 desktop-core' }
  }, { role: 'core', generation: 1, runId: 'run-56', token: 'core-56' })
  assert.equal(sampled, 0)
  assert.equal(ledger[1].startTime, '')
  assert.equal(ledger[1].verified, false)
  const passed = []
  const adopted = smoke.adoptLedger(passed, smoke.ledgerLine(ledger[0]) + '\n' + smoke.ledgerLine(ledger[1]) + '\n')
  assert.equal(passed[0].handle, null)
  assert.equal(passed[0].startTime, 'T-live')
  assert.equal(passed.length, 1)
  assert.equal(adopted.errors.includes('ledger unverified'), true)
  assert.equal(passed.some((item) => item.pid === 999), false)
  const killed = []
  const cleared = await smoke.forceClearOwned(
    [ledger[1]],
    () => ({ kind: 'row', pid: 56, startTime: 'T-reuse', command: 'core-56 desktop-core' }),
    (pid) => killed.push(pid),
  )
  assert.deepEqual(killed, [])
  assert.equal(cleared.ok, false)
  assert.deepEqual(cleared.unverified, [56])
})

test('each sidecar restart generation is registered when its spawn returns', () => {
  const gens = []
  let n = 0
  function nextHandle() {
    n += 1
    return { pid: 200 + n, exitCode: null, signalCode: null }
  }
  const sample = (item) => ({ kind: 'row', pid: item.pid, startTime: 'G' + item.pid, command: item.token + ' desktop-core' })
  smoke.noteSpawn(gens, nextHandle(), 'run-g-core-1', sample, { role: 'core', generation: 1, runId: 'run-g', token: 'run-g' })
  smoke.noteSpawn(gens, nextHandle(), 'run-g-core-2', sample, { role: 'core', generation: 2, runId: 'run-g', token: 'run-g' })
  assert.deepEqual(gens.map((item) => item.pid), [201, 202])
  assert.deepEqual(gens.map((item) => item.smokeId), ['run-g-core-1', 'run-g-core-2'])
  assert.equal(gens.every((item) => item.verified === true && item.startTime && item.handle), true)
  const outer = []
  smoke.adoptLedger(outer, gens.map((item) => smoke.ledgerLine(item)).join('\n') + '\n')
  assert.deepEqual(outer.map((item) => [item.pid, item.startTime, item.smokeId, item.verified, item.handle]), [
    [201, 'G201', 'run-g-core-1', true, null],
    [202, 'G202', 'run-g-core-2', true, null],
  ])
})

test('a same-path pid reuse seen by the first cleanup query is not killed', async () => {
  const tracked = []
  const handle = { pid: 55, exitCode: null, signalCode: null }
  smoke.noteSpawn(tracked, handle, 'core-55', () => ({ kind: 'row', pid: 55, startTime: 'T-create', command: 'core-55 desktop-core' }), {
    role: 'core', generation: 1, runId: 'run-55', token: 'core-55',
  })
  assert.equal(tracked[0].startTime, 'T-create')
  assert.equal(tracked[0].verified, true)
  const killed = []
  const settled = await smoke.settleOwned(
    tracked,
    () => ({ kind: 'row', pid: 55, startTime: 'T-reuse', command: 'core-55 desktop-core' }),
    (pid) => killed.push(pid),
  )
  assert.deepEqual(killed, [])
  assert.deepEqual(settled.natural.record.reused, [55])
  assert.equal(settled.ok, false)
  assert.deepEqual(settled.cleared.killed, [])
})

test('the first cleanup failure still clears the later owned process', async () => {
  const killed = []
  const world = new Map([[2, { kind: 'row', pid: 2, startTime: 'B', command: 'core-b' }]])
  const settled = await smoke.settleOwned(
    [
      { pid: 1, startTime: 'A', smokeId: 'core-a', command: 'core-a', token: 'core-a', verified: true, handle: null },
      { pid: 2, startTime: 'B', smokeId: 'core-b', command: 'core-b', token: 'core-b', verified: true, handle: null },
    ],
    (item) => {
      if (item.pid === 1) return { kind: 'error', error: 'ps failed first' }
      return world.get(item.pid) || { kind: 'gone' }
    },
    (pid) => {
      killed.push(pid)
      world.delete(pid)
    },
  )
  assert.deepEqual(killed, [2])
  assert.equal(settled.ok, false)
  assert.match(settled.natural.record.queryError, /ps failed first/)
  assert.equal(settled.cleared.ok, true)
  assert.deepEqual(settled.cleared.recheck, [{ pid: 2, gone: true }])
  const killedDirect = []
  const direct = new Map([[4, { kind: 'row', pid: 4, startTime: 'D', command: 'core-d' }]])
  const cleared = await smoke.forceClearOwned(
    [
      { pid: 3, startTime: 'C', smokeId: 'core-c', command: 'core-c', token: 'core-c', verified: true, handle: null },
      { pid: 4, startTime: 'D', smokeId: 'core-d', command: 'core-d', token: 'core-d', verified: true, handle: null },
    ],
    (item) => {
      if (item.pid === 3) return { kind: 'error', error: 'ps failed first' }
      return direct.get(item.pid) || { kind: 'gone' }
    },
    (pid) => {
      killedDirect.push(pid)
      direct.delete(pid)
    },
  )
  assert.deepEqual(killedDirect, [4])
  assert.equal(cleared.ok, false)
  assert.match(cleared.error, /ps failed first/)
  assert.deepEqual(cleared.killed, [4])
  assert.deepEqual(cleared.recheck, [{ pid: 4, gone: true }])
})

test('a finally failure fails the smoke and writes no success summary', () => {
  const failed = smoke.finishOwned({
    settled: { ok: true },
    finallyClear: { ok: false, error: 'finally ps', killed: [], spared: [], recheck: [], unverified: [] },
    runError: '',
    summary: { electron: '45.8.2' },
  })
  const log = []
  smoke.emitSmokeReport(failed, {
    push(line) { log.push('out ' + line) },
  }, {
    push(line) { log.push('err ' + line) },
  })
  assert.equal(failed.ok, false)
  assert.equal(log[0].startsWith('err finally-clear '), true)
  assert.equal(log.some((line) => line.startsWith('out smoke ')), false)
  assert.match(log[1], /finally ps/)
  const good = smoke.finishOwned({
    settled: { ok: true },
    finallyClear: { ok: true, error: '', killed: [], spared: [], recheck: [], unverified: [] },
    summary: { electron: '45.8.2' },
  })
  const success = []
  smoke.emitSmokeReport(good, {
    push(line) { success.push('out ' + line) },
  }, {
    push(line) { success.push('err ' + line) },
  })
  assert.equal(good.ok, true)
  assert.equal(success[0].startsWith('err finally-clear '), true)
  assert.equal(success[1].startsWith('out smoke '), true)
  assert.equal(success[1].includes('"ok":true'), true)
})

function electronIdentity(runId, pid) {
  const token = '--tongtou-smoke-id=' + runId
  return {
    role: 'electron',
    generation: 0,
    pid,
    startTime: 'Thu Dec 25 04:10:01 2026',
    command: '/Electron.app/Contents/MacOS/Electron ' + token,
    smokeId: runId,
    runId,
    token,
    verified: true,
    handle: null,
  }
}

function coreIdentity(runId, generation, pid) {
  const token = 'tongtou-' + runId
  return {
    role: 'core',
    generation,
    pid,
    startTime: 'Thu Dec 25 04:10:01 2026',
    command: '/tmp/' + token + ' desktop-core',
    smokeId: runId + '-core-' + generation,
    runId,
    token,
    verified: true,
    handle: null,
  }
}

function matchingQuery(dead) {
  return (item) => {
    if (dead.has(item.pid)) return { kind: 'gone' }
    return { kind: 'row', pid: item.pid, startTime: item.startTime, command: item.command }
  }
}

test('a missing or empty ledger fails the smoke and still clears electron', async () => {
  const runId = 'run-miss'
  const electron = electronIdentity(runId, 41)
  const killed = []
  const dead = new Set()
  const missing = await smoke.teardownSmokeRun({
    tracked: [electron],
    host: [electron],
    runId,
    readyChild: 0,
    readLedger() { return null },
    query: matchingQuery(dead),
    kill(pid) { killed.push(pid); dead.add(pid) },
  })
  assert.equal(missing.ledgerErrors.includes('ledger missing'), true)
  assert.deepEqual(killed, [41])
  assert.equal(missing.hostClear.recheck[0].pid, 41)
  assert.equal(smoke.finishOwned({ settled: { ok: true }, finallyClear: { ok: true }, ledgerErrors: missing.ledgerErrors }).ok, false)
  const emptyDead = new Set()
  const emptyKilled = []
  const emptyHost = electronIdentity(runId, 42)
  const empty = await smoke.teardownSmokeRun({
    tracked: [emptyHost],
    host: [emptyHost],
    runId,
    readyChild: 0,
    readLedger() { return '' },
    query: matchingQuery(emptyDead),
    kill(pid) { emptyKilled.push(pid); emptyDead.add(pid) },
  })
  assert.equal(empty.ledgerErrors.includes('ledger empty'), true)
  assert.deepEqual(emptyKilled, [42])
  assert.equal(smoke.finishOwned({ settled: { ok: true }, finallyClear: { ok: true }, ledgerErrors: empty.ledgerErrors }).ok, false)
})

test('a ledger line written as the writer stops is cleared after the final reread', async () => {
  const runId = 'run-late'
  const electron = electronIdentity(runId, 70)
  const early = coreIdentity(runId, 1, 71)
  const late = coreIdentity(runId, 2, 72)
  let text = smoke.ledgerLine(early)
  const killed = []
  const dead = new Set()
  const result = await smoke.teardownSmokeRun({
    tracked: [electron],
    host: [electron],
    runId,
    readyChild: 71,
    readLedger() { return text },
    query: matchingQuery(dead),
    kill(pid) {
      killed.push(pid)
      if (pid === 70) text += '\n' + smoke.ledgerLine(late)
      dead.add(pid)
    },
  })
  assert.deepEqual(killed, [70, 71, 72])
  assert.deepEqual(result.ledgerErrors, [])
  assert.equal(result.coreClear.recheck.some((item) => item.pid === 72), true)
  assert.equal(smoke.finishOwned({ settled: { ok: true }, finallyClear: { ok: true }, ledgerErrors: result.ledgerErrors }).ok, true)
})

test('a broken ledger line does not hide the later owned generation', async () => {
  const runId = 'run-bad'
  const electron = electronIdentity(runId, 80)
  const valid = coreIdentity(runId, 1, 81)
  const foreign = coreIdentity('other-run', 1, 82)
  const text = '{bad json\n' + smoke.ledgerLine(foreign) + '\n' + smoke.ledgerLine(valid)
  const killed = []
  const dead = new Set()
  const result = await smoke.teardownSmokeRun({
    tracked: [electron],
    host: [electron],
    runId,
    readyChild: 81,
    readLedger() { return text },
    query: matchingQuery(dead),
    kill(pid) { killed.push(pid); dead.add(pid) },
  })
  assert.deepEqual(killed, [80, 81])
  assert.equal(killed.includes(82), false)
  assert.equal(result.ledgerErrors.includes('ledger bad json'), true)
  assert.equal(result.ledgerErrors.includes('ledger foreign run'), true)
  assert.equal(result.coreClear.recheck.some((item) => item.pid === 81), true)
  assert.equal(smoke.finishOwned({ settled: { ok: true }, finallyClear: { ok: true }, ledgerErrors: result.ledgerErrors }).ok, false)
})

test('the same pid and start second with a different command is not killed', async () => {
  const runId = 'run-sec'
  const item = coreIdentity(runId, 1, 90)
  const row = { kind: 'row', pid: 90, startTime: item.startTime, command: 'unrelated-helper' }
  assert.equal(smoke.sameInstance(item, row, runId), false)
  const killed = []
  const settled = await smoke.settleOwned([item], () => row, (pid) => killed.push(pid), runId)
  assert.deepEqual(killed, [])
  assert.deepEqual(settled.natural.record.reused, [90])
  assert.deepEqual(settled.cleared.spared, [90])
  assert.equal(settled.ok, false)
  const cleared = await smoke.forceClearOwned([item], () => row, (pid) => killed.push(pid), runId)
  assert.deepEqual(killed, [])
  assert.deepEqual(cleared.spared, [])
  assert.deepEqual(cleared.reused, [90])
  assert.equal(cleared.ok, false)
  assert.match(cleared.error, /identity mismatch 90/)
  assert.equal(cleared.killed.length, 0)
})

test('a ready child missing from the final ledger fails the smoke', async () => {
  const runId = 'run-ready'
  const electron = electronIdentity(runId, 100)
  const core = coreIdentity(runId, 1, 101)
  const killed = []
  const dead = new Set([100])
  const result = await smoke.teardownSmokeRun({
    tracked: [electron],
    host: [electron],
    runId,
    readyChild: 9999,
    readLedger() { return smoke.ledgerLine(core) },
    query: matchingQuery(dead),
    kill(pid) { killed.push(pid); dead.add(pid) },
  })
  assert.equal(killed.includes(100), false)
  assert.deepEqual(killed, [101])
  assert.equal(result.ledgerErrors.includes('ready child mismatch'), true)
  assert.equal(result.hostClear.ok, true)
  const outcome = smoke.finishOwned({
    settled: { ok: true },
    finallyClear: { ok: result.hostClear.ok && result.coreClear.ok },
    ledgerErrors: result.ledgerErrors,
  })
  assert.equal(outcome.ok, false)
  assert.match(outcome.failure, /ready child mismatch/)
})

test('a leftover core after electron exit fails the smoke and writes no success line', async () => {
  const runId = 'run-orphan'
  const electron = electronIdentity(runId, 130)
  const core = coreIdentity(runId, 1, 131)
  const tracked = [electron]
  const dead = new Set([130])
  const killed = []
  const reconciled = smoke.reconcileLedger(tracked, smoke.ledgerLine(core), runId, [131, 131])
  assert.deepEqual(reconciled.errors, [])
  assert.equal(tracked.filter((item) => item.role === 'core').length, 1)
  const settled = await smoke.settleOwned(tracked, matchingQuery(dead), (pid) => {
    killed.push(pid)
    dead.add(pid)
  }, runId)
  assert.equal(settled.ok, false)
  assert.deepEqual(killed, [131])
  const outcome = smoke.finishOwned({
    settled,
    finallyClear: { ok: true, killed: [131], spared: [], recheck: [{ pid: 131, gone: true }], unverified: [] },
    ledgerErrors: [],
  })
  assert.equal(outcome.ok, false)
  const log = []
  smoke.emitSmokeReport(outcome, {
    push(line) { log.push('out ' + line) },
  }, {
    push(line) { log.push('err ' + line) },
  })
  assert.equal(log.some((line) => line.startsWith('out smoke ')), false)
  const gated = smoke.finishOwned({
    settled: { ok: true },
    finallyClear: { ok: true, killed: [131] },
    ledgerErrors: [],
  })
  assert.equal(gated.ok, false)
  assert.equal(gated.smokeLine, '')
})

test('a second ledger reconcile is idempotent and an in-file duplicate generation fails', () => {
  const runId = 'run-reread'
  const tracked = []
  const core = coreIdentity(runId, 1, 121)
  const text = smoke.ledgerLine(core)
  const first = smoke.reconcileLedger(tracked, text, runId, 121)
  const second = smoke.reconcileLedger(tracked, text, runId, 121)
  assert.deepEqual(first.errors, [])
  assert.deepEqual(second.errors, [])
  assert.equal(tracked.filter((item) => item.role === 'core').length, 1)
  const other = coreIdentity(runId, 1, 122)
  const dup = smoke.reconcileLedger([], smoke.ledgerLine(core) + '\n' + smoke.ledgerLine(other), runId, 121)
  assert.equal(dup.errors.includes('ledger duplicate generation'), true)
  assert.equal(dup.tracked.filter((item) => item.pid === 122).length, 0)
  assert.equal(dup.tracked.filter((item) => item.pid === 121).length, 1)
  const held = []
  smoke.reconcileLedger(held, text, runId, 121)
  const rewritten = smoke.reconcileLedger(held, smoke.ledgerLine(coreIdentity(runId, 1, 123)), runId, 121)
  assert.equal(rewritten.errors.includes('ledger duplicate generation'), true)
  assert.equal(held.filter((item) => item.pid === 123).length, 0)
  assert.equal(held.filter((item) => item.pid === 121).length, 1)
})

test('a final ledger that drops a generation fails even when both processes are gone', async () => {
  const runId = 'run-drop'
  const electron = electronIdentity(runId, 70)
  const gen1 = coreIdentity(runId, 1, 71)
  const gen2 = coreIdentity(runId, 2, 72)
  const full = smoke.ledgerLine(gen1) + '\n' + smoke.ledgerLine(gen2)
  const spec = { pids: [71, 72], requireAll: true }
  const tracked = [electron]
  const primed = smoke.reconcileLedger(tracked, full, runId, spec)
  assert.deepEqual(primed.errors, [])
  const dead = new Set([70, 71, 72])
  const killed = []
  const result = await smoke.teardownSmokeRun({
    tracked,
    host: [electron],
    runId,
    readyChild: 71,
    reportChild: 72,
    requireAll: true,
    readLedger() { return smoke.ledgerLine(gen1) },
    query: matchingQuery(dead),
    kill(pid) { killed.push(pid) },
  })
  assert.deepEqual(killed, [])
  assert.equal(result.ledgerErrors.includes('ledger missing previous generation'), true)
  assert.equal(result.ledgerErrors.includes('ready child mismatch'), true)
  const outcome = smoke.finishOwned({
    settled: { ok: true },
    finallyClear: {
      ok: result.hostClear.ok === true && result.coreClear.ok === true && result.ledgerErrors.length === 0,
      killed: result.hostClear.killed.concat(result.coreClear.killed),
    },
    ledgerErrors: result.ledgerErrors,
  })
  assert.equal(outcome.ok, false)
  const tracked2 = [electronIdentity(runId, 70)]
  assert.deepEqual(smoke.reconcileLedger(tracked2, full, runId, spec).errors, [])
  const only2 = smoke.reconcileLedger(tracked2, smoke.ledgerLine(gen2), runId, spec)
  assert.equal(only2.errors.includes('ledger missing previous generation'), true)
  assert.equal(only2.errors.includes('ready child mismatch'), true)
})

test('a missing, zero, or boolean required core pid fails the ledger', () => {
  const runId = 'run-pid'
  const text = smoke.ledgerLine(coreIdentity(runId, 1, 71)) + '\n' + smoke.ledgerLine(coreIdentity(runId, 2, 72))
  for (const pids of [[71, 0], [71, undefined], [true, 72], ['1', 72]]) {
    const result = smoke.reconcileLedger([], text, runId, { pids, requireAll: true })
    assert.equal(result.errors.includes('required core pid invalid'), true, JSON.stringify(pids))
  }
  function rewritten(field, value) {
    const row = JSON.parse(smoke.ledgerLine(coreIdentity(runId, 1, 71)))
    row[field] = value
    return JSON.stringify(row)
  }
  const boolPid = smoke.reconcileLedger([], rewritten('pid', true), runId, { pids: [71], requireAll: true })
  assert.equal(boolPid.errors.includes('ledger pid'), true)
  const textPid = smoke.reconcileLedger([], rewritten('pid', '1'), runId, { pids: [71], requireAll: true })
  assert.equal(textPid.errors.includes('ledger pid'), true)
  const boolGen = smoke.reconcileLedger([], rewritten('generation', true), runId, { pids: [71], requireAll: true })
  assert.equal(boolGen.errors.includes('ledger generation'), true)
})

test('a final-only generation and its host with a changed command are not killed', async () => {
  const runId = 'run-final-reuse'
  const electron = electronIdentity(runId, 80)
  const late = coreIdentity(runId, 1, 81)
  const tracked = [electron]
  const killed = []
  const result = await smoke.teardownSmokeRun({
    tracked,
    host: [electron],
    runId,
    readyChild: 81,
    reportChild: 81,
    requireAll: true,
    readLedger() { return smoke.ledgerLine(late) },
    query(item) {
      return { kind: 'row', pid: item.pid, startTime: item.startTime, command: 'unrelated-helper' }
    },
    kill(pid) { killed.push(pid) },
  })
  assert.deepEqual(killed, [])
  assert.deepEqual(result.ledgerErrors, [])
  assert.equal(result.hostClear.ok, false)
  assert.deepEqual(result.hostClear.reused, [80])
  assert.deepEqual(result.hostClear.killed, [])
  assert.equal(result.coreClear.ok, false)
  assert.deepEqual(result.coreClear.reused, [81])
  assert.deepEqual(result.coreClear.killed, [])
  const outcome = smoke.finishOwned({
    settled: { ok: true },
    finallyClear: {
      ok: result.hostClear.ok === true && result.coreClear.ok === true && result.ledgerErrors.length === 0,
      killed: [],
    },
    ledgerErrors: result.ledgerErrors,
  })
  assert.equal(outcome.ok, false)
})

test('a core token shortened from the staged path fails the first read and a reread', () => {
  const runId = 'run-token'
  const full = '/tmp/tt-slice2-r2-electron-abc/tongtou-' + runId
  const short = 'tongtou-' + runId
  const command = full + ' desktop-core'
  function row(token) {
    return {
      role: 'core',
      generation: 1,
      pid: 91,
      startTime: 'Thu Dec 25 04:10:01 2026',
      command,
      smokeId: runId + '-core-1',
      runId,
      token,
      verified: true,
      handle: null,
    }
  }
  const spec = { pids: [91], requireAll: true }
  const shortened = smoke.reconcileLedger([], smoke.ledgerLine(row(short)), runId, spec, full)
  assert.equal(shortened.errors.includes('ledger token'), true)
  assert.equal(shortened.tracked.filter((item) => item.role === 'core').length, 0)
  const held = []
  const adopted = smoke.reconcileLedger(held, smoke.ledgerLine(row(full)), runId, spec, full)
  assert.deepEqual(adopted.errors, [])
  const reread = smoke.reconcileLedger(held, smoke.ledgerLine(row(full)), runId, spec, full)
  assert.deepEqual(reread.errors, [])
  assert.equal(held.filter((item) => item.token === full).length, 1)
  const changed = smoke.reconcileLedger(held, smoke.ledgerLine(row(short)), runId, spec)
  assert.equal(changed.errors.includes('ledger duplicate generation'), true)
  assert.equal(held.filter((item) => item.token === short).length, 0)
  const bound = smoke.reconcileLedger(held, smoke.ledgerLine(row(short)), runId, spec, full)
  assert.equal(bound.errors.includes('ledger token'), true)
  assert.equal(held.filter((item) => item.role === 'core').length, 1)
})
