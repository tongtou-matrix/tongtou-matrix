'use strict'

const assert = require('assert')
const fs = require('fs')
const path = require('path')
const test = require('node:test')

const mtls = require('../dist/main/mtls_client')

const required = [
  'init-ok',
  'init-unknown',
  'init-trailing',
  'init-missing',
  'init-null',
  'init-version',
  'init-token',
  'init-pubkey',
  'ready-uds',
  'ready-uds-100',
  'ready-uds-101',
  'ready-pipe',
  'ready-missing',
  'ready-null',
  'ready-extra',
  'ready-version',
  'ready-tcp',
  'ready-trailing',
]

test('contract l golden frames accept and reject together', () => {
  const doc = JSON.parse(fs.readFileSync(path.join(__dirname, 'fixtures', 'contract_l_golden.json'), 'utf8'))
  assert.equal(doc.proto_ver, 'desktop-core.v1')
  const seen = new Set()
  for (const item of doc.cases) {
    seen.add(item.name)
    if (item.kind === 'init') {
      if (item.expect === 'accept') {
        const frame = mtls.parseBootstrapFrame(item.line)
        assert.deepEqual(Object.keys(frame).sort(), ['bootstrap_token', 'client_pubkey_pem', 'parent_pid', 'proto_ver'])
        assert.equal(frame.proto_ver, 'desktop-core.v1')
        assert.equal(frame.parent_pid, doc.init_parent_pid)
      } else {
        assert.throws(() => mtls.parseBootstrapFrame(item.line))
      }
      continue
    }
    if (item.kind !== 'ready') throw new Error('unknown case ' + item.name)
    if (item.expect === 'accept') {
      const frame = mtls.parseReadyFrame(item.line)
      assert.equal(frame.status, 'READY')
      assert.equal(frame.proto_ver, 'desktop-core.v1')
      assert.equal(frame.transport === 'uds' || frame.transport === 'pipe', true)
      if (item.endpoint_bytes) assert.equal(Buffer.byteLength(frame.endpoint), item.endpoint_bytes)
      if (item.keep) assert.equal(frame[item.keep], item.keep_value)
    } else {
      assert.throws(() => mtls.parseReadyFrame(item.line))
    }
  }
  for (const name of required) assert.equal(seen.has(name), true, name)
  assert.equal(doc.cases.length, required.length)
})
