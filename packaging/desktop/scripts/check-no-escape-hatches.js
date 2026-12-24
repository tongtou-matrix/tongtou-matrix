'use strict'

const fs = require('fs')
const path = require('path')
const { API } = require('typescript/sync')
const ast = require('typescript/ast')
const { visitEachChild } = require('typescript/ast/visitor')

function parseSource(fileName, text) {
  const api = new API()
  const scriptKind = fileName.endsWith('.d.ts') || fileName.endsWith('.ts') ? ast.ScriptKind.TS : ast.ScriptKind.JS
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

function nestedAssertion(node) {
  let inner = node.expression
  if (inner && inner.kind === ast.SyntaxKind.ParenthesizedExpression) inner = inner.expression
  return !!(inner && (inner.kind === ast.SyntaxKind.AsExpression || inner.kind === ast.SyntaxKind.TypeAssertionExpression))
}

function exposeName(node) {
  if (!node) return ''
  if (node.kind === ast.SyntaxKind.Identifier) return textOf(node)
  if (node.kind === ast.SyntaxKind.ShorthandPropertyAssignment) return textOf(node.name)
  if (node.kind === ast.SyntaxKind.PropertyAssignment && node.initializer && node.initializer.kind === ast.SyntaxKind.Identifier) return textOf(node.initializer)
  return ''
}

function scanText(text, fileName) {
  const rules = []
  if (text.includes('@ts-ignore')) rules.push('TS_IGNORE')
  if (text.includes('@ts-nocheck')) rules.push('TS_NOCHECK')
  if (text.includes('@ts-expect-error')) rules.push('TS_EXPECT_ERROR')
  const parsed = parseSource(fileName || 'scan.ts', text)
  try {
    walk(parsed.sourceFile, (node) => {
      if (node.kind === ast.SyntaxKind.AnyKeyword) rules.push('EXPLICIT_ANY')
      if (node.kind === ast.SyntaxKind.AsExpression && node.type && node.type.kind === ast.SyntaxKind.AnyKeyword) rules.push('AS_ANY')
      if ((node.kind === ast.SyntaxKind.AsExpression || node.kind === ast.SyntaxKind.TypeAssertionExpression) && nestedAssertion(node)) {
        rules.push('DOUBLE_ASSERTION')
      }
      if (node.kind === ast.SyntaxKind.PropertyAccessExpression && textOf(node.name) === 'sendSync') rules.push('SEND_SYNC')
      if (node.kind === ast.SyntaxKind.CallExpression && node.expression && node.expression.kind === ast.SyntaxKind.PropertyAccessExpression && textOf(node.expression.name) === 'exposeInMainWorld') {
        const args = node.arguments || []
        for (let i = 1; i < args.length; i += 1) {
          const name = exposeName(args[i])
          if (name === 'ipcRenderer') rules.push('EXPOSE_IPC_RENDERER')
          if (name === 'event') rules.push('EXPOSE_EVENT')
          if (args[i] && args[i].kind === ast.SyntaxKind.ObjectLiteralExpression) {
            for (const property of args[i].properties || []) {
              const propertyName = exposeName(property)
              if (propertyName === 'ipcRenderer') rules.push('EXPOSE_IPC_RENDERER')
              if (propertyName === 'event') rules.push('EXPOSE_EVENT')
            }
          }
        }
      }
    })
  } finally {
    parsed.dispose()
  }
  return [...new Set(rules)].sort()
}

function sourceFiles(dir, out) {
  if (!fs.existsSync(dir)) return out
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name)
    if (entry.isDirectory()) sourceFiles(full, out)
    else if (entry.name.endsWith('.ts') || entry.name.endsWith('.d.ts')) out.push(full)
  }
  return out
}

function main() {
  const root = path.join(__dirname, '..')
  const files = sourceFiles(path.join(root, 'src'), [])
  const failures = []
  for (const file of files) {
    const rules = scanText(fs.readFileSync(file, 'utf8'), file)
    if (rules.length) failures.push(path.relative(root, file) + ': ' + rules.join(','))
  }
  if (failures.length) {
    process.stderr.write(failures.join('\n') + '\n')
    process.exit(1)
  }
}

module.exports = { scanText }

if (require.main === module) main()
