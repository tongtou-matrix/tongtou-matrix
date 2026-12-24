'use strict'

const crypto = require('crypto')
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

const GESTURE_TTL_MS = 3000

function createGestureBroker(options = {}) {
  const ttlMs = options.ttlMs || GESTURE_TTL_MS
  const now = options.now || Date.now
  let current = null
  return {
    issue(spec) {
      if (!spec || spec.windowId == null || typeof spec.action !== 'string' || spec.action.length === 0) {
        return ''
      }
      const token = crypto.randomBytes(32).toString('hex')
      current = {
        token,
        windowId: spec.windowId,
        action: spec.action,
        expires: now() + ttlMs,
      }
      return token
    },
    consume(token, spec) {
      const saved = current
      current = null
      if (!saved || !spec) return false
      if (typeof token !== 'string' || token.length === 0 || token !== saved.token) return false
      if (saved.windowId !== spec.windowId) return false
      if (saved.action !== spec.action) return false
      if (now() >= saved.expires) return false
      return true
    },
    invalidate(windowId) {
      if (!current) return
      if (windowId == null || current.windowId === windowId) current = null
    },
  }
}

function contentsId(win) {
  const contents = win && win.webContents
  if (!contents || contents.id == null) return null
  return contents.id
}

function bindGestureInputs(win, gesture) {
  const send = (action) => {
    const windowId = contentsId(win)
    if (windowId == null) return
    const token = gesture.issue({ windowId, action })
    if (token) win.webContents.send('tongtou:gesture-token', token)
  }
  win.webContents.on('before-mouse-event', (_event, mouse) => {
    if (!mouse || mouse.type !== 'mouseDown') return
    send('shell.openExternal')
  })
  win.webContents.on('before-input-event', (_event, input) => {
    if (!input || input.type !== 'keyDown') return
    send('key')
  })
  const drop = () => gesture.invalidate(contentsId(win))
  win.on('blur', drop)
  win.webContents.on('will-navigate', drop)
  win.webContents.on('did-navigate', drop)
}

function bindSessionEnd(win, life) {
  win.on('session-end', () => life.onSessionEnd())
}

function appendAudit(file, record) {
  const line = JSON.stringify({
    at: new Date().toISOString(),
    command: record.command || '',
    ok: !!record.ok,
    reason: record.reason || '',
    host: record.host || '',
    phase: record.phase || '',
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
  return keys.length === 2 && keys[0] === 'gestureToken' && keys[1] === 'url' &&
    typeof payload.url === 'string' && typeof payload.gestureToken === 'string'
}

async function dispatchBridge(event, command, payload, deps) {
  const audit = (record) => appendAudit(deps.auditFile, record)
  if (!isMainFrame(event) || !isTongtouAppURL(frameURL(event))) {
    audit({ command, ok: false, reason: 'origin', phase: 'admit' })
    return { ok: false, reason: 'origin' }
  }
  if (!isAllowedCommand(command) || !payloadAllowed(command, payload)) {
    audit({ command: String(command), ok: false, reason: 'command', phase: 'admit' })
    return { ok: false, reason: 'command' }
  }
  if (command === 'shell.openExternal') {
    const trusted = typeof deps.consumeGesture === 'function' &&
      deps.consumeGesture(payload.gestureToken, {
        windowId: event.sender && event.sender.id,
        action: command,
      }) === true
    const decision = checkOpenExternal(payload.url, { userGesture: trusted })
    audit({
      command,
      ok: decision.ok,
      reason: decision.reason || '',
      host: decision.host || '',
      phase: 'admit',
    })
    if (!decision.ok) return { ok: false, reason: decision.reason }
    try {
      await deps.openExternal(payload.url)
    } catch {
      audit({ command, ok: false, reason: 'execution-failed', host: decision.host || '', phase: 'execution' })
      return { ok: false, reason: 'execution-failed' }
    }
    audit({ command, ok: true, host: decision.host || '', phase: 'execution' })
    return { ok: true, host: decision.host }
  }
  audit({ command, ok: true, phase: 'admit' })
  if (command === 'update.check' || command === 'update.apply') {
    audit({ command, ok: false, reason: 'unavailable', phase: 'execution' })
    return { ok: false, reason: 'unavailable' }
  }
  try {
    if (command === 'app.getVersion') {
      const version = deps.getVersion()
      audit({ command, ok: true, phase: 'execution' })
      return { ok: true, version }
    }
    if (command === 'core.status') {
      const coreState = deps.coreStatus()
      audit({ command, ok: true, phase: 'execution' })
      return { ok: true, state: coreState }
    }
    if (command.startsWith('window.')) {
      const acted = deps.windowAction(command.slice('window.'.length))
      if (acted !== true) {
        audit({ command, ok: false, reason: 'unavailable', phase: 'execution' })
        return { ok: false, reason: 'unavailable' }
      }
      audit({ command, ok: true, phase: 'execution' })
      return { ok: true }
    }
    if (command === 'dialog.pickDirectory') {
      const dir = await deps.pickDirectory()
      audit({ command, ok: true, phase: 'execution' })
      return { ok: true, dir: dir || '' }
    }
  } catch {
    audit({ command, ok: false, reason: 'execution-failed', phase: 'execution' })
    return { ok: false, reason: 'execution-failed' }
  }
  audit({ command, ok: false, reason: 'unavailable', phase: 'execution' })
  return { ok: false, reason: 'unavailable' }
}

module.exports = {
  GESTURE_TTL_MS,
  appendAudit,
  bindGestureInputs,
  bindSessionEnd,
  createGestureBroker,
  dispatchBridge,
  isMainFrame,
  payloadAllowed,
}
