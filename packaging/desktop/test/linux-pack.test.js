'use strict'

const { test } = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { spawnSync } = require('node:child_process')
const { electronBinaryFromContext, installLinuxLaunchProbe } = require('../scripts/pack-linux')

const root = path.join(__dirname, '..')
const launcher = path.join(root, 'linux', 'AppRun')
const read = file => fs.readFileSync(path.join(root, file), 'utf8')

function fixture(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'tt linux-'))
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }))
  fs.writeFileSync(path.join(dir, 'tongtou-matrix'), '#!/bin/sh\nprintf "%s\\n" "$@"\nexit 7\n')
  return dir
}

test('AppImage probes namespaces and runs only its own executable', t => {
  const dir = fixture(t)
  const installed = installLinuxLaunchProbe(dir, launcher)
  const args = ['a b', '通透', '--', '*']
  const run = (env = {}) => spawnSync(installed.appRunDest, args, {
    env: { APPDIR: dir, PATH: dir, ...env }, encoding: 'utf8', timeout: 2000,
  })
  const probe = path.join(dir, 'unshare')
  for (const result of ['unavailable', 'failed', 'ok']) {
    if (result !== 'unavailable') {
      fs.writeFileSync(probe, '#!/bin/sh\necho "$*" >&2\nexit ' + (result === 'ok' ? '0' : '1'), { mode: 0o755 })
    }
    const { status, stdout, stderr } = run()
    assert.equal(status, 7, stderr)
    assert.equal(stdout, args.join('\n') + '\n')
    if (result !== 'unavailable') assert.match(stderr, /^-Ur true\n/)
    if (result !== 'ok') assert.ok(stderr.includes('probe ' + result))
    else assert.equal(stderr, '-Ur true\n')
  }
  for (const APPDIR of ['', '.', fixture(t)]) {
    const result = run({ APPDIR })
    assert.equal(result.status, 1)
    assert.equal(result.stdout, '')
  }
  fs.renameSync(installed.realPath, installed.realPath + '.saved')
  assert.equal(run().status, 1)
  fs.symlinkSync(installed.realPath + '.saved', installed.realPath)
  assert.equal(run().status, 1)
})

test('deb profile and staging bind the configured Linux installation', t => {
  const dir = fixture(t)
  const appInfo = { sanitizedProductName: 'Tongtou Matrix' }
  const packager = { appInfo, executableName: 'tongtou-matrix' }
  const context = { packager, appOutDir: dir, electronPlatformName: 'linux' }
  assert.throws(() => electronBinaryFromContext(context), /install path mismatch/)
  appInfo.sanitizedProductName = 'tongtou-matrix'
  assert.equal(electronBinaryFromContext(context), path.join(dir, 'tongtou-matrix'))
  const installed = installLinuxLaunchProbe(dir, launcher)
  assert.throws(() => installLinuxLaunchProbe(dir, launcher), /stale Linux staging/)
  assert.match(fs.readFileSync(installed.realPath, 'utf8'), /exit 7/)
  const cfg = read('electron-builder.yml')
  assert.match(cfg, /appImage:\n  executableArgs: \[\]/)
  assert.match(cfg, /appArmorProfile: linux\/tongtou-matrix-deb\.apparmor/)
  assert.match(cfg, /afterRemove: linux\/deb-postrm/)
  assert.match(read('linux/electron-builder.yml'), /productName: tongtou-matrix$/m)
  const policy = read('linux/tongtou-matrix-deb.apparmor')
  assert.match(policy, /tongtou-matrix\{,\.real\} \{/)
  assert.match(policy, /userns create,/)
  assert.doesNotMatch(policy, /unconfined|complain|capability\b|\b[uU]x,|@\{HOME\}\/\*\*/)
  for (const file of ['AppRun', 'deb-exec.sh', 'deb-postinst', 'deb-postrm']) {
    const result = spawnSync('/bin/sh', ['-n', path.join(root, 'linux', file)])
    assert.equal(result.status, 0, String(result.stderr))
  }
  checkDebLifecycle(t, policy)
})

function checkDebLifecycle(t, policy) {
  const dir = fixture(t)
  const prefix = path.join(dir, 'opt/tongtou-matrix')
  const profile = path.join(dir, 'etc/apparmor.d/tongtou-matrix')
  const link = path.join(dir, 'usr/bin/tongtou-matrix')
  const parser = path.join(dir, 'apparmor_parser')
  for (const folder of [path.dirname(profile), path.dirname(link), path.join(prefix, 'resources/apparmor')]) {
    fs.mkdirSync(folder, { recursive: true })
  }
  for (const file of ['tongtou-matrix', 'tongtou-matrix.real', 'resources/tongtou']) {
    fs.writeFileSync(path.join(prefix, file), '', { mode: 0o755 })
  }
  fs.writeFileSync(path.join(prefix, 'resources/apparmor/tongtou-matrix-deb'), policy)
  fs.writeFileSync(parser, '#!/bin/sh\ntest -s "$2" && echo "$1" && exit "$STATUS"\n', { mode: 0o755 })
  function run(file, arg, status = '0') {
    const input = read('linux/' + file).replaceAll('/opt/', '"$ROOT"/opt/')
      .replaceAll('/etc/', '"$ROOT"/etc/').replaceAll('/usr/bin/', '"$ROOT"/usr/bin/')
    return spawnSync('/bin/sh', ['-s', '--', arg], {
      input, env: { ROOT: dir, PATH: dir + ':/usr/bin:/bin', STATUS: status }, encoding: 'utf8',
    })
  }
  assert.notEqual(run('deb-postinst', 'configure').status, 0)
  fs.writeFileSync(path.join(prefix, 'resources/apparmor-profile'), policy)
  assert.notEqual(run('deb-postinst', 'configure', '1').status, 0)
  assert.equal(fs.existsSync(profile), false)
  const installed = run('deb-postinst', 'configure')
  assert.equal(installed.status, 0, installed.stderr)
  assert.equal(installed.stdout, '-r\n')
  assert.equal(fs.readlinkSync(link), path.join(prefix, 'tongtou-matrix'))
  assert.equal(run('deb-postrm', 'upgrade').status, 0)
  assert.equal(fs.readFileSync(profile, 'utf8'), policy)
  assert.equal(run('deb-postrm', 'remove').stdout, '-R\n')
  assert.equal(fs.existsSync(profile), false)
  assert.equal(fs.existsSync(link), false)
}
