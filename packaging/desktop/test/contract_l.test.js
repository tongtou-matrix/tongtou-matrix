'use strict'

const assert = require('assert')
const crypto = require('crypto')
const { spawnSync } = require('child_process')
const fs = require('fs')
const os = require('os')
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

function goRootFrom(start) {
  const fromEnv = typeof process.env.TONGTOU_GO_ROOT === 'string' ? process.env.TONGTOU_GO_ROOT.trim() : ''
  if (fromEnv) return fromEnv
  let dir = start
  for (let i = 0; i < 8; i += 1) {
    if (fs.existsSync(path.join(dir, 'go.mod'))) return dir
    const parent = path.dirname(dir)
    if (parent === dir) break
    dir = parent
  }
  return ''
}

function categoryOf(err, kind) {
  const msg = String(err && err.message || err)
  if (kind === 'init') {
    const mark = 'init frame rejected: '
    return msg.startsWith(mark) ? msg.slice(mark.length) : msg
  }
  if (msg.includes('trailing')) return 'trailing'
  if (msg === 'tcp fallback refused') return 'transport'
  if (msg.includes(': null')) return 'null'
  if (msg.includes('endpoint') || msg.includes('missing')) return 'endpoint'
  if (msg.includes('ready frame rejected')) return 'version'
  return msg
}

test('contract l golden frames accept and reject together', { timeout: 240000 }, () => {
  const fixture = path.join(__dirname, 'fixtures', 'contract_l_golden.json')
  const raw = fs.readFileSync(fixture, 'utf8')
  assert.equal(raw.includes('abababababababab'), false)
  assert.equal(raw.includes('__SYNTHETIC_TOKEN_64HEX__'), true)
  assert.equal(raw.includes('__SYNTHETIC_TOKEN_SHORT__'), true)
  assert.equal(/bootstrap_token\\":\\"[0-9a-fA-F]{8,}/.test(raw), false)
  const doc = JSON.parse(raw)
  assert.equal(doc.proto_ver, 'desktop-core.v1')
  assert.equal(doc.token_seed, 'synthetic-contract-l')
  const token = crypto.createHash('sha256').update(doc.token_seed).digest('hex')
  assert.match(token, /^[0-9a-f]{64}$/)
  assert.equal(raw.includes(token), false)
  const seen = new Set()
  for (const item of doc.cases) {
    seen.add(item.name)
    const line = item.line.split('__SYNTHETIC_TOKEN_64HEX__').join(token).split('__SYNTHETIC_TOKEN_SHORT__').join(doc.token_short)
    if (item.kind === 'init') {
      if (item.expect === 'accept') {
        const frame = mtls.parseBootstrapFrame(line)
        const rawFrame = JSON.parse(line)
        assert.deepEqual(Object.keys(frame).sort(), ['bootstrap_token', 'client_pubkey_pem', 'parent_pid', 'proto_ver'])
        assert.equal(frame.proto_ver, 'desktop-core.v1')
        assert.equal(frame.parent_pid, doc.init_parent_pid)
        assert.equal(frame.bootstrap_token, token)
        assert.equal(frame.client_pubkey_pem, rawFrame.client_pubkey_pem)
        assert.equal(frame.client_pubkey_pem.includes('BEGIN PUBLIC KEY'), true)
      } else {
        assert.throws(() => mtls.parseBootstrapFrame(line), (err) => categoryOf(err, 'init') === item.error)
      }
      continue
    }
    if (item.kind !== 'ready') throw new Error('unknown case ' + item.name)
    if (item.expect === 'accept') {
      const frame = mtls.parseReadyFrame(line)
      const rawFrame = JSON.parse(line)
      assert.equal(frame.status, 'READY')
      assert.equal(frame.proto_ver, 'desktop-core.v1')
      assert.equal(frame.transport, rawFrame.transport)
      assert.equal(frame.endpoint, rawFrame.endpoint)
      assert.equal(frame.server_name, 'tongtou-core.internal')
      for (const field of ['root_ca_cert_pem', 'root_ca_spki_sha256', 'server_cert_pem', 'server_cert_fingerprint', 'signed_client_cert_pem']) {
        assert.equal(frame[field], rawFrame[field])
        assert.equal(frame[field].length > 0, true)
      }
      if (item.endpoint_bytes) assert.equal(Buffer.byteLength(frame.endpoint), item.endpoint_bytes)
      if (item.keep) assert.equal(frame[item.keep], item.keep_value)
    } else {
      assert.throws(() => mtls.parseReadyFrame(line), (err) => categoryOf(err, 'ready') === item.error)
    }
  }
  for (const name of required) assert.equal(seen.has(name), true, name)
  assert.equal(doc.cases.length, required.length)
  const built = mtls.buildBootstrapFrame()
  const encoded = mtls.bootstrapLine(built)
  const decoded = mtls.parseBootstrapFrame(encoded)
  assert.equal(encoded.endsWith('\n'), true)
  assert.equal(decoded.proto_ver, built.frame.proto_ver)
  assert.equal(decoded.parent_pid, built.frame.parent_pid)
  assert.equal(decoded.bootstrap_token, built.frame.bootstrap_token)
  assert.equal(decoded.client_pubkey_pem, built.frame.client_pubkey_pem)
  assert.equal(decoded.bootstrap_token.length, 64)
  const root = goRootFrom(__dirname)
  if (process.env.CONTRACT_L_REQUIRE_GO === '1' && !root) throw new Error('TONGTOU_GO_ROOT or go.mod required')
  if (!root) return
  const readyFile = path.join(os.tmpdir(), 'contract-l-ready-' + process.pid + '.json')
  const mtlsJS = path.resolve(__dirname, '../dist/main/mtls_client.js')
  try {
    const result = spawnSync('go', ['test', '-count=1', './internal/ipc/', '-run', 'TestContractLGolden'], {
      cwd: root,
      encoding: 'utf8',
      timeout: 180000,
      env: Object.assign({}, process.env, {
        CONTRACT_L_MTLS_JS: mtlsJS,
        CONTRACT_L_READY_FILE: readyFile,
      }),
    })
    assert.equal(result.status, 0, (result.stdout || '') + (result.stderr || ''))
    const ready = mtls.parseReadyFrame(fs.readFileSync(readyFile, 'utf8'))
    assert.equal(ready.status, 'READY')
    assert.equal(ready.proto_ver, 'desktop-core.v1')
    assert.equal(ready.transport, 'uds')
    assert.equal(ready.endpoint, '/tmp/tongtou.sock')
    assert.equal(ready.server_name, 'tongtou-core.internal')
    assert.equal(ready.root_ca_cert_pem, 'ca')
  } finally {
    fs.rmSync(readyFile, { force: true })
  }
})
