'use strict'

const assert = require('node:assert/strict')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { test } = require('node:test')
const api = require('@electron/fuses')
const { applyFuses, verifyFuses, REQUIRED } = require('../scripts/apply-fuses')
const afterPack = require('../scripts/after-pack')
const { configureWaylandIME } = require('../dist/main/env_sanitize.js')

const sentinel = 'dL7pKGdnNz796PbbjQWNKmHXBZaB9tsX'
const header = sentinel + '\x01\x08'
const policy = '01001100'

function tempDir(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'desktop-release-'))
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }))
  return dir
}

test('afterPack writes all eight policy slots and preserves the ninth before Linux staging', async (t) => {
  const out = tempDir(t)
  const binary = path.join(out, 'tongtou-matrix')
  const prefix = sentinel + '\x01\x09'
  fs.writeFileSync(binary, prefix + '101100111')
  await afterPack({
    appOutDir: out, electronPlatformName: 'linux',
    packager: { executableName: 'tongtou-matrix', appInfo: { sanitizedProductName: 'tongtou-matrix' } },
  })
  const data = fs.readFileSync(binary + '.real')
  assert.equal(data[prefix.length + 6], 0x30)
  assert.equal(data.toString(), prefix + policy + '1')
})

test('fuse gate rejects a missing sentinel, malformed slots and each changed bit', async (t) => {
  const binary = path.join(tempDir(t), 'electron')
  for (const input of ['no wire', header + '0100110', header + '010011r0', header + policy + header + policy,
    sentinel + '\x02\x08' + policy, sentinel + '\x01\x07' + policy]) {
    fs.writeFileSync(binary, input)
    await assert.rejects(applyFuses(binary), /sentinel|fuse/)
    assert.equal(fs.readFileSync(binary, 'utf8'), input)
  }
  for (let i = 0; i < policy.length; i++) {
    const changed = [...policy]
    changed[i] = policy[i] === '0' ? '1' : '0'
    fs.writeFileSync(binary, header + changed.join(''))
    await assert.rejects(verifyFuses(binary, REQUIRED, api), /fuse readback mismatch/)
  }
  fs.writeFileSync(binary, header + policy)
  await verifyFuses(binary, REQUIRED, api)
})

test('fuse gate checks the second universal slice independently of the API', async (t) => {
  const binary = path.join(tempDir(t), 'electron')
  for (const wide of [false, true]) {
    const fat = Buffer.alloc(384)
    fat.writeUInt32BE(wide ? 0xcafebabf : 0xcafebabe, 0)
    fat.writeUInt32BE(2, 4)
    for (const i of [0, 1]) {
      const pos = 16 + i * (wide ? 32 : 20)
      fat.writeUInt32BE(128 * (i + 1), pos + (wide ? 4 : 0))
      fat.writeUInt32BE(128, pos + (wide ? 12 : 4))
    }
    fat.write(header + policy, 128)
    fs.writeFileSync(binary, fat)
    await assert.rejects(verifyFuses(binary, REQUIRED, api), /sentinel count/)
    fat.write(header + policy, 192)
    fs.writeFileSync(binary, fat)
    await assert.rejects(verifyFuses(binary, REQUIRED, api), /misplaced/)
    fat.fill(0, 192)
    fat.write(header + '01001110', 256)
    fs.writeFileSync(binary, fat)
    await assert.rejects(verifyFuses(binary, REQUIRED, api), /LoadBrowserProcessSpecificV8Snapshot/)
    await applyFuses(binary)
    await verifyFuses(binary, REQUIRED, api)
  }
})

function ime(overrides = {}, existing = {}, version = '45.8.2', platform = 'linux') {
  const added = []
  const env = {
    LANG: 'zh_CN.UTF-8', XDG_SESSION_TYPE: 'wayland', WAYLAND_DISPLAY: 'wayland-0',
    TONGTOU_WAYLAND_IME: 'verified-45.8.2-v3', ...overrides,
  }
  configureWaylandIME(platform, env, version, {
    hasSwitch: (name) => Object.hasOwn(existing, name),
    getSwitchValue: (name) => existing[name] || '',
    appendSwitch: (...args) => added.push(args),
  })
  return added
}

test('Wayland IME requires a verified CJK session and respects opt-out and X11', () => {
  for (const input of [{ XDG_SESSION_TYPE: 'x11' }, { WAYLAND_DISPLAY: ' ' }, { LC_ALL: 'en_US' },
    { TONGTOU_WAYLAND_IME: undefined }, { TONGTOU_WAYLAND_IME: '1' }, { TONGTOU_WAYLAND_IME: 'off' }]) {
    assert.deepEqual(ime(input), [])
  }
  assert.deepEqual(ime({}, {}, '45.8.3'), [])
  assert.deepEqual(ime({}, {}, '45.8.2', 'darwin'), [])
  assert.deepEqual(ime({}, { 'ozone-platform': 'x11' }), [])
  assert.deepEqual(ime({}, { 'disable-wayland-ime': '' }), [])
  assert.deepEqual(ime({}, { 'wayland-text-input-version': '1' }), [])
  for (const LANG of ['zh_CN.UTF-8', 'ja_JP', 'ko_KR']) {
    assert.deepEqual(ime({ LANG }), [['enable-wayland-ime'], ['wayland-text-input-version', '3']])
  }
})
