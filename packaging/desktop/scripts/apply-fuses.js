'use strict'

const fs = require('fs')
const path = require('path')

const REQUIRED = Object.freeze({
  RunAsNode: 'off',
  EnableCookieEncryption: 'on',
  EnableNodeOptionsEnvironmentVariable: 'off',
  EnableNodeCliInspectArguments: 'off',
  EnableEmbeddedAsarIntegrityValidation: 'on',
  OnlyLoadAppFromAsar: 'on',
  LoadBrowserProcessSpecificV8Snapshot: 'off',
  GrantFileProtocolExtraPrivileges: 'off',
})

const FUSE_ON = 0x31
const FUSE_OFF = 0x30
const SENTINEL = Buffer.from('dL7pKGdnNz796PbbjQWNKmHXBZaB9tsX')
const slots = Object.keys(REQUIRED)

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

// The API reads just one sentinel. Bind every wire to its own Mach-O slice.
function sliceRanges(data) {
  const magic = data.length >= 4 && data.readUInt32BE(0)
  if (magic !== 0xcafebabe && magic !== 0xcafebabf) return [[0, data.length]]
  const wide = magic === 0xcafebabf
  const size = wide ? 32 : 20
  if (data.length < 8 + 2 * size || data.readUInt32BE(4) !== 2) throw new Error('invalid universal fuse header')
  const field = (pos) => wide ? Number(data.readBigUInt64BE(pos)) : data.readUInt32BE(pos)
  const ranges = [8, 8 + size].map((base) => {
    const start = field(base + 8)
    const end = start + field(base + (wide ? 16 : 12))
    if (start < 8 + 2 * size || end <= start || end > data.length) throw new Error('invalid fuse slice')
    return [start, end]
  }).sort((a, b) => a[0] - b[0])
  if (ranges[0][1] > ranges[1][0]) throw new Error('overlapping fuse slices')
  return ranges
}

function readWires(binaryPath) {
  const file = require('@electron/fuses').pathToFuseFile(binaryPath)
  const data = fs.readFileSync(file)
  const ranges = sliceRanges(data)
  const wires = []
  for (let at = data.indexOf(SENTINEL); at >= 0; at = data.indexOf(SENTINEL, at + 1)) {
    const header = at + SENTINEL.length
    const count = data[header + 1]
    if (data[header] !== 1 || (count !== 8 && count !== 9)) throw new Error('unexpected fuse header')
    const range = ranges[wires.length]
    if (!range || at < range[0] || header + 2 + count > range[1]) throw new Error('misplaced fuse sentinel')
    const wire = data.subarray(header + 2, header + 2 + count)
    if (wire.length !== count || wire.some((bit) => bit !== FUSE_ON && bit !== FUSE_OFF)) {
      throw new Error('truncated, removed or invalid fuse slot')
    }
    wires.push(Buffer.from(wire))
  }
  if (!wires.length) throw new Error('missing fuse sentinel')
  if (wires.length !== ranges.length) throw new Error('unexpected fuse sentinel count')
  return wires
}

function checkSlots(wire, fuses) {
  for (const [index, name] of slots.entries()) {
    const expect = fuses[name] === 'on' ? FUSE_ON : FUSE_OFF
    if (wire[index] !== expect) throw new Error('fuse readback mismatch: ' + name)
  }
}

async function verifyFuses(binaryPath, fuses, api, before) {
  checkSlots(await api.getCurrentFuseWire(binaryPath), fuses)
  const wires = readWires(binaryPath)
  if (before && before.length !== wires.length) throw new Error('fuse sentinel count changed')
  for (const [i, wire] of wires.entries()) {
    checkSlots(wire, fuses)
    // Electron 45.8.2 also ships WasmTrapHandlers, outside the eight policy bits.
    if (before && wire[8] !== before[i][8]) throw new Error('WasmTrapHandlers changed')
  }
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
  for (const [index, name] of slots.entries()) {
    if (api.FuseV1Options[name] !== index) throw new Error('fuse api slot mismatch: ' + name)
    cfg[index] = fuses[name] === 'on'
  }
  const before = readWires(binaryPath)
  await api.flipFuses(binaryPath, cfg)
  await verifyFuses(binaryPath, fuses, api, before)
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

module.exports = { REQUIRED, FUSE_ON, FUSE_OFF, loadFuses, applyFuses, verifyFuses, loadElectronFuses }
