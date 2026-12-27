'use strict'

const { spawnSync } = require('child_process')
const fs = require('fs')
const os = require('os')
const path = require('path')
const { evaluatePreload, commandKeysFromPolicy, signatureDrift } = require('./assert-preload.js')
const { scanText } = require('./check-no-escape-hatches.js')

const root = path.join(__dirname, '..')
const tsc = path.join(root, 'node_modules', 'typescript', 'bin', 'tsc')

const typeCases = [
  ['negative/type/preload-buffer.ts', ['TS2591'], 'preload'],
  ['negative/type/preload-set-immediate.ts', ['TS2304'], 'preload'],
  ['negative/type/preload-clear-immediate.ts', ['TS2304'], 'preload'],
  ['negative/type/bad-command.ts', ['TS2322'], 'main'],
  ['negative/type/missing-field.ts', ['TS2741'], 'main'],
  ['negative/type/bad-return.ts', ['TS2322'], 'main'],
  ['negative/type/bad-reject.ts', ['TS2322'], 'main'],
  ['negative/type/preload-drift.ts', ['TS2344'], 'main'],
  ['negative/type/bad-handler.ts', ['TS2322'], 'main'],
  ['negative/type/implicit-any.ts', ['TS7006'], 'main'],
]

function fail(message) {
  process.stderr.write(message + '\n')
  process.exit(1)
}

function same(left, right) {
  return left.length === right.length && left.every((item, index) => item === right[index])
}

function stageFixture(file, kind, gateDir) {
  const source = fs.readFileSync(path.join(root, file), 'utf8')
  const text = kind === 'preload' ? source : source.replaceAll("from '../../src/shared/bridge.js'", "from '../../shared/bridge.js'")
  const staged = path.join(gateDir, path.basename(file))
  fs.writeFileSync(staged, text)
  return staged
}

function diagnosticCodes(file, kind) {
  if (!fs.existsSync(tsc)) fail('local typescript bin missing')
  const parent = path.join(root, kind === 'preload' ? 'src/preload' : 'src/main')
  const gateDir = fs.mkdtempSync(path.join(parent, '.gate-'))
  let failure = ''
  let codes = []
  try {
    const config = path.join(gateDir, 'tsconfig.json')
    const baseName = kind === 'preload' ? 'tsconfig.preload.json' : 'tsconfig.main.json'
    const staged = stageFixture(file, kind, gateDir)
    fs.writeFileSync(config, JSON.stringify({
      extends: path.join(root, baseName),
      compilerOptions: { noEmit: true },
      include: [],
      files: [staged],
    }))
    const result = spawnSync(process.execPath, [tsc, '-p', config, '--noEmit', '--pretty', 'false'], {
      cwd: root,
      encoding: 'utf8',
    })
    if (result.error) failure = file + ' tsc error ' + result.error.message
    else if (result.signal) failure = file + ' tsc signal ' + result.signal
    else if (result.status === 0 || result.status == null) failure = file + ' passed typecheck; negative gate did not fire'
    else {
      const text = (result.stdout || '') + '\n' + (result.stderr || '')
      const lines = text.split(/\r?\n/).filter((line) => line.includes('error TS'))
      const marker = path.relative(root, staged).split(path.sep).join('/')
      for (const line of lines) {
        if (!line.split(path.sep).join('/').includes(marker)) {
          failure = file + ' diagnostic outside fixture: ' + line
          break
        }
      }
      if (!failure && lines.length === 0) failure = file + ' exited ' + result.status + ' without fixture diagnostics: ' + text
      if (!failure) {
        codes = lines.map((line) => {
          const match = line.match(/error TS(\d+)/)
          return match ? 'TS' + match[1] : ''
        }).filter(Boolean).sort()
      }
    }
  } finally {
    fs.rmSync(gateDir, { recursive: true, force: true })
  }
  if (failure) fail(failure)
  return codes
}

function channels() {
  const policy = fs.readFileSync(path.join(root, 'src', 'main', 'bridge_policy.ts'), 'utf8')
  const keys = commandKeysFromPolicy(policy)
  return 'const channels = ' + JSON.stringify(keys) + '\n'
}

function assertRules(label, actual, expected) {
  const got = actual.slice().sort()
  const want = expected.slice().sort()
  if (!same(got, want)) fail(label + ' rules ' + got.join(',') + ' want ' + want.join(','))
}

function main() {
  for (const [file, expected, kind] of typeCases) {
    const got = diagnosticCodes(file, kind)
    if (!same(got, expected.slice().sort())) fail(file + ' codes ' + got.join(',') + ' want ' + expected.join(','))
  }
  const head = channels()
  const policy = fs.readFileSync(path.join(root, 'src', 'main', 'bridge_policy.ts'), 'utf8')
  const preloadCases = [
    ['duplicate require', head + "require('electron')\nrequire('electron')\n", ['PRELOAD_REQUIRE_COUNT']],
    ['alias require', head + "const load = require\nrequire('electron')\nload('electron')\n", ['PRELOAD_REQUIRE_ALIAS']],
    ['indirect alias', head + "const load = require\nconst again = load\nrequire('electron')\nagain('electron')\n", ['PRELOAD_REQUIRE_ALIAS']],
    ['relative require', head + "require('electron')\nrequire('./local.js')\n", ['PRELOAD_RELATIVE_LOAD']],
    ['export wrapper', head + "require('electron')\nexport {}\n", ['PRELOAD_EXPORT_WRAPPER']],
    ['export const', head + "require('electron')\nexport const value = 1\n", ['PRELOAD_EXPORT_WRAPPER']],
    ['export function', head + "require('electron')\nexport function open() {}\n", ['PRELOAD_EXPORT_WRAPPER']],
    ['url module', head + "require('electron')\nrequire('url')\n", ['PRELOAD_MODULE_URL']],
    ['events module', head + "require('electron')\nrequire('events')\n", ['PRELOAD_MODULE_EVENTS']],
    ['timers module', head + "require('electron')\nrequire('timers')\n", ['PRELOAD_MODULE_TIMERS']],
    ['payload url', head + "require('electron')\nconst payload = {}\nconst value = payload.url\n", []],
    ['channel count', "const channels = [\"app.getVersion\"]\nrequire('electron')\n", ['PRELOAD_CHANNEL_COUNT', 'PRELOAD_CHANNEL_MISMATCH']],
    ['assigned alias', head + "let load\nload = require\nrequire('electron')\nload('electron')\n", ['PRELOAD_REQUIRE_ALIAS']],
  ]
  for (const [label, text, expected] of preloadCases) {
    assertRules(label, evaluatePreload(text, policy), expected)
  }
  const preloadSource = fs.readFileSync(path.join(root, 'src', 'preload', 'index.ts'), 'utf8')
  const adapterSource = fs.readFileSync(path.join(root, 'src', 'contracts', 'preload_adapter.ts'), 'utf8')
  assertRules('production signature', signatureDrift(preloadSource, adapterSource), [])
  assertRules('signature drift', signatureDrift(preloadSource, adapterSource.replace('Promise<unknown>', 'Promise<string>')), ['PRELOAD_SIGNATURE_DRIFT'])
  const hatchCases = [
    ['explicit any', 'const value: any = 1\n', ['EXPLICIT_ANY']],
    ['as any', 'const value = 1 as any\n', ['AS_ANY', 'EXPLICIT_ANY']],
    ['double assertion', 'const value = (1 as number) as string\n', ['DOUBLE_ASSERTION']],
    ['ts-ignore', '// @ts-ignore\nconst value = 1\n', ['TS_IGNORE']],
    ['ts-ignore string', "const value = '@ts-ignore'\n", []],
    ['ts-nocheck', '// @ts-nocheck\nconst value = 1\n', ['TS_NOCHECK']],
    ['ts-expect-error', '// @ts-expect-error\nconst value = 1\n', ['TS_EXPECT_ERROR']],
    ['sendSync', 'ipcRenderer.sendSync("channel")\n', ['SEND_SYNC']],
    ['bracket sendSync', "ipcRenderer['sendSync']('channel')\n", ['SEND_SYNC']],
    ['expose ipc', "contextBridge.exposeInMainWorld('tongtou', ipcRenderer)\n", ['EXPOSE_IPC_RENDERER']],
    ['renamed ipc', "const bridge = ipcRenderer\ncontextBridge.exposeInMainWorld('tongtou', bridge)\n", ['EXPOSE_IPC_RENDERER']],
    ['renamed event', "const ev = event\ncontextBridge.exposeInMainWorld('tongtou', ev)\n", ['EXPOSE_EVENT']],
    ['renamed listener', "ipcRenderer.on('channel', (mouse) => { contextBridge.exposeInMainWorld('tongtou', mouse) })\n", ['EXPOSE_EVENT']],
    ['value ipc import', "import { ipcRenderer } from 'electron'\n", ['IMPORT_IPC_RENDERER']],
    ['type only import', "import type { IpcRenderer } from 'electron'\n", []],
    ['type import value', "import type { ContextBridge } from 'electron'\nconst value = ContextBridge\n", ['TYPE_ONLY_VALUE']],
    ['json parse bare', "const value = JSON.parse('{}')\n", ['JSON_PARSE_UNNARROWED']],
    ['json parse unknown', 'const value: unknown = JSON.parse(\'{}\')\n', []],
    ['invoke bare', "function run() { return ipcRenderer.invoke('tongtou:bridge', 'app.getVersion', null) }\n", ['INVOKE_UNNARROWED']],
    ['invoke unknown', "const raw: Promise<unknown> = ipcRenderer.invoke('tongtou:bridge', 'app.getVersion', null)\n", ['INVOKE_UNCHECKED']],
    ['invoke checked', "function run() { const raw: Promise<unknown> = ipcRenderer.invoke('tongtou:bridge', 'app.getVersion', null); return raw.then((value: unknown) => { if (typeof value !== 'object' || value === null) throw new Error('bridge denied'); return value }) }\n", []],
    ['value import type only', "import { ContextBridge } from 'electron'\nexport type Alias = ContextBridge\n", ['VALUE_IMPORT_TYPE_ONLY']],
    ['invoke payload only', "function invoke(command: string, payload: unknown): Promise<unknown> { if (payload && typeof payload === 'object') return Promise.reject(new Error('bridge denied')); const pending: Promise<unknown> = ipcRenderer.invoke('tongtou:bridge', command, payload); return pending }\n", ['INVOKE_UNCHECKED']],
    ['fs readFileSync call', "import * as fs from 'node:fs'\nfs.readFileSync('secret')\n", ['FS_SYNC']],
    ['fs statSync import', "import { statSync } from 'node:fs'\n", ['FS_SYNC']],
    ['fs opendirSync call', "import * as fs from 'fs'\nfs.opendirSync('.')\n", ['FS_SYNC']],
    ['fs param rename', 'function run({ utimesSync: u }) { return u() }\n', ['FS_SYNC']],
    ['fs assign rename', "import * as f from 'node:fs'\n;({ writevSync: w } = f)\n", ['FS_SYNC']],
    ['fs template index', "import f from 'node:fs'\nf[`opendirSync`]()\n", ['FS_SYNC']],
    ['fs require rename', "const { opendirSync: od } = require('node:fs')\nod('.')\n", ['FS_SYNC']],
    ['fs alias call', "import * as fs from 'node:fs'\nconst local = fs\nlocal.statSync('a')\n", ['FS_SYNC']],
    ['fs later assign', "import * as fs from 'node:fs'\nlet a\na = fs\na.opendirSync('.')\n", ['FS_SYNC']],
    ['fs direct require member', "require('node:fs').ftruncateSync(1)\n", ['FS_SYNC']],
    ['fs require element', "require('fs')['opendirSync']('.')\n", ['FS_SYNC']],
    ['fs static key', "import * as fs from 'node:fs'\nconst k = 'utimesSync'\nfs[k]('a')\n", ['FS_SYNC']],
    ['non fs destructure', 'const obj = { readFileSync: () => 1 }\nconst { readFileSync } = obj\n', []],
    ['fs realpath native', "import * as fs from 'node:fs'\nfs.realpathSync.native()\n", ['FS_SYNC']],
    ['fs element native', "import * as fs from 'node:fs'\nfs['realpathSync']['native']('.')\n", ['FS_SYNC']],
    ['fs element bind', "import * as fs from 'node:fs'\nfs['statSync']['bind'](fs)\n", ['FS_SYNC']],
    ['fs statSync bind', "import * as fs from 'node:fs'\nconst fn = fs.statSync.bind(fs)\n", ['FS_SYNC']],
    ['fs computed decl', "import * as fs from 'node:fs'\nconst k = 'opendirSync'\nconst { [k]: fn } = fs\n", ['FS_SYNC']],
    ['fs computed assign', "import * as fs from 'node:fs'\nconst k = 'opendirSync'\n;({ [k]: fn } = fs)\n", ['FS_SYNC']],
    ['fs same name param', "import * as fs from 'node:fs'\nfunction demo(fs) { return fs.readFileSync() }\n", []],
    ['fs promises read', "import * as fs from 'node:fs'\nawait fs.promises.readFile('a')\n", []],
    ['crypto memory sync', "import * as crypto from 'crypto'\ncrypto.generateKeyPairSync('ed25519')\n", []],
  ]
  for (const [label, text, expected] of hatchCases) {
    assertRules(label, scanText(text, label + '.ts'), expected)
  }
  assertRunnerFailures()
}

function assertRunnerFailure(label, source, expected, needle) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'tt-slice1-r4-'))
  const file = path.join(dir, 'case.test.js')
  const report = path.join(dir, 'report.jsonl')
  const launcher = path.join(dir, 'launch.js')
  const options = {
    files: [file],
    expected,
    report,
    cwd: dir,
    reporter: path.join(__dirname, 'desktop-test-report.js'),
  }
  fs.writeFileSync(file, source)
  fs.writeFileSync(launcher, "'use strict'\nconst { runReportedTests } = require(" + JSON.stringify(path.join(__dirname, 'run-desktop-tests.js')) + ')\nrunReportedTests(' + JSON.stringify(options) + ')\n')
  let failure = ''
  try {
    const child = spawnSync(process.execPath, [launcher], { encoding: 'utf8' })
    if (!child || child.error || child.signal || !child.status) {
      failure = label + ' status=' + (child && child.status) + '\n' + (child && child.stdout) + '\n' + (child && child.stderr)
    } else if (fs.existsSync(report)) {
      failure = label + ' left the report'
    } else if (!String(child.stderr || '').includes(needle)) {
      failure = label + ' missing ' + needle + '\n' + child.stderr
    }
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
  if (failure) fail(failure)
}

function assertRunnerFailures() {
  assertRunnerFailure('subprocess failure', "const test = require('node:test')\ntest('boom', () => { throw new Error('boom') })\n", ['boom'], 'did not exit clean')
  assertRunnerFailure('nested skip', "const { test } = require('node:test')\ntest('outer', async (t) => { await t.test('inner', { skip: true }, () => {}) })\n", ['outer'], 'skip=')
  assertRunnerFailure('missing name', "const test = require('node:test')\ntest('alpha', () => {})\n", ['alpha', 'beta'], 'missing=')
  assertRunnerFailure('duplicate name', "const test = require('node:test')\ntest('alpha', () => {})\ntest('alpha', () => {})\n", ['alpha'], 'duplicated=')
}

main()
