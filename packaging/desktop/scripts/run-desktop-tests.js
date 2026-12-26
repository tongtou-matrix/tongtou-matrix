'use strict'

const { spawnSync } = require('child_process')
const fs = require('fs')
const os = require('os')
const path = require('path')

const expected = [
  'afterPack writes all eight policy slots and preserves the ninth before Linux staging',
  'fuse gate rejects a missing sentinel, malformed slots and each changed bit',
  'fuse gate checks the second universal slice independently of the API',
  'Wayland IME requires a verified CJK session and respects opt-out and X11',
  'AppImage probes namespaces and runs only its own executable',
  'deb profile and staging bind the configured Linux installation',
  'T-OX-01 rejects non-allowlist, http, missing gesture, ip, userinfo, and odd ports',
  'environment scrub strips loader variables and rebuilds the allowlisted env',
  'eight fuses match the frozen on/off map',
  'a missing or reversed snapshot fuse is rejected',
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
  'a real EventEmitter child restarts once after exit and does not restart after shutdown',
  'a missing env falls back to process.env and a ready frame keeps extra fields',
  'directory and openExternal execution failures return one audited execution-failed',
  'packaged sidecar ignores TONGTOU_BIN and dev mode keeps the override',
  'contract l golden frames accept and reject together',
  'production main ships no e2e probe and packaged lookup ignores probe env',
  'smoke ack requires status 200, a positive frame, and the same stream byte count',
  'production main loaded by an electron stand-in writes nothing and still relaunches',
  'smoke cleanup spares a same-path peer, records query failure, and stays failed after the kill',
  'a sidecar spawn is registered before ready and a dead generation stays unverified',
  'each sidecar restart generation is registered when its spawn returns',
  'a same-path pid reuse seen by the first cleanup query is not killed',
  'the first cleanup failure still clears the later owned process',
  'a finally failure fails the smoke and writes no success summary',
  'a missing or empty ledger fails the smoke and still clears electron',
  'a ledger line written as the writer stops is cleared after the final reread',
  'a broken ledger line does not hide the later owned generation',
  'the same pid and start second with a different command is not killed',
  'a ready child missing from the final ledger fails the smoke',
  'a leftover core after electron exit fails the smoke and writes no success line',
  'a second ledger reconcile is idempotent and an in-file duplicate generation fails',
  'a final ledger that drops a generation fails even when both processes are gone',
  'a missing, zero, or boolean required core pid fails the ledger',
  'a final-only generation and its host with a changed command are not killed',
  'a core token shortened from the staged path fails the first read and a reread',
  'async audit lines stay in call order after flush',
  'async path scrub keeps the managed loopback flag',
  'a failed audit write blocks open and the next line still lands',
  'a slow allowlist load rejects a stale gesture and a bad file can recover',
  'abort during sanitizeEnv does not spawn or record a launch failure',
  'bridge shutdown waits for a slow audit and reports a drain timeout',
  'a slow admitted action is drained through its final audit line',
  'a window action that lands keeps audit failure off execution-failed',
  'window close drain does not wait on itself',
  'an audit drain timeout does not exit 0 or relaunch',
  'a blur during admit audit does not open the external link',
  'a navigation during admit audit does not open the external link',
  'an expired gesture during admit audit does not open the external link',
  'a late cancelled launch releases the lock when no child remains',
  'an unconfirmed child keeps the single instance lock',
  'a slow admit stays in flight when shutdown starts',
  'window close and lifecycle exit wait on the same close',
  'a failed audit followed by a success still rejects the drain',
  'a window close drain timeout enters explicit failure shutdown',
  'a stale consume leaves the newer gesture',
  'a shutdown anchor keeps a later audit failure for the final drain',
  'a second window close rejects before the first admit finishes',
  'failShutdown waits for an unconfirmed child before exiting',
  'an in-flight audit that fails after shutdown rejects the first drain',
  'the last launch settlement exits once after the child exits first',
  'a rejected drain after child exit waits for the in-flight launch',
  'failShutdown during a successful drain waits for the in-flight launch',
]

function fail(message) {
  process.stderr.write(message + '\n')
  process.exit(1)
}

function isFileCase(name) {
  if (typeof name !== 'string') return true
  if (name.startsWith('/') || name.startsWith('\\') || /^[A-Za-z]:[\\/]/.test(name)) return true
  return name.endsWith('.test.js') || name.endsWith('.test.mjs') || name.endsWith('.test.cjs')
}

function markFailure(message) {
  process.exitCode = 1
  return message
}

function runReportedTests(options) {
  const report = options.report
  let failure = ''
  try {
    const result = spawnSync(options.execPath || process.execPath, [
      '--test',
      '--test-reporter', options.reporter,
      '--test-reporter-destination', report,
      ...options.files,
    ], { cwd: options.cwd, encoding: 'utf8' })
    const raw = fs.existsSync(report) ? fs.readFileSync(report, 'utf8') : ''
    if (!result || result.error || result.signal || result.status !== 0) {
      failure = markFailure((result && result.stdout || '') + (result && result.stderr || '') + raw + '\ndesktop tests did not exit clean status=' + (result && result.status) + ' signal=' + (result && result.signal) + ' error=' + (result && result.error && result.error.message))
    } else {
      const events = raw.split(/\r?\n/).filter(Boolean).map((line) => JSON.parse(line))
      let skips = 0
      let todos = 0
      let cancels = 0
      let fails = 0
      const passes = new Map()
      for (const event of events) {
        if (isFileCase(event.name)) continue
        if (event.type === 'test:fail') {
          if (String(event.failureType || '').toLowerCase().includes('cancel')) cancels += 1
          else fails += 1
          continue
        }
        if (event.type !== 'test:pass') continue
        if (event.skip) {
          skips += 1
          continue
        }
        if (event.todo) {
          todos += 1
          continue
        }
        if (event.nesting !== 0) continue
        passes.set(event.name, (passes.get(event.name) || 0) + 1)
      }
      if (skips !== 0 || todos !== 0 || cancels !== 0 || fails !== 0) {
        failure = markFailure('desktop tests skip=' + skips + ' todo=' + todos + ' cancelled=' + cancels + ' fail=' + fails)
      } else {
        const missing = []
        const duplicated = []
        for (const name of options.expected) {
          const count = passes.get(name) || 0
          if (count === 0) missing.push(name)
          else if (count !== 1) duplicated.push(name + ':' + count)
        }
        const extra = []
        for (const name of passes.keys()) {
          if (!options.expected.includes(name)) extra.push(name)
        }
        if (missing.length || duplicated.length || extra.length || passes.size !== options.expected.length) {
          failure = markFailure('behavior results missing=' + missing.join('|') + ' duplicated=' + duplicated.join('|') + ' extra=' + extra.join('|'))
        } else {
          process.stdout.write('desktop tests passed ' + options.expected.length + '\n')
        }
      }
    }
  } finally {
    fs.rmSync(report, { force: true })
  }
  if (failure) fail(failure)
}

function main() {
  const root = path.join(__dirname, '..')
  const dir = path.join(root, 'test')
  const files = fs.readdirSync(dir).filter((name) => name.endsWith('.test.js')).sort()
  if (files.length === 0) fail('no desktop behavior tests')
  for (const name of files) {
    const text = fs.readFileSync(path.join(dir, name), 'utf8')
    if (/test\.(skip|todo)\b|\bit\.(skip|todo)\b|\bdescribe\.skip\b/.test(text)) fail(name + ' contains a skipped test')
    if (text.includes("require('../src/") || text.includes('require("../src/')) fail(name + ' loads uncompiled source')
  }
  runReportedTests({
    files: files.map((name) => path.join(dir, name)),
    expected,
    report: path.join(os.tmpdir(), 'tt-slice1-desktop-tests-' + process.pid + '.jsonl'),
    cwd: root,
    reporter: path.join(__dirname, 'desktop-test-report.js'),
  })
}

module.exports = { runReportedTests }

if (require.main === module) main()
