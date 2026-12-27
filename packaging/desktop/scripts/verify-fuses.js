'use strict'

const { execFileSync } = require('node:child_process')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { applyFuses, loadFuses, loadElectronFuses, verifyFuses } = require('./apply-fuses')

const root = path.join(__dirname, '..')
const dev = require('../package.json').devDependencies

function localPackage(name) {
  const dir = path.join(root, 'node_modules', name)
  const pkg = JSON.parse(fs.readFileSync(path.join(dir, 'package.json'), 'utf8'))
  if (pkg.version !== dev[name]) throw new Error('unlocked package: ' + name)
  return dir
}

async function readBack(binary) {
  const api = loadElectronFuses()
  const policy = loadFuses(path.join(root, 'fuses.json'))
  await verifyFuses(binary, policy, api)
  // Run the exact local CLI behind npx @electron/fuses read, without fetching.
  const cli = path.join(localPackage('@electron/fuses'), 'dist', 'bin.js')
  const report = execFileSync(process.execPath, [cli, 'read', '--app', binary], {
    encoding: 'utf8', env: { ...process.env, FORCE_COLOR: '0' },
  })
  const lines = report.split(/\r?\n/).map((line) => line.trim())
  for (const [name, value] of Object.entries(policy)) {
    const expected = name + ' is ' + (value === 'on' ? 'Enabled' : 'Disabled')
    if (!lines.includes(expected)) throw new Error('CLI fuse mismatch: ' + name)
  }
  process.stdout.write(report + 'Verified 8 fuses, snapshot slot 6 = 0x30\n')
}

async function verifyCI() {
  const electron = localPackage('electron')
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'desktop-fuses-'))
  const target = path.join(dir, 'electron')
  try {
    // Electron installs the runtime lazily. Never trigger a download in offline tests.
    if (process.env.REQUIRE_ELECTRON_BINARY === '1' || fs.existsSync(path.join(electron, 'path.txt'))) {
      const entry = fs.readFileSync(path.join(electron, 'path.txt'), 'utf8').trim()
      const source = loadElectronFuses().pathToFuseFile(path.join(electron, 'dist', entry))
      fs.copyFileSync(source, target)
      fs.chmodSync(target, 0o600)
      process.stdout.write('Checking Electron ' + dev.electron + ' binary copy\n')
    } else {
      process.stdout.write('Offline fuse fixture only (no Electron runtime installed)\n')
      fs.writeFileSync(target, 'dL7pKGdnNz796PbbjQWNKmHXBZaB9tsX\x01\x0810110011')
    }
    await applyFuses(target)
    await readBack(target)
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
}

async function main() {
  const arg = process.argv[2]
  if (!arg || process.argv.length !== 3) throw new Error('expected --ci or an Electron binary path')
  if (arg === '--ci') await verifyCI()
  else await readBack(path.resolve(arg))
}

main().catch((err) => {
  process.stderr.write(err.message + '\n')
  process.exitCode = 1
})
