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
  LoadBrowserProcessSpecificV8Snapshot: 'on',
  GrantFileProtocolExtraPrivileges: 'off',
})

function loadFuses(file) {
  const raw = JSON.parse(fs.readFileSync(file, 'utf8'))
  const out = {}
  for (const [name, want] of Object.entries(REQUIRED)) {
    if (raw[name] !== want) {
      throw new Error('fuse ' + name + ' must be ' + want)
    }
    out[name] = want
  }
  const extra = Object.keys(raw).filter((name) => !Object.prototype.hasOwnProperty.call(REQUIRED, name))
  if (extra.length) {
    throw new Error('unknown fuse ' + extra.join(','))
  }
  return Object.freeze(out)
}

function applyFuses(binaryPath, file) {
  const fuses = loadFuses(file || path.join(__dirname, '..', 'fuses.json'))
  if (!binaryPath) {
    throw new Error('electron binary path required to flip fuses')
  }
  return { binaryPath, fuses }
}

if (require.main === module) {
  const cfg = loadFuses(path.join(__dirname, '..', 'fuses.json'))
  process.stdout.write(JSON.stringify(cfg) + '\n')
}

module.exports = { REQUIRED, loadFuses, applyFuses }
