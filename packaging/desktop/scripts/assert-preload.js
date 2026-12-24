'use strict'

const fs = require('fs')
const path = require('path')
const { API } = require('typescript/sync')
const ast = require('typescript/ast')
const { visitEachChild } = require('typescript/ast/visitor')

const MODULE_RULES = {
  url: 'PRELOAD_MODULE_URL',
  'node:url': 'PRELOAD_MODULE_URL',
  events: 'PRELOAD_MODULE_EVENTS',
  'node:events': 'PRELOAD_MODULE_EVENTS',
  timers: 'PRELOAD_MODULE_TIMERS',
  'node:timers': 'PRELOAD_MODULE_TIMERS',
}

function parseSource(fileName, text, scriptKind) {
  const api = new API()
  const held = api.createSourceFile(fileName, text, {
    languageVersion: ast.ScriptTarget.ESNext,
    scriptKind,
    setParentNodes: true,
  })
  return {
    sourceFile: held.sourceFile,
    dispose() {
      held.dispose()
      api.close()
    },
  }
}

function walk(node, visit) {
  visit(node)
  visitEachChild(node, (child) => {
    walk(child, visit)
    return child
  }, undefined)
}

function textOf(node) {
  return node && typeof node.text === 'string' ? node.text : ''
}

function unwrapSpec(node) {
  let current = node
  while (current && current.expression && current.type && current.kind !== ast.SyntaxKind.CallExpression && current.kind !== ast.SyntaxKind.PropertyAccessExpression) {
    current = current.expression
  }
  return current
}

function commandKeysFromPolicy(text) {
  const parsed = parseSource('bridge_policy.ts', text, ast.ScriptKind.TS)
  const keys = []
  try {
    walk(parsed.sourceFile, (node) => {
      if (node.kind !== ast.SyntaxKind.VariableDeclaration || textOf(node.name) !== 'COMMAND_SPECS') return
      const obj = unwrapSpec(node.initializer)
      if (!obj || obj.kind !== ast.SyntaxKind.ObjectLiteralExpression) return
      for (const prop of obj.properties || []) {
        if (prop.kind === ast.SyntaxKind.PropertyAssignment && prop.name && prop.name.kind === ast.SyntaxKind.StringLiteral) {
          keys.push(textOf(prop.name))
        }
      }
    })
  } finally {
    parsed.dispose()
  }
  return keys
}

function channelKeys(sourceFile) {
  let found = null
  walk(sourceFile, (node) => {
    if (node.kind !== ast.SyntaxKind.VariableDeclaration || textOf(node.name) !== 'channels') return
    let init = node.initializer
    if (init && init.kind === ast.SyntaxKind.CallExpression) {
      const arg = init.arguments && init.arguments[0]
      if (arg && arg.kind === ast.SyntaxKind.ArrayLiteralExpression) init = arg
    }
    if (!init || init.kind !== ast.SyntaxKind.ArrayLiteralExpression) return
    const texts = []
    for (const element of init.elements || []) {
      if (!element || element.kind !== ast.SyntaxKind.StringLiteral) return
      texts.push(textOf(element))
    }
    found = texts
  })
  return found || []
}

function sameSet(left, right) {
  if (left.length !== right.length) return false
  const seen = new Set(left)
  return right.every((item) => seen.has(item))
}

function exactNine(values) {
  return values.length === 9 && new Set(values).size === 9
}

function aliasNames(sourceFile) {
  const pairs = []
  walk(sourceFile, (node) => {
    if (node.kind === ast.SyntaxKind.VariableDeclaration && node.name && node.name.kind === ast.SyntaxKind.Identifier && node.initializer && node.initializer.kind === ast.SyntaxKind.Identifier) {
      pairs.push([textOf(node.name), textOf(node.initializer)])
    }
    if (node.kind === ast.SyntaxKind.BinaryExpression && node.operatorToken && node.operatorToken.kind === ast.SyntaxKind.EqualsToken && node.left && node.left.kind === ast.SyntaxKind.Identifier && node.right && node.right.kind === ast.SyntaxKind.Identifier) {
      pairs.push([textOf(node.left), textOf(node.right)])
    }
  })
  const names = new Set(['require'])
  let changed = true
  while (changed) {
    changed = false
    for (const [name, init] of pairs) {
      if (names.has(init) && !names.has(name)) {
        names.add(name)
        changed = true
      }
    }
  }
  return names
}

function hasExportModifier(node) {
  for (const mod of node.modifiers || []) {
    if (mod.kind === ast.SyntaxKind.ExportKeyword) return true
  }
  return false
}

function exportedNode(node) {
  let current = node
  while (current) {
    if (hasExportModifier(current)) return true
    current = current.parent
  }
  return false
}

function typeText(node, sourceFile) {
  if (!node) return ''
  const start = typeof node.getStart === 'function' ? node.getStart(sourceFile) : node.pos
  return sourceFile.text.slice(start, node.end).replace(/\s+/g, '')
}

function declaredRequireType(sourceFile) {
  let found = ''
  walk(sourceFile, (node) => {
    if (node.kind === ast.SyntaxKind.FunctionDeclaration && textOf(node.name) === 'require' && node.type) {
      found = typeText(node.type, sourceFile)
    }
  })
  return found
}

function preloadElectronType(sourceFile) {
  let found = ''
  walk(sourceFile, (node) => {
    if (node.kind === ast.SyntaxKind.TypeAliasDeclaration && textOf(node.name) === 'PreloadElectron' && node.type) {
      found = typeText(node.type, sourceFile)
    }
  })
  return found
}

function signatureDrift(preloadText, adapterText) {
  const preload = parseSource('preload.ts', preloadText, ast.ScriptKind.TS)
  const adapter = parseSource('preload_adapter.ts', adapterText, ast.ScriptKind.TS)
  try {
    const left = declaredRequireType(preload.sourceFile)
    const right = preloadElectronType(adapter.sourceFile)
    if (!left || !right || left !== right) return ['PRELOAD_SIGNATURE_DRIFT']
    return []
  } finally {
    preload.dispose()
    adapter.dispose()
  }
}

function evaluatePreload(text, policyText) {
  const rules = []
  const parsed = parseSource('preload.js', text, ast.ScriptKind.TS)
  try {
    const aliases = aliasNames(parsed.sourceFile)
    let electronRequires = 0
    walk(parsed.sourceFile, (node) => {
      if (exportedNode(node) && (node.kind === ast.SyntaxKind.VariableStatement || node.kind === ast.SyntaxKind.FunctionDeclaration || node.kind === ast.SyntaxKind.ClassDeclaration)) {
        rules.push('PRELOAD_EXPORT_WRAPPER')
      }
      if (node.kind === ast.SyntaxKind.CallExpression) {
        const callee = textOf(node.expression)
        const arg = node.arguments && node.arguments[0]
        const literal = arg && arg.kind === ast.SyntaxKind.StringLiteral ? textOf(arg) : null
        if (node.expression && node.expression.kind === ast.SyntaxKind.Identifier && callee === 'require' && literal === 'electron') {
          electronRequires += 1
        } else if (node.expression && node.expression.kind === ast.SyntaxKind.Identifier && aliases.has(callee) && callee !== 'require') {
          rules.push('PRELOAD_REQUIRE_ALIAS')
        } else if (node.expression && node.expression.kind === ast.SyntaxKind.Identifier && callee === 'require') {
          if (!literal) rules.push('PRELOAD_REQUIRE_ALIAS')
          else if (literal.startsWith('.')) rules.push('PRELOAD_RELATIVE_LOAD')
          else if (MODULE_RULES[literal]) rules.push(MODULE_RULES[literal])
          else rules.push('PRELOAD_REQUIRE_ALIAS')
        } else if (node.expression && node.expression.kind === ast.SyntaxKind.ImportKeyword) {
          rules.push('PRELOAD_DYNAMIC_IMPORT')
        }
      }
      if (node.kind === ast.SyntaxKind.ImportDeclaration || node.kind === ast.SyntaxKind.ExportDeclaration || node.kind === ast.SyntaxKind.ExportAssignment) {
        rules.push(node.kind === ast.SyntaxKind.ImportDeclaration ? 'PRELOAD_RELATIVE_LOAD' : 'PRELOAD_EXPORT_WRAPPER')
      }
      if (node.kind === ast.SyntaxKind.Identifier) {
        const name = textOf(node)
        const parent = node.parent
        const propertyName = parent && parent.kind === ast.SyntaxKind.PropertyAccessExpression && parent.name === node
        if (!propertyName && (name === 'Buffer' || name === 'setImmediate' || name === 'clearImmediate')) {
          rules.push(name === 'Buffer' ? 'PRELOAD_BUFFER' : name === 'setImmediate' ? 'PRELOAD_SET_IMMEDIATE' : 'PRELOAD_CLEAR_IMMEDIATE')
        }
        if (name === 'exports' || name === 'module') rules.push('PRELOAD_CJS_WRAPPER')
      }
    })
    if (electronRequires !== 1) rules.push('PRELOAD_REQUIRE_COUNT')
    const channels = channelKeys(parsed.sourceFile)
    const commands = commandKeysFromPolicy(policyText)
    if (!exactNine(channels) || !exactNine(commands)) rules.push('PRELOAD_CHANNEL_COUNT')
    if (!sameSet(channels, commands)) rules.push('PRELOAD_CHANNEL_MISMATCH')
  } finally {
    parsed.dispose()
  }
  return [...new Set(rules)].sort()
}

function main() {
  const root = path.join(__dirname, '..')
  const preload = fs.readFileSync(path.join(root, 'dist', 'preload', 'index.js'), 'utf8')
  const policy = fs.readFileSync(path.join(root, 'src', 'main', 'bridge_policy.ts'), 'utf8')
  const rules = evaluatePreload(preload, policy)
  const drift = signatureDrift(
    fs.readFileSync(path.join(root, 'src', 'preload', 'index.ts'), 'utf8'),
    fs.readFileSync(path.join(root, 'src', 'contracts', 'preload_adapter.ts'), 'utf8'),
  )
  const failed = rules.concat(drift)
  if (failed.length) {
    process.stderr.write(failed.join('\n') + '\n')
    process.exit(1)
  }
}

module.exports = { evaluatePreload, commandKeysFromPolicy, signatureDrift }

if (require.main === module) main()
