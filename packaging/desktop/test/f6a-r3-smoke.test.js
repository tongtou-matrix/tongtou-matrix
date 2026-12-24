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
  const parsed = smoke.parsePsText('77 Thu Dec 25 04:10:01 2026 /tmp/tongtou-same-path --tongtou-smoke-id=smoke-77')
  assert.equal(parsed.pid, 77)
  assert.equal(parsed.startTime, 'Thu Dec 25 04:10:01 2026')
  assert.equal(smoke.sameInstance(entry, parsed), true)
  assert.equal(smoke.sameInstance(
    { pid: 77, startTime: 'Thu Dec 25 05:00:00 2026', smokeId: 'smoke-77' },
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
    [{ pid: 30, startTime: 'T1', smokeId: 'ours', handle: { exitCode: null, signalCode: null } }],
    () => signaled,
    (pid) => killed.push(pid),
  )
  assert.equal(failedQuery.ok, false)
  assert.equal(failedQuery.natural.record.queryError, signaled.error)
  assert.deepEqual(failedQuery.cleared.killed, [])
  assert.deepEqual(killed, [])
  const missed = await smoke.settleOwned(
    [{ pid: 13, startTime: 'T1', smokeId: 'ours', handle: { exitCode: null, signalCode: null } }],
    () => ({ kind: 'gone' }),
    (pid) => killed.push(pid),
  )
  assert.equal(missed.natural.record.queryError, 'ps missed a live handle')
  assert.deepEqual(killed, [])

  const owned = [{ pid: 10, startTime: 'T1', smokeId: '/tmp/tongtou-same-path', handle: null }]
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
    [{ pid: 11, startTime: 'T1', smokeId: 'smoke-11', handle: null }],
    (item) => stuck.get(item.pid) || { kind: 'gone' },
    () => { throw new Error('kill failed') },
  )
  assert.equal(stopFail.ok, false)
  assert.deepEqual(stopFail.killed, [])
  assert.match(stopFail.stopError, /kill failed/)
  assert.throws(() => smoke.stopPid(2147483647), (err) => err && err.code === 'ESRCH')
})
