'use strict'

const fs = require('fs')
const path = require('path')
const { checkOpenExternal } = require('./allowlist')
const { isAllowedCommand, isTongtouAppURL } = require('./bridge_policy')

const NO_ARG = new Set([
  'app.getVersion',
  'window.minimize',
  'window.maximize',
  'window.close',
  'dialog.pickDirectory',
  'update.check',
  'update.apply',
  'core.status',
])

function appendAudit(file, record) {
  const line = JSON.stringify({
    at: new Date().toISOString(),
    command: record.command || '',
    ok: !!record.ok,
    reason: record.reason || '',
    host: record.host || '',
  }) + '\n'
  fs.mkdirSync(path.dirname(file), { recursive: true })
  fs.appendFileSync(file, line, { mode: 0o600 })
}

function frameURL(event) {
  if (event && event.senderFrame && typeof event.senderFrame.url === 'string') return event.senderFrame.url
  return ''
}

function isMainFrame(event) {
  if (!event || !event.senderFrame) return false
  if (event.senderFrame.parent) return false
  if (event.sender && event.sender.mainFrame && event.senderFrame !== event.sender.mainFrame) return false
  return true
}

function payloadAllowed(command, payload) {
  if (NO_ARG.has(command)) {
    if (payload == null) return true
    return typeof payload === 'object' && !Array.isArray(payload) && Object.keys(payload).length === 0
  }
  if (command !== 'shell.openExternal' || !payload || typeof payload !== 'object' || Array.isArray(payload)) {
    return false
  }
  const keys = Object.keys(payload).sort()
  return keys.length === 2 && keys[0] === 'url' && keys[1] === 'userGesture' &&
    typeof payload.url === 'string' && typeof payload.userGesture === 'boolean'
}

async function dispatchBridge(event, command, payload, deps) {
  const audit = (record) => appendAudit(deps.auditFile, record)
  if (!isMainFrame(event) || !isTongtouAppURL(frameURL(event))) {
    audit({ command, ok: false, reason: 'origin' })
    return { ok: false, reason: 'origin' }
  }
  if (!isAllowedCommand(command) || !payloadAllowed(command, payload)) {
    audit({ command: String(command), ok: false, reason: 'command' })
    return { ok: false, reason: 'command' }
  }
  if (command === 'shell.openExternal') {
    const decision = checkOpenExternal(payload.url, { userGesture: payload.userGesture === true })
    audit({ command, ok: decision.ok, reason: decision.reason || '', host: decision.host || '' })
    if (!decision.ok) return { ok: false, reason: decision.reason }
    await deps.openExternal(payload.url)
    return { ok: true, host: decision.host }
  }
  audit({ command, ok: true })
  if (command === 'app.getVersion') return { ok: true, version: deps.getVersion() }
  if (command === 'core.status') return { ok: true, state: deps.coreStatus() }
  if (command.startsWith('window.')) {
    deps.windowAction(command.slice('window.'.length))
    return { ok: true }
  }
  if (command === 'dialog.pickDirectory') {
    const dir = await deps.pickDirectory()
    return { ok: true, dir: dir || '' }
  }
  return { ok: true, accepted: true }
}

module.exports = { appendAudit, dispatchBridge, isMainFrame, payloadAllowed }
