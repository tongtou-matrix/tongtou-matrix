'use strict'

const { spawnSync } = require('child_process')
const fs = require('fs')
const os = require('os')
const path = require('path')
const { evaluatePreload, commandKeysFromPolicy } = require('./assert-preload.js')
const { scanText } = require('./check-no-escape-hatches.js')

const root = path.join(__dirname, '..')
const tsc = path.join(root, 'node_modules', '.bin', 'tsc')

const typeCases = [
  ['negative/type/preload-buffer.ts', ['TS2591'], 'preload'],
  ['negative/type/preload-set-immediate.ts', ['TS2304'], 'preload'],
  ['negative/type/preload-clear-immediate.ts', ['TS2304'], 'preload'],
  ['negative/type/bad-command.ts', ['TS2322'], 'main'],
  ['negative/type/missing-field.ts', ['TS2741'], 'main'],
  ['negative/type/bad-return.ts', ['TS2322'], 'main'],
  ['negative/type/implicit-any.ts', ['TS7006'], 'main'],
]

function fail(message) {
  process.stderr.write(message + '\n')
  process.exit(1)
}

function compilerOptions(kind) {
  const shared = {
    target: 'ES2024',
    strict: true,
    noEmit: true,
    erasableSyntaxOnly: true,
    isolatedModules: true,
    skipLibCheck: true,
    exactOptionalPropertyTypes: true,
    noUncheckedIndexedAccess: true,
  }
  if (kind === 'preload') {
    return Object.assign(shared, {
      types: [],
      lib: ['ES2024', 'DOM'],
      module: 'ESNext',
      moduleResolution: 'Bundler',
      verbatimModuleSyntax: true,
    })
  }
  return Object.assign(shared, {
    module: 'NodeNext',
    moduleResolution: 'NodeNext',
    types: ['node'],
    typeRoots: [path.join(root, 'node_modules', '@types')],
    verbatimModuleSyntax: false,
  })
}

function diagnosticCodes(file, kind) {
  if (!fs.existsSync(tsc)) fail('local node_modules/.bin/tsc missing')
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'f6a-neg-'))
  const config = path.join(dir, 'tsconfig.json')
  fs.writeFileSync(config, JSON.stringify({
    compilerOptions: compilerOptions(kind),
    files: [path.join(root, file)],
  }))
  const result = spawnSync(tsc, ['-p', config, '--noEmit', '--pretty', 'false'], { encoding: 'utf8' })
  const text = (result.stdout || '') + (result.stderr || '')
  if (!text.includes('error TS') && result.status === 0) fail(file + ' passed typecheck; negative gate did not fire')
  return [...new Set([...text.matchAll(/error TS(\d+)/g)].map((match) => 'TS' + match[1]))].sort()
}

function same(left, right) {
  return left.length === right.length && left.every((item, index) => item === right[index])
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
    ['relative require', head + "require('electron')\nrequire('./local.js')\n", ['PRELOAD_RELATIVE_LOAD']],
    ['export wrapper', head + "require('electron')\nexport {}\n", ['PRELOAD_EXPORT_WRAPPER']],
    ['url module', head + "require('electron')\nrequire('url')\n", ['PRELOAD_MODULE_URL']],
    ['events module', head + "require('electron')\nrequire('events')\n", ['PRELOAD_MODULE_EVENTS']],
    ['timers module', head + "require('electron')\nrequire('timers')\n", ['PRELOAD_MODULE_TIMERS']],
  ]
  for (const [label, text, expected] of preloadCases) {
    assertRules(label, evaluatePreload(text, policy), expected)
  }
  const hatchCases = [
    ['explicit any', 'const value: any = 1\n', ['EXPLICIT_ANY']],
    ['as any', 'const value = 1 as any\n', ['AS_ANY', 'EXPLICIT_ANY']],
    ['double assertion', 'const value = (1 as number) as string\n', ['DOUBLE_ASSERTION']],
    ['ts-ignore', '// @ts-ignore\nconst value = 1\n', ['TS_IGNORE']],
    ['sendSync', 'ipcRenderer.sendSync("channel")\n', ['SEND_SYNC']],
    ['expose ipc', "contextBridge.exposeInMainWorld('tongtou', ipcRenderer)\n", ['EXPOSE_IPC_RENDERER']],
  ]
  for (const [label, text, expected] of hatchCases) {
    assertRules(label, scanText(text, label + '.ts'), expected)
  }
}

main()
