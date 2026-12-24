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
  const gap = smoke.noteAck(sse, { status: 200, body: missing, requestBody })
  assert.equal(gap.ack_bytes_echo_gap, true)
  assert.throws(() => smoke.confirmAck(sse, { status: 200, body: missing, requestBody }), /acked bytes missing/)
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
  const parsed = smoke.parsePsText('77 Thu Dec 25 04:10:01 2026 /tmp/tongtou-same-path --tongtou-smoke-id=smoke-77')
  assert.equal(parsed.pid, 77)
  assert.equal(parsed.startTime, 'Thu Dec 25 04:10:01 2026')
  assert.equal(smoke.sameInstance(entry, parsed), true)
  assert.equal(smoke.sameInstance(
    { pid: 77, startTime: 'Thu Dec 25 05:00:00 2026', smokeId: 'smoke-77', verified: true },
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
    [{ pid: 30, startTime: 'T1', smokeId: 'ours', verified: true, handle: { exitCode: null, signalCode: null } }],
    () => signaled,
    (pid) => killed.push(pid),
  )
  assert.equal(failedQuery.ok, false)
  assert.equal(failedQuery.natural.record.queryError, signaled.error)
  assert.deepEqual(failedQuery.cleared.killed, [])
  assert.deepEqual(killed, [])
  const missed = await smoke.settleOwned(
    [{ pid: 13, startTime: 'T1', smokeId: 'ours', verified: true, handle: { exitCode: null, signalCode: null } }],
    () => ({ kind: 'gone' }),
    (pid) => killed.push(pid),
  )
  assert.equal(missed.natural.record.queryError, 'ps missed a live handle')
  assert.deepEqual(killed, [])

  const owned = [{ pid: 10, startTime: 'T1', smokeId: '/tmp/tongtou-same-path', verified: true, handle: null }]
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
    [{ pid: 11, startTime: 'T1', smokeId: 'smoke-11', verified: true, handle: null }],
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
  smoke.noteSpawn(ledger, live, 'core-57', () => ({ kind: 'row', pid: 57, startTime: 'T-live', command: '/tmp/tongtou desktop-core' }))
  assert.equal(fs.existsSync(ready), false)
  assert.equal(ledger[0].handle, live)
  assert.equal(ledger[0].startTime, 'T-live')
  assert.equal(ledger[0].verified, true)
  const dead = { pid: 56, exitCode: 1, signalCode: null }
  let sampled = 0
  smoke.noteSpawn(ledger, dead, 'core-56', () => {
    sampled += 1
    return { kind: 'row', pid: 56, startTime: 'T-reuse', command: '/tmp/tongtou desktop-core' }
  })
  assert.equal(sampled, 0)
  assert.equal(ledger[1].startTime, '')
  assert.equal(ledger[1].verified, false)
  const passed = []
  smoke.adoptLedger(passed, smoke.ledgerLine(ledger[0]) + '\n' + smoke.ledgerLine(ledger[1]) + '\n')
  assert.equal(passed[0].handle, null)
  assert.equal(passed[0].startTime, 'T-live')
  assert.equal(passed[1].verified, false)
  assert.equal(passed.some((item) => item.pid === 999), false)
  const killed = []
  const cleared = await smoke.forceClearOwned(
    [passed[1]],
    () => ({ kind: 'row', pid: 56, startTime: 'T-reuse', command: '/tmp/tongtou desktop-core' }),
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
  const sample = (item) => ({ kind: 'row', pid: item.pid, startTime: 'G' + item.pid, command: '/tmp/tongtou desktop-core' })
  smoke.noteSpawn(gens, nextHandle(), 'core-gen-1', sample)
  smoke.noteSpawn(gens, nextHandle(), 'core-gen-2', sample)
  assert.deepEqual(gens.map((item) => item.pid), [201, 202])
  assert.deepEqual(gens.map((item) => item.smokeId), ['core-gen-1', 'core-gen-2'])
  assert.equal(gens.every((item) => item.verified === true && item.startTime && item.handle), true)
  const outer = []
  smoke.adoptLedger(outer, gens.map((item) => smoke.ledgerLine(item)).join('\n') + '\n')
  assert.deepEqual(outer.map((item) => [item.pid, item.startTime, item.smokeId, item.verified, item.handle]), [
    [201, 'G201', 'core-gen-1', true, null],
    [202, 'G202', 'core-gen-2', true, null],
  ])
})

test('a same-path pid reuse seen by the first cleanup query is not killed', async () => {
  const tracked = []
  const handle = { pid: 55, exitCode: null, signalCode: null }
  smoke.noteSpawn(tracked, handle, 'core-55', () => ({ kind: 'row', pid: 55, startTime: 'T-create', command: '/tmp/tongtou desktop-core' }))
  assert.equal(tracked[0].startTime, 'T-create')
  assert.equal(tracked[0].verified, true)
  const killed = []
  const settled = await smoke.settleOwned(
    tracked,
    () => ({ kind: 'row', pid: 55, startTime: 'T-reuse', command: '/tmp/tongtou desktop-core' }),
    (pid) => killed.push(pid),
  )
  assert.deepEqual(killed, [])
  assert.deepEqual(settled.natural.record.reused, [55])
  assert.equal(settled.ok, false)
  assert.deepEqual(settled.cleared.killed, [])
})

test('the first cleanup failure still clears the later owned process', async () => {
  const killed = []
  const world = new Map([[2, { kind: 'row', pid: 2, startTime: 'B' }]])
  const settled = await smoke.settleOwned(
    [
      { pid: 1, startTime: 'A', smokeId: 'core-a', verified: true, handle: null },
      { pid: 2, startTime: 'B', smokeId: 'core-b', verified: true, handle: null },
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
  const direct = new Map([[4, { kind: 'row', pid: 4, startTime: 'D' }]])
  const cleared = await smoke.forceClearOwned(
    [
      { pid: 3, startTime: 'C', smokeId: 'core-c', verified: true, handle: null },
      { pid: 4, startTime: 'D', smokeId: 'core-d', verified: true, handle: null },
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
