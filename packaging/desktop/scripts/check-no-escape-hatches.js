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

function leadingTrivia(node, sourceFile) {
  if (!node || typeof node.getStart !== 'function') return ''
  const start = node.getStart(sourceFile, false)
  if (typeof start !== 'number' || start < node.pos) return ''
  return sourceFile.text.slice(node.pos, start)
}

function accessName(node) {
  if (!node) return ''
  if (node.kind === ast.SyntaxKind.PropertyAccessExpression) return textOf(node.name)
  if (node.kind === ast.SyntaxKind.ElementAccessExpression) {
    return staticComputedName(node.argumentExpression)
  }
  return ''
}

function containsName(node, names) {
  if (!node) return false
  if (node.kind === ast.SyntaxKind.Identifier && names.has(textOf(node))) return true
  let found = false
  visitEachChild(node, (child) => {
    if (!found && containsName(child, names)) found = true
    return child
  }, undefined)
  return found
}

function containsExposed(node, names) {
  if (!node) return false
  if (node.kind === ast.SyntaxKind.FunctionExpression || node.kind === ast.SyntaxKind.ArrowFunction || node.kind === ast.SyntaxKind.FunctionDeclaration || node.kind === ast.SyntaxKind.MethodDeclaration || node.kind === ast.SyntaxKind.Constructor || node.kind === ast.SyntaxKind.GetAccessor || node.kind === ast.SyntaxKind.SetAccessor) {
    return false
  }
  if (node.kind === ast.SyntaxKind.Identifier && names.has(textOf(node))) return true
  let found = false
  visitEachChild(node, (child) => {
    if (!found && containsExposed(child, names)) found = true
    return child
  }, undefined)
  return found
}

function listenerParam(node) {
  if (node.kind !== ast.SyntaxKind.CallExpression) return ''
  const name = accessName(node.expression)
  if (name !== 'on' && name !== 'once' && name !== 'addListener' && name !== 'addEventListener') return ''
  const args = node.arguments || []
  const fn = args[args.length - 1]
  if (!fn || (fn.kind !== ast.SyntaxKind.ArrowFunction && fn.kind !== ast.SyntaxKind.FunctionExpression)) return ''
  const first = fn.parameters && fn.parameters[0]
  if (!first || !first.name || first.name.kind !== ast.SyntaxKind.Identifier) return ''
  return textOf(first.name)
}

function isTypePosition(node) {
  const parent = node.parent
  if (!parent) return false
  if (parent.kind === ast.SyntaxKind.TypeReference && parent.typeName === node) return true
  if (parent.kind === ast.SyntaxKind.ExpressionWithTypeArguments && parent.expression === node) return true
  if (parent.kind === ast.SyntaxKind.TypeQuery || parent.kind === ast.SyntaxKind.ImportSpecifier || parent.kind === ast.SyntaxKind.QualifiedName) return true
  return false
}

function bindingSets(sourceFile) {
  const decls = []
  const ipc = new Set(['ipcRenderer'])
  const event = new Set(['event'])
  const typeOnly = new Set()
  walk(sourceFile, (node) => {
    const listened = listenerParam(node)
    if (listened) event.add(listened)
    if (node.kind === ast.SyntaxKind.ImportDeclaration && node.importClause) {
      const named = node.importClause.namedBindings
      const clauseType = !!node.importClause.isTypeOnly
      if (named && named.kind === ast.SyntaxKind.NamedImports) {
        for (const spec of named.elements || []) {
          if (clauseType || spec.isTypeOnly) typeOnly.add(textOf(spec.name))
        }
      }
    }
    if (node.kind === ast.SyntaxKind.ImportDeclaration && node.importClause && !node.importClause.isTypeOnly) {
      const named = node.importClause.namedBindings
      if (named && named.kind === ast.SyntaxKind.NamedImports) {
        for (const spec of named.elements || []) {
          if (spec.isTypeOnly) continue
          const imported = spec.propertyName ? textOf(spec.propertyName) : textOf(spec.name)
          if (imported === 'ipcRenderer') ipc.add(textOf(spec.name))
        }
      }
    }
    if (node.kind === ast.SyntaxKind.VariableDeclaration && node.name && node.name.kind === ast.SyntaxKind.Identifier && node.initializer) {
      decls.push([textOf(node.name), node.initializer])
    }
  })
  let changed = true
  while (changed) {
    changed = false
    for (const [name, init] of decls) {
      if (!ipc.has(name) && containsName(init, ipc)) {
        ipc.add(name)
        changed = true
      }
      if (!event.has(name) && containsName(init, event)) {
        event.add(name)
        changed = true
      }
    }
  }
  return { ipc, event, typeOnly }
}

function isUnknownType(typeNode) {
  if (!typeNode) return false
  if (typeNode.kind === ast.SyntaxKind.UnknownKeyword) return true
  if (typeNode.kind === ast.SyntaxKind.TypeReference && textOf(typeNode.typeName) === 'Promise') {
    const arg = typeNode.typeArguments && typeNode.typeArguments[0]
    return !!(arg && arg.kind === ast.SyntaxKind.UnknownKeyword)
  }
  return false
}

function isNarrowed(node) {
  const parent = node.parent
  if (!parent) return false
  if ((parent.kind === ast.SyntaxKind.AsExpression || parent.kind === ast.SyntaxKind.TypeAssertionExpression) && parent.expression === node && parent.type && parent.type.kind === ast.SyntaxKind.UnknownKeyword) {
    return true
  }
  return parent.kind === ast.SyntaxKind.VariableDeclaration && parent.initializer === node && isUnknownType(parent.type)
}

function isJsonParse(node) {
  return node.kind === ast.SyntaxKind.CallExpression && accessName(node.expression) === 'parse' && node.expression.expression && textOf(node.expression.expression) === 'JSON'
}

function isIpcInvoke(node, ipc) {
  if (node.kind !== ast.SyntaxKind.CallExpression || accessName(node.expression) !== 'invoke') return false
  const target = node.expression.expression
  return !!(target && containsName(target, ipc))
}

function isFunctionLike(node) {
  return !!node && (node.kind === ast.SyntaxKind.FunctionDeclaration || node.kind === ast.SyntaxKind.FunctionExpression || node.kind === ast.SyntaxKind.ArrowFunction || node.kind === ast.SyntaxKind.MethodDeclaration)
}

function binaryObjectTypeof(node, name) {
  if (!node || node.kind !== ast.SyntaxKind.TypeOfExpression) return false
  if (!node.expression || node.expression.kind !== ast.SyntaxKind.Identifier || textOf(node.expression) !== name) return false
  const parent = node.parent
  return !!(parent && parent.kind === ast.SyntaxKind.BinaryExpression && textOf(parent.right) === 'object')
}

function bodyChecksIdentifier(root, name) {
  let found = false
  const visit = (node) => {
    if (!node || found) return
    if (node !== root && isFunctionLike(node)) return
    if (binaryObjectTypeof(node, name)) {
      found = true
      return
    }
    visitEachChild(node, (child) => {
      visit(child)
      return child
    }, undefined)
  }
  visit(root)
  return found
}

function thenResponseChecked(scope, promiseName) {
  let found = false
  const visit = (node) => {
    if (!node || found) return
    if (node !== scope && isFunctionLike(node)) return
    if (node.kind === ast.SyntaxKind.CallExpression && accessName(node.expression) === 'then') {
      const receiver = node.expression.expression
      const callback = node.arguments && node.arguments[0]
      const param = callback && callback.parameters && callback.parameters[0]
      if (receiver && receiver.kind === ast.SyntaxKind.Identifier && textOf(receiver) === promiseName && param && param.name && param.name.kind === ast.SyntaxKind.Identifier && bodyChecksIdentifier(callback, textOf(param.name))) {
        found = true
        return
      }
    }
    visitEachChild(node, (child) => {
      visit(child)
      return child
    }, undefined)
  }
  visit(scope)
  return found
}

function sourceRoot(node) {
  let current = node
  while (current && current.parent) current = current.parent
  return current
}

function isPromiseUnknownType(typeNode) {
  if (!typeNode || typeNode.kind !== ast.SyntaxKind.TypeReference || textOf(typeNode.typeName) !== 'Promise') return false
  const arg = typeNode.typeArguments && typeNode.typeArguments[0]
  return !!(arg && arg.kind === ast.SyntaxKind.UnknownKeyword)
}

function invokeBinding(invokeNode) {
  let current = invokeNode.parent
  if (current && (current.kind === ast.SyntaxKind.AsExpression || current.kind === ast.SyntaxKind.TypeAssertionExpression) && current.expression === invokeNode) {
    current = current.parent
  }
  if (current && current.kind === ast.SyntaxKind.AwaitExpression) current = current.parent
  if (!current || current.kind !== ast.SyntaxKind.VariableDeclaration || !current.name || current.name.kind !== ast.SyntaxKind.Identifier) return null
  return { name: textOf(current.name), typeNode: current.type }
}

function responseChecked(invokeNode) {
  const binding = invokeBinding(invokeNode)
  if (!binding) return false
  const scope = enclosingFunction(invokeNode) || sourceRoot(invokeNode)
  if (isPromiseUnknownType(binding.typeNode)) return thenResponseChecked(scope, binding.name)
  if (binding.typeNode && binding.typeNode.kind === ast.SyntaxKind.UnknownKeyword) return bodyChecksIdentifier(scope, binding.name)
  return false
}

function isImportBindingName(node) {
  const parent = node.parent
  if (!parent) return false
  if (parent.kind === ast.SyntaxKind.ImportSpecifier && parent.name === node) return true
  if (parent.kind === ast.SyntaxKind.ImportClause && parent.name === node) return true
  if (parent.kind === ast.SyntaxKind.NamespaceImport && parent.name === node) return true
  return false
}

function valueImportTypeOnly(sourceFile) {
  const names = new Set()
  walk(sourceFile, (node) => {
    if (node.kind !== ast.SyntaxKind.ImportDeclaration || !node.importClause || node.importClause.isTypeOnly) return
    if (node.importClause.name) names.add(textOf(node.importClause.name))
    const named = node.importClause.namedBindings
    if (!named) return
    if (named.kind === ast.SyntaxKind.NamespaceImport && named.name) names.add(textOf(named.name))
    if (named.kind !== ast.SyntaxKind.NamedImports) return
    for (const spec of named.elements || []) {
      if (!spec.isTypeOnly) names.add(textOf(spec.name))
    }
  })
  const uses = new Map()
  for (const name of names) uses.set(name, { type: 0, value: 0 })
  walk(sourceFile, (node) => {
    if (node.kind !== ast.SyntaxKind.Identifier || !uses.has(textOf(node)) || isImportBindingName(node)) return
    const slot = uses.get(textOf(node))
    if (isTypePosition(node)) slot.type += 1
    else slot.value += 1
  })
  for (const slot of uses.values()) {
    if (slot.type > 0 && slot.value === 0) return true
  }
  return false
}

function enclosingFunction(node) {
  let current = node
  while (current) {
    if (current.kind === ast.SyntaxKind.FunctionDeclaration || current.kind === ast.SyntaxKind.FunctionExpression || current.kind === ast.SyntaxKind.ArrowFunction || current.kind === ast.SyntaxKind.MethodDeclaration) {
      return current
    }
    current = current.parent
  }
  return null
}

const FS_SYNC_NAMES = new Set([
  'readFileSync', 'writeFileSync', 'appendFileSync', 'mkdirSync', 'statSync', 'lstatSync', 'fstatSync',
  'realpathSync', 'existsSync', 'readdirSync', 'unlinkSync', 'rmSync', 'rmdirSync', 'renameSync',
  'copyFileSync', 'cpSync', 'chmodSync', 'chownSync', 'openSync', 'readSync', 'writeSync', 'closeSync',
  'fsyncSync', 'fdatasyncSync', 'accessSync', 'truncateSync', 'mkdtempSync', 'symlinkSync', 'readlinkSync',
  'linkSync', 'opendirSync', 'ftruncateSync', 'utimesSync', 'futimesSync', 'lutimesSync', 'writevSync',
  'readvSync', 'statfsSync',
])

function staticComputedName(node) {
  if (!node) return ''
  if (node.kind === ast.SyntaxKind.StringLiteral || node.kind === ast.SyntaxKind.NoSubstitutionTemplateLiteral) return textOf(node)
  return ''
}

function isFsSyncAPI(name) {
  return !!name && name !== 'generateKeyPairSync' && (FS_SYNC_NAMES.has(name) || /Sync$/.test(name))
}

function fsSyncUsed(sourceFile) {
  let hit = false
  const scopes = [new Map()]
  const current = () => scopes[scopes.length - 1]
  const lookup = (name) => {
    for (let i = scopes.length - 1; i >= 0; i -= 1) {
      if (scopes[i].has(name)) return scopes[i].get(name)
    }
    return null
  }
  const bind = (name, info) => {
    if (name) current().set(name, info)
  }
  const assign = (name, info) => {
    for (let i = scopes.length - 1; i >= 0; i -= 1) {
      if (scopes[i].has(name)) {
        scopes[i].set(name, info)
        return
      }
    }
    bind(name, info)
  }
  const requireSpec = (node) => {
    if (!node || node.kind !== ast.SyntaxKind.CallExpression) return ''
    const callee = node.expression
    if (!callee || callee.kind !== ast.SyntaxKind.Identifier || textOf(callee) !== 'require') return ''
    return staticComputedName(node.arguments && node.arguments[0]) || textOf(node.arguments && node.arguments[0])
  }
  const moduleKind = (spec) => (spec && spec.includes('promises') ? 'module-promises' : 'module')
  const elementKey = (node) => {
    const direct = staticComputedName(node)
    if (direct) return direct
    if (node && node.kind === ast.SyntaxKind.Identifier) {
      const found = lookup(textOf(node))
      if (found && found.constText) return found.constText
    }
    return ''
  }
  const resolve = (node) => {
    if (!node) return { kind: 'unknown' }
    if (node.kind === ast.SyntaxKind.ParenthesizedExpression) return resolve(node.expression)
    if (node.kind === ast.SyntaxKind.Identifier) return lookup(textOf(node)) || { kind: 'unknown' }
    const required = requireSpec(node)
    if (fsModuleSpecifier(required)) return { kind: moduleKind(required) }
    if (node.kind === ast.SyntaxKind.PropertyAccessExpression) {
      const base = resolve(node.expression)
      const name = textOf(node.name)
      if ((base.kind === 'module' || base.kind === 'module-promises') && name === 'promises') return { kind: 'module-promises' }
      if (base.kind === 'sync' || ((base.kind === 'module' || base.kind === 'module-promises') && isFsSyncAPI(name))) {
        hit = true
        return { kind: 'sync' }
      }
      if (base.kind === 'module' || base.kind === 'module-promises') return { kind: 'other' }
      return { kind: base.kind === 'unknown' ? 'unknown' : 'other' }
    }
    if (node.kind === ast.SyntaxKind.ElementAccessExpression) {
      const base = resolve(node.expression)
      const key = elementKey(node.argumentExpression)
      if ((base.kind === 'module' || base.kind === 'module-promises') && isFsSyncAPI(key)) return { kind: 'sync' }
      if (base.kind === 'unknown') return { kind: 'unknown' }
      return { kind: 'other' }
    }
    if (node.kind === ast.SyntaxKind.ObjectLiteralExpression) return { kind: 'other' }
    return { kind: 'unknown' }
  }
  const fromModule = (info) => info && (info.kind === 'module' || info.kind === 'module-promises' || info.kind === 'sync')
  const bindingName = (node) => {
    if (!node) return ''
    if (node.kind === ast.SyntaxKind.ComputedPropertyName) return elementKey(node.expression)
    return textOf(node)
  }
  const notePattern = (pattern, source, forceUnknown) => {
    if (!pattern || pattern.kind !== ast.SyntaxKind.ObjectBindingPattern) return
    for (const el of pattern.elements || []) {
      const prop = el.propertyName ? bindingName(el.propertyName) : bindingName(el.name)
      const local = textOf(el.name)
      if (source && source.kind === 'other') {
        bind(local, { kind: 'other' })
        continue
      }
      if (fromModule(source) && isFsSyncAPI(prop)) {
        hit = true
        bind(local, { kind: 'sync' })
        continue
      }
      if (fromModule(source)) {
        bind(local, { kind: 'other' })
        continue
      }
      if (forceUnknown && isFsSyncAPI(prop)) {
        hit = true
        bind(local, { kind: 'sync' })
      }
    }
  }
  const noteAssignObject = (literal, source) => {
    if (!fromModule(source)) return
    for (const prop of literal.properties || []) {
      const key = bindingName(prop.name)
      if (!isFsSyncAPI(key)) continue
      hit = true
      if (prop.kind === ast.SyntaxKind.PropertyAssignment && prop.initializer && prop.initializer.kind === ast.SyntaxKind.Identifier) {
        bind(textOf(prop.initializer), { kind: 'sync' })
      }
      if (prop.kind === ast.SyntaxKind.ShorthandPropertyAssignment) bind(key, { kind: 'sync' })
    }
  }
  const declarationIsConst = (node) => {
    const list = node.parent
    return !!(list && typeof list.flags === 'number' && (list.flags & 2) !== 0)
  }
  const opensScope = (node) => node.kind === ast.SyntaxKind.Block || node.kind === ast.SyntaxKind.FunctionDeclaration || node.kind === ast.SyntaxKind.FunctionExpression || node.kind === ast.SyntaxKind.ArrowFunction || node.kind === ast.SyntaxKind.MethodDeclaration || node.kind === ast.SyntaxKind.Constructor || node.kind === ast.SyntaxKind.GetAccessor || node.kind === ast.SyntaxKind.SetAccessor || node.kind === ast.SyntaxKind.ModuleBlock || node.kind === ast.SyntaxKind.CaseClause || node.kind === ast.SyntaxKind.DefaultClause || node.kind === ast.SyntaxKind.CatchClause
  const functionLike = (node) => node.kind === ast.SyntaxKind.FunctionDeclaration || node.kind === ast.SyntaxKind.FunctionExpression || node.kind === ast.SyntaxKind.ArrowFunction || node.kind === ast.SyntaxKind.MethodDeclaration || node.kind === ast.SyntaxKind.Constructor || node.kind === ast.SyntaxKind.GetAccessor || node.kind === ast.SyntaxKind.SetAccessor
  const shadowPlainParam = (param) => {
    if (!param || !param.name || param.name.kind !== ast.SyntaxKind.Identifier) return
    const source = resolve(param.initializer)
    if (fromModule(source) || source.kind === 'sync') bind(textOf(param.name), source)
    else bind(textOf(param.name), { kind: 'unknown' })
  }
  const absorb = (node) => {
    if (node.kind === ast.SyntaxKind.ImportDeclaration && node.moduleSpecifier && fsModuleSpecifier(textOf(node.moduleSpecifier))) {
      const clause = node.importClause
      if (!clause || clause.isTypeOnly) return
      const kind = moduleKind(textOf(node.moduleSpecifier))
      if (clause.name) bind(textOf(clause.name), { kind })
      const named = clause.namedBindings
      if (named && named.kind === ast.SyntaxKind.NamespaceImport) bind(textOf(named.name), { kind })
      if (named && named.kind === ast.SyntaxKind.NamedImports) {
        for (const spec of named.elements || []) {
          if (spec.isTypeOnly) continue
          const imported = spec.propertyName ? textOf(spec.propertyName) : textOf(spec.name)
          if (isFsSyncAPI(imported)) {
            hit = true
            bind(textOf(spec.name), { kind: 'sync' })
          }
        }
      }
    }
    if (node.kind === ast.SyntaxKind.VariableDeclaration && node.name) {
      const source = resolve(node.initializer)
      if (node.name.kind === ast.SyntaxKind.Identifier) {
        const name = textOf(node.name)
        if (fromModule(source) || source.kind === 'other') {
          bind(name, source)
          if (source.kind === 'sync') hit = true
        }
        else if (node.initializer && declarationIsConst(node) && (node.initializer.kind === ast.SyntaxKind.StringLiteral || node.initializer.kind === ast.SyntaxKind.NoSubstitutionTemplateLiteral)) {
          bind(name, { kind: 'other', constText: textOf(node.initializer) })
        } else bind(name, { kind: 'unknown' })
      } else notePattern(node.name, source, false)
    }
    if (node.kind === ast.SyntaxKind.Parameter) {
      if (node.name && node.name.kind === ast.SyntaxKind.Identifier) {
        const source = resolve(node.initializer)
        if (fromModule(source) || source.kind === 'sync') bind(textOf(node.name), source)
        else bind(textOf(node.name), { kind: 'unknown' })
      } else notePattern(node.name, resolve(node.initializer), !node.initializer)
    }
    if (node.kind === ast.SyntaxKind.BinaryExpression && node.operatorToken && node.operatorToken.kind === ast.SyntaxKind.EqualsToken) {
      let left = node.left
      while (left && left.kind === ast.SyntaxKind.ParenthesizedExpression) left = left.expression
      if (left && left.kind === ast.SyntaxKind.Identifier) assign(textOf(left), resolve(node.right))
      if (left && left.kind === ast.SyntaxKind.ObjectLiteralExpression) noteAssignObject(left, resolve(node.right))
      if (left && left.kind === ast.SyntaxKind.ObjectBindingPattern) notePattern(left, resolve(node.right), false)
    }
    if (node.kind === ast.SyntaxKind.CallExpression) {
      const resolved = resolve(node.expression)
      if (resolved.kind === 'sync') hit = true
    }
  }
  const walkScoped = (node) => {
    if (!node || typeof node.kind !== 'number') return
    const opened = opensScope(node)
    if (opened) scopes.push(new Map())
    if (functionLike(node)) {
      for (const param of node.parameters || []) shadowPlainParam(param)
    }
    absorb(node)
    visitEachChild(node, (child) => {
      walkScoped(child)
      return child
    }, undefined)
    if (opened) scopes.pop()
  }
  walkScoped(sourceFile)
  return hit
}

function fsModuleSpecifier(text) {
  return text === 'fs' || text === 'node:fs' || text === 'fs/promises' || text === 'node:fs/promises'
}

function scanText(text, fileName) {
  const rules = []
  const parsed = parseSource(fileName || 'scan.ts', text)
  try {
    const comments = []
    walk(parsed.sourceFile, (node) => {
      comments.push(leadingTrivia(node, parsed.sourceFile))
    })
    const trivia = comments.join('\n')
    if (trivia.includes('@ts-ignore')) rules.push('TS_IGNORE')
    if (trivia.includes('@ts-nocheck')) rules.push('TS_NOCHECK')
    if (trivia.includes('@ts-expect-error')) rules.push('TS_EXPECT_ERROR')
    const { ipc, event, typeOnly } = bindingSets(parsed.sourceFile)
    if (valueImportTypeOnly(parsed.sourceFile)) rules.push('VALUE_IMPORT_TYPE_ONLY')
    if (fsSyncUsed(parsed.sourceFile)) rules.push('FS_SYNC')
    walk(parsed.sourceFile, (node) => {
      if (node.kind === ast.SyntaxKind.Identifier && typeOnly.has(textOf(node)) && !isTypePosition(node)) {
        rules.push('TYPE_ONLY_VALUE')
      }
      if (node.kind === ast.SyntaxKind.AnyKeyword) rules.push('EXPLICIT_ANY')
      if (node.kind === ast.SyntaxKind.AsExpression && node.type && node.type.kind === ast.SyntaxKind.AnyKeyword) rules.push('AS_ANY')
      if ((node.kind === ast.SyntaxKind.AsExpression || node.kind === ast.SyntaxKind.TypeAssertionExpression) && nestedAssertion(node)) {
        rules.push('DOUBLE_ASSERTION')
      }
      if (accessName(node) === 'sendSync') rules.push('SEND_SYNC')
      if (node.kind === ast.SyntaxKind.ImportDeclaration && node.importClause && !node.importClause.isTypeOnly) {
        const named = node.importClause.namedBindings
        if (named && named.kind === ast.SyntaxKind.NamedImports) {
          for (const spec of named.elements || []) {
            if (spec.isTypeOnly) continue
            const imported = spec.propertyName ? textOf(spec.propertyName) : textOf(spec.name)
            if (imported === 'ipcRenderer') rules.push('IMPORT_IPC_RENDERER')
          }
        }
      }
      if (node.kind === ast.SyntaxKind.CallExpression && node.expression && accessName(node.expression) === 'exposeInMainWorld') {
        const args = node.arguments || []
        for (let i = 1; i < args.length; i += 1) {
          if (containsExposed(args[i], ipc)) rules.push('EXPOSE_IPC_RENDERER')
          if (containsExposed(args[i], event)) rules.push('EXPOSE_EVENT')
        }
      }
      if (isJsonParse(node) && !isNarrowed(node)) rules.push('JSON_PARSE_UNNARROWED')
      if (isIpcInvoke(node, ipc) && !isNarrowed(node)) rules.push('INVOKE_UNNARROWED')
      if (isIpcInvoke(node, ipc) && isNarrowed(node) && !responseChecked(node)) rules.push('INVOKE_UNCHECKED')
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
