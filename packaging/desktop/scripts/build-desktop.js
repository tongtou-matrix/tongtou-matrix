'use strict'

const { spawnSync } = require('child_process')
const crypto = require('crypto')
const fs = require('fs')
const path = require('path')

const root = path.join(__dirname, '..')
const tsc = path.join(root, 'node_modules', 'typescript', 'bin', 'tsc')
const approved = new Set([
  'main/allowlist.js',
  'main/app_forward.js',
  'main/bridge_host.js',
  'main/bridge_policy.js',
  'main/core_launch.js',
  'main/env_sanitize.js',
  'main/index.js',
  'main/lifecycle.js',
  'main/mtls_client.js',
  'preload/index.js',
  'allowlist.json',
])

function fail(message) {
  process.stderr.write(message + '\n')
  process.exit(1)
}

function assertHost() {
  if (process.versions.node !== '24.14.1') fail('node ' + process.versions.node)
  const npmExec = process.env.npm_execpath
  if (!npmExec) fail('npm_execpath missing')
  const npm = spawnSync(process.execPath, [npmExec, '--version'], { encoding: 'utf8' })
  if (npm.error || npm.signal || npm.status !== 0) fail('npm version check failed')
  if (String(npm.stdout || '').trim() !== '11.11.0') fail('npm ' + String(npm.stdout || '').trim())
}

function runChecked(command, args) {
  const result = spawnSync(command, args, { cwd: root, encoding: 'utf8' })
  if (result.error || result.signal || result.status !== 0) {
    process.stderr.write(result.stdout || '')
    process.stderr.write(result.stderr || '')
    if (result.error) process.stderr.write(String(result.error.message || result.error) + '\n')
    if (result.signal) process.stderr.write('signal ' + result.signal + '\n')
    process.exit(typeof result.status === 'number' && result.status !== 0 ? result.status : 1)
  }
  return result.stdout || ''
}

function runTsc(args) {
  if (!fs.existsSync(tsc)) fail('local typescript bin missing')
  return runChecked(process.execPath, [tsc, ...args])
}

function walkFiles(dir, base, out) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const rel = base ? base + '/' + entry.name : entry.name
    const full = path.join(dir, entry.name)
    if (entry.isDirectory()) walkFiles(full, rel, out)
    else out.push(rel)
  }
  return out
}

function listFiles(project) {
  return runTsc(['-p', project, '--listFilesOnly']).split(/\r?\n/).filter(Boolean)
}

function main() {
  assertHost()
  if (!fs.existsSync(tsc)) fail('local typescript bin missing')
  fs.rmSync(path.join(root, 'dist'), { recursive: true, force: true })
  runTsc(['-p', 'tsconfig.main.json'])
  runTsc(['-p', 'tsconfig.preload.json'])
  const produced = walkFiles(path.join(root, 'dist'), '', [])
  for (const rel of produced) {
    if (!approved.has(rel) || rel.endsWith('.map')) fail('unexpected dist file ' + rel)
  }
  const sourceAllow = fs.readFileSync(path.join(root, 'allowlist.json'))
  const destAllow = path.join(root, 'dist', 'allowlist.json')
  fs.writeFileSync(destAllow, sourceAllow)
  const hash = (buf) => crypto.createHash('sha256').update(buf).digest('hex')
  if (hash(sourceAllow) !== hash(fs.readFileSync(destAllow))) fail('allowlist sha256 mismatch')
  const afterCopy = walkFiles(path.join(root, 'dist'), '', [])
  if (afterCopy.length !== approved.size || afterCopy.some((rel) => !approved.has(rel))) {
    fail('dist file set mismatch: ' + afterCopy.join(','))
  }
  const mainFiles = listFiles('tsconfig.main.json')
  const preloadFiles = listFiles('tsconfig.preload.json')
  for (const file of mainFiles) {
    if (file.includes('/negative/') || file.includes('\\negative\\')) fail('main list includes a negative fixture')
  }
  for (const file of preloadFiles) {
    const norm = file.replace(/\\/g, '/')
    if (norm.includes('/src/main/') || norm.includes('/negative/') || norm.includes('/@types/node/')) {
      fail('preload list includes a forbidden file ' + file)
    }
  }
  for (const script of ['assert-preload.js', 'check-no-escape-hatches.js', 'run-negative-gates.js']) {
    const result = spawnSync(process.execPath, [path.join(__dirname, script)], { cwd: root, stdio: 'inherit' })
    if (result.error || result.signal || result.status !== 0) {
      process.exit(typeof result.status === 'number' && result.status !== 0 ? result.status : 1)
    }
  }
}

main()
