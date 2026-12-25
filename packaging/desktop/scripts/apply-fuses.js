'use strict'

const fs = require('fs')
const path = require('path')

const REQUIRED = Object.freeze({
  RunAsNode: 'off',
  EnableNodeOptionsEnvironmentVariable: 'off',
  EnableNodeCliInspectArguments: 'off',
  EnableCookieEncryption: 'on',
  EnableEmbeddedAsarIntegrityValidation: 'on',
  OnlyLoadAppFromAsar: 'on',
  LoadBrowserProcessSpecificV8Snapshot: 'off',
  GrantFileProtocolExtraPrivileges: 'off',
})

const FUSE_ON = 0x31
const FUSE_OFF = 0x30

function loadFuses(file) {
  const raw = JSON.parse(fs.readFileSync(file, 'utf8'))
  const out = {}
  for (const [name, want] of Object.entries(REQUIRED)) {
    if (raw[name] !== want) throw new Error('fuse ' + name + ' must be ' + want)
    out[name] = want
  }
  const extra = Object.keys(raw).filter((name) => !Object.prototype.hasOwnProperty.call(REQUIRED, name))
  if (extra.length) throw new Error('unknown fuse ' + extra.join(','))
  return Object.freeze(out)
}

function loadElectronFuses(loader) {
  const load = typeof loader === 'function' ? loader : require
  let mod
  try {
    mod = load('@electron/fuses')
  } catch {
    throw new Error('refuse to pack: @electron/fuses is not available')
  }
  if (!mod || typeof mod.flipFuses !== 'function' || typeof mod.getCurrentFuseWire !== 'function' ||
      !mod.FuseV1Options || !mod.FuseVersion) {
    throw new Error('refuse to pack: @electron/fuses readback api missing')
  }
  return mod
}

async function applyFuses(binaryPath, file, deps = {}) {
  const fuses = loadFuses(file || path.join(__dirname, '..', 'fuses.json'))
  if (!binaryPath || !fs.existsSync(binaryPath)) {
    throw new Error('electron binary path required to flip fuses')
  }
  const api = deps.api || loadElectronFuses(deps.load)
  const cfg = {
    version: api.FuseVersion.V1,
    resetAdHocDarwinSignature: process.platform === 'darwin',
  }
  for (const [name, want] of Object.entries(fuses)) {
    const index = api.FuseV1Options[name]
    if (typeof index !== 'number') throw new Error('fuse api missing ' + name)
    cfg[index] = want === 'on'
  }
  await api.flipFuses(binaryPath, cfg)
  const readback = await api.getCurrentFuseWire(binaryPath)
  for (const [name, want] of Object.entries(fuses)) {
    const got = readback[api.FuseV1Options[name]]
    const expect = want === 'on' ? FUSE_ON : FUSE_OFF
    if (got !== expect) throw new Error('fuse readback mismatch: ' + name)
  }
  return { binaryPath, fuses }
}

if (require.main === module) {
  const binary = process.argv[2]
  applyFuses(binary).then(
    (result) => process.stdout.write(JSON.stringify(result.fuses) + '\n'),
    (err) => {
      process.stderr.write(String(err && err.message ? err.message : err) + '\n')
      process.exitCode = 1
    },
  )
}

module.exports = { REQUIRED, FUSE_ON, FUSE_OFF, loadFuses, applyFuses, loadElectronFuses }
