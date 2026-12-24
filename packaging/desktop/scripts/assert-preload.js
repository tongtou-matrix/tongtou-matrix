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

function commandKeysFromPolicy(text) {
  const parsed = parseSource('bridge_policy.ts', text, ast.ScriptKind.TS)
  const keys = []
  try {
    walk(parsed.sourceFile, (node) => {
      if (node.kind === ast.SyntaxKind.PropertyAssignment && node.name && node.name.kind === ast.SyntaxKind.StringLiteral) {
        keys.push(textOf(node.name))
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
    if (node.kind !== ast.SyntaxKind.ArrayLiteralExpression || !node.elements) return
    const texts = []
    for (const element of node.elements) {
      if (!element || element.kind !== ast.SyntaxKind.StringLiteral) return
      texts.push(textOf(element))
    }
    if (texts.indexOf('app.getVersion') >= 0) found = texts
  })
  return found || []
}

function sameSet(left, right) {
  if (left.length !== right.length) return false
  const seen = new Set(left)
  return right.every((item) => seen.has(item))
}

function evaluatePreload(text, policyText) {
  const rules = []
  const parsed = parseSource('preload.js', text, ast.ScriptKind.JS)
  try {
    const aliases = new Set()
    let electronRequires = 0
    walk(parsed.sourceFile, (node) => {
      if (node.kind === ast.SyntaxKind.VariableDeclaration && node.initializer && node.initializer.kind === ast.SyntaxKind.Identifier && textOf(node.initializer) === 'require' && node.name && node.name.kind === ast.SyntaxKind.Identifier) {
        aliases.add(textOf(node.name))
      }
      if (node.kind === ast.SyntaxKind.CallExpression) {
        const callee = textOf(node.expression)
        const arg = node.arguments && node.arguments[0]
        const literal = arg && arg.kind === ast.SyntaxKind.StringLiteral ? textOf(arg) : null
        if (node.expression && node.expression.kind === ast.SyntaxKind.Identifier && callee === 'require' && literal === 'electron') {
          electronRequires += 1
        } else if (node.expression && node.expression.kind === ast.SyntaxKind.Identifier && aliases.has(callee)) {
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
  if (rules.length) {
    process.stderr.write(rules.join('\n') + '\n')
    process.exit(1)
  }
}

module.exports = { evaluatePreload, commandKeysFromPolicy }

if (require.main === module) main()
