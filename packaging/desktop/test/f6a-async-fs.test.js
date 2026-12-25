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
  const out = await env.sanitizeEnv({
    HOME: '/tmp/home',
    PATH: '/tmp/untrusted-async',
    TONGTOU_DESKTOP_MANAGED_LOOPBACK: '0',
  }, 'darwin')
  assert.equal(out[env.MANAGED_LOOPBACK], '1')
  assert.equal(out.NO_PROXY, env.PROXY_BYPASS)
  assert.equal(out.PATH.includes('/tmp/untrusted-async'), false)
  assert.equal(out.PATH.includes('/usr/bin'), true)
})
