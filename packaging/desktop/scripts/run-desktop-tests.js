'use strict'

const { spawnSync } = require('child_process')
const fs = require('fs')
const path = require('path')

const expected = [
  'T-OX-01 rejects non-allowlist, http, missing gesture, ip, userinfo, and odd ports',
  'environment scrub strips loader variables and rebuilds the allowlisted env',
  'eight fuses match the frozen on/off map',
  'bridge, app scheme, and CSP stay on the frozen lists',
  'shutdown walks four states in 3s and releases the lock last',
  'session end and power events enter the same machine; five failures trip',
  'bootstrap frame has no timestamp and the ready frame rejects tcp and .local',
  'offline X.509 chain accepts a real pair and rejects a tampered server cert',
  'mtls agent assigns createConnection and refuses tcp, reuse, and a swapped peer',
  'shell sources keep the sandbox, direct proxy, and linux probe contract',
  'ready frame requires a non-empty absolute uds endpoint within 100 bytes',
  'pinned agent delivers one socket only after secureConnect and the http write follows',
  'spawn receives the scrubbed env, one key, and a killed child when ready is bad',
  'launch pins the same key and endpoint, and stops a mismatched chain',
  'five start failures trip, and a real lock releases only after core stop',
  'app forward streams the index body and cancels the upstream request',
  'bridge writes an audit line and checks origin, frame, and openExternal',
  'fuse readback blocks a pack, and linux staging wires AppRun plus the go binary',
  'missing binary, early exit, stdin failure, and a failed first health probe never become ready',
  'a missing binary still surfaces the real ENOENT from spawn',
  'loadURL failure reclaims the child and trips on the fifth try',
  'null-body statuses and HEAD do not forward a body; construction and cancel return 502',
  'bridge requires an empty port and a main-process gesture token',
  'draining blocks a second quit, cancels an in-flight launch, and refuses an unconfirmed exit',
  'a hung health probe trips on the fifth failure',
  'an exit during load counts once, and spawn registers the child before ready',
  'quit during a hung start runs the shared deadline and holds the lock until exit',
  'taskkill wait is bounded by the shared budget',
  'shutdown grace and kill share one deadline',
  'a restart waits until the previous child is reclaimed',
  'a false reclaim with no exit does not start the next generation',
  'a cancelled launch reclaims on the shutdown deadline',
  'a delayed cancel on the failure path reclaims once inside the original deadline',
  'a late exit after an unconfirmed failure releases the lock once',
  'an already observed exit at an unconfirmed failure finishes once',
  'an exit on the handoff turn counts exactly one failure',
  'mouse and key gestures stay separate, and session-end is a window event',
  'deb and AppImage wrappers differ, and AppArmor matches the deb entry',
  'a deb symlink entry executes the real program under the install directory',
  'windows PATH candidates are the system dirs plus explicit dirs, never the inherited PATH',
]

function fail(message) {
  process.stderr.write(message + '\n')
  process.exit(1)
}

function main() {
  const root = path.join(__dirname, '..')
  const dir = path.join(root, 'test')
  const files = fs.readdirSync(dir).filter((name) => name.endsWith('.test.js')).sort()
  if (files.length === 0) fail('no desktop behavior tests')
  const names = []
  for (const name of files) {
    const text = fs.readFileSync(path.join(dir, name), 'utf8')
    if (/test\.(skip|todo)\b|\bit\.(skip|todo)\b|\bdescribe\.skip\b/.test(text)) fail(name + ' contains a skipped test')
    if (text.includes("require('../src/") || text.includes('require("../src/')) fail(name + ' loads uncompiled source')
    for (const match of text.matchAll(/test\('([^']+)'/g)) names.push(match[1])
  }
  const missing = expected.filter((name) => !names.includes(name))
  const extra = names.filter((name) => !expected.includes(name))
  if (missing.length || extra.length || names.length !== expected.length) {
    fail('behavior inventory missing=' + missing.join('|') + ' extra=' + extra.join('|'))
  }
  const result = spawnSync(process.execPath, ['--test', ...files.map((name) => path.join(dir, name))], {
    cwd: root,
    stdio: 'inherit',
  })
  process.exit(result.status || 0)
}

main()
