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
  assert.doesNotThrow(() => smoke.confirmAck(sse, { status: 200, body, requestBody }))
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

test('production main loaded by an electron stand-in writes nothing and still relaunches', () => {
  const source = fs.readFileSync(path.join(root, 'scripts', 'e2e-macos-smoke.js'), 'utf8')
  assert.equal(source.includes('pgrep'), false)
  const report = path.join(os.tmpdir(), 'f6a-standin-report-' + process.pid)
  fs.rmSync(report, { force: true })
  const loaded = smoke.loadProductionMain({
    TONGTOU_E2E_REPORT: report,
    TONGTOU_E2E_MODE: 'full',
    TONGTOU_BIN: '/tmp/not-the-packaged-bin',
  })
  assert.equal(loaded.reportExists, false)
  assert.equal(fs.existsSync(report), false)
  assert.deepEqual(loaded.exits, [])
  assert.deepEqual(loaded.relaunches, [{ args: ['--restored'] }])
})

test('smoke cleanup spares a same-path peer, records query failure, and stays failed after the kill', () => {
  const bin = '/tmp/tongtou-same-path'
  const world = new Map([
    [10, { identity: 'ours', path: bin }],
    [20, { identity: 'peer', path: bin }],
  ])
  const killed = []
  const query = (pid) => {
    if (pid === 20) throw new Error('peer must not be queried')
    return world.get(pid) || null
  }
  const settled = smoke.settleOwned(
    [{ pid: 10, identity: 'ours', path: bin }],
    query,
    (pid) => {
      killed.push(pid)
      world.delete(pid)
    },
  )
  assert.equal(settled.ok, false)
  assert.deepEqual(killed, [10])
  assert.equal(world.has(20), true)
  assert.equal(settled.cleared.ok, true)
  const failedQuery = smoke.settleOwned(
    [{ pid: 30, identity: 'ours', path: bin }],
    () => { throw new Error('ps failed') },
    (pid) => killed.push(pid),
  )
  assert.equal(failedQuery.ok, false)
  assert.equal(failedQuery.natural.record.queryError, 'ps failed')
  assert.deepEqual(killed, [10])
  assert.equal(failedQuery.cleared.killed.length, 0)
})
