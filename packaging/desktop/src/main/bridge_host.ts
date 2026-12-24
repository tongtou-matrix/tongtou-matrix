import * as crypto from 'crypto'
import * as fs from 'fs'
import * as path from 'path'
import type { BrowserWindow } from 'electron'
import { checkOpenExternal } from './allowlist.js'
import { COMMAND_SPECS, isAllowedCommand, isTongtouAppURL } from './bridge_policy.js'
import type { BridgeCommand, BridgeResponse, BridgeResult } from '../shared/bridge.js'

const NO_ARG = new Set(Object.keys(COMMAND_SPECS).filter((command) => COMMAND_SPECS[command as BridgeCommand].arg === 'none'))

const GESTURE_TTL_MS = 3000

interface GestureSpec {
  windowId?: number | null | undefined
  action?: string | undefined
}

interface SavedGesture {
  token: string
  windowId: number
  action: string
  expires: number
}

export function createGestureBroker(options: { ttlMs?: number; now?: () => number } = {}) {
  const ttlMs = options.ttlMs || GESTURE_TTL_MS
  const now = options.now || Date.now
  let current: SavedGesture | null = null
  return {
    issue(spec: GestureSpec | null | undefined) {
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
    consume(token: unknown, spec: GestureSpec | null | undefined) {
      const saved = current
      current = null
      if (!saved || !spec) return false
      if (typeof token !== 'string' || token.length === 0 || token !== saved.token) return false
      if (saved.windowId !== spec.windowId) return false
      if (saved.action !== spec.action) return false
      if (now() >= saved.expires) return false
      return true
    },
    invalidate(windowId: number | null | undefined) {
      if (!current) return
      if (windowId == null || current.windowId === windowId) current = null
    },
  }
}

function contentsId(win: BrowserWindow | null | undefined): number | null {
  const contents = win && win.webContents
  if (!contents || contents.id == null) return null
  return contents.id
}

export function bindGestureInputs(win: BrowserWindow, gesture: ReturnType<typeof createGestureBroker>): void {
  const send = (action: string) => {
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

export function bindSessionEnd(win: BrowserWindow, life: { onSessionEnd: () => void }): void {
  win.on('session-end', () => life.onSessionEnd())
}

interface AuditRecord {
  command?: unknown
  ok?: unknown
  reason?: unknown
  host?: unknown
  phase?: unknown
}

export function appendAudit(file: string, record: AuditRecord): void {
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

interface FrameLike {
  url?: unknown
  parent?: unknown
}

interface BridgeEvent {
  senderFrame?: FrameLike | null
  sender?: { id?: number; mainFrame?: FrameLike | null } | null
}

function frameURL(event: BridgeEvent | null | undefined): string {
  if (event && event.senderFrame && typeof event.senderFrame.url === 'string') return event.senderFrame.url
  return ''
}

export function isMainFrame(event: BridgeEvent | null | undefined): boolean {
  if (!event || !event.senderFrame) return false
  if (event.senderFrame.parent) return false
  if (event.sender && event.sender.mainFrame && event.senderFrame !== event.sender.mainFrame) return false
  return true
}

function isPlainRecord(payload: unknown): payload is Record<string, unknown> {
  return typeof payload === 'object' && payload !== null && !Array.isArray(payload)
}

export function payloadAllowed(command: string, payload: unknown): boolean {
  if (NO_ARG.has(command)) {
    if (payload == null) return true
    return isPlainRecord(payload) && Object.keys(payload).length === 0
  }
  if (command !== 'shell.openExternal' || !isPlainRecord(payload)) return false
  const keys = Object.keys(payload).sort()
  const first = keys[0]
  const second = keys[1]
  return keys.length === 2 && first === 'gestureToken' && second === 'url' &&
    typeof payload['url'] === 'string' && typeof payload['gestureToken'] === 'string'
}

interface BridgeDeps {
  auditFile: string
  consumeGesture?: (token: unknown, spec: GestureSpec) => boolean
  openExternal: (url: string) => unknown
  getVersion: () => string
  coreStatus: () => string
  windowAction: (name: string) => boolean
  pickDirectory: () => Promise<string>
}

function openFields(payload: unknown): { url: string; gestureToken: string } {
  if (!isPlainRecord(payload)) return { url: '', gestureToken: '' }
  return {
    url: typeof payload['url'] === 'string' ? payload['url'] : '',
    gestureToken: typeof payload['gestureToken'] === 'string' ? payload['gestureToken'] : '',
  }
}

function openExternalResult(
  event: BridgeEvent | null | undefined,
  payload: unknown,
  deps: BridgeDeps,
  audit: (record: AuditRecord) => void,
): Promise<BridgeResult<'shell.openExternal'>> {
  const fields = openFields(payload)
  const trusted = typeof deps.consumeGesture === 'function' &&
    deps.consumeGesture(fields.gestureToken, {
      windowId: event && event.sender && event.sender.id,
      action: 'shell.openExternal',
    }) === true
  const decision = checkOpenExternal(fields.url, { userGesture: trusted })
  audit({
    command: 'shell.openExternal',
    ok: decision.ok,
    reason: decision.reason || '',
    host: decision.host || '',
    phase: 'admit',
  })
  if (!decision.ok) return Promise.resolve({ ok: false, reason: decision.reason })
  return Promise.resolve(deps.openExternal(fields.url)).then(() => {
    audit({ command: 'shell.openExternal', ok: true, host: decision.host || '', phase: 'execution' })
    const accepted: BridgeResult<'shell.openExternal'> = { ok: true, host: decision.host || '' }
    return accepted
  }, () => {
    audit({ command: 'shell.openExternal', ok: false, reason: 'execution-failed', host: decision.host || '', phase: 'execution' })
    const rejected: BridgeResult<'shell.openExternal'> = { ok: false, reason: 'execution-failed' }
    return rejected
  })
}

function versionResult(deps: BridgeDeps, audit: (record: AuditRecord) => void): BridgeResult<'app.getVersion'> {
  const version = deps.getVersion()
  audit({ command: 'app.getVersion', ok: true, phase: 'execution' })
  return { ok: true, version }
}

function statusResult(deps: BridgeDeps, audit: (record: AuditRecord) => void): BridgeResult<'core.status'> {
  const coreState = deps.coreStatus()
  audit({ command: 'core.status', ok: true, phase: 'execution' })
  return { ok: true, state: coreState }
}

function windowResult(
  command: 'window.minimize' | 'window.maximize' | 'window.close',
  deps: BridgeDeps,
  audit: (record: AuditRecord) => void,
): BridgeResult<typeof command> {
  const acted = deps.windowAction(command.slice('window.'.length))
  if (acted !== true) {
    audit({ command, ok: false, reason: 'unavailable', phase: 'execution' })
    return { ok: false, reason: 'unavailable' }
  }
  audit({ command, ok: true, phase: 'execution' })
  return { ok: true }
}

async function directoryResult(deps: BridgeDeps, audit: (record: AuditRecord) => void): Promise<BridgeResult<'dialog.pickDirectory'>> {
  const dir = await deps.pickDirectory()
  audit({ command: 'dialog.pickDirectory', ok: true, phase: 'execution' })
  return { ok: true, dir: dir || '' }
}

export async function dispatchBridge(event: BridgeEvent | null | undefined, command: unknown, payload: unknown, deps: BridgeDeps): Promise<BridgeResponse> {
  const audit = (record: AuditRecord) => appendAudit(deps.auditFile, record)
  if (!isMainFrame(event) || !isTongtouAppURL(frameURL(event))) {
    audit({ command, ok: false, reason: 'origin', phase: 'admit' })
    return { ok: false, reason: 'origin' }
  }
  if (typeof command !== 'string' || !isAllowedCommand(command) || !payloadAllowed(command, payload)) {
    audit({ command: String(command), ok: false, reason: 'command', phase: 'admit' })
    return { ok: false, reason: 'command' }
  }
  if (command === 'shell.openExternal') return openExternalResult(event, payload, deps, audit)
  audit({ command, ok: true, phase: 'admit' })
  if (command === 'update.check' || command === 'update.apply') {
    audit({ command, ok: false, reason: 'unavailable', phase: 'execution' })
    const denied: BridgeResult<typeof command> = { ok: false, reason: 'unavailable' }
    return denied
  }
  try {
    switch (command) {
      case 'app.getVersion':
        return versionResult(deps, audit)
      case 'core.status':
        return statusResult(deps, audit)
      case 'window.minimize':
      case 'window.maximize':
      case 'window.close':
        return windowResult(command, deps, audit)
      case 'dialog.pickDirectory':
        return directoryResult(deps, audit)
      default: {
        const exhaustive: never = command
        return exhaustive
      }
    }
  } catch {
    audit({ command, ok: false, reason: 'execution-failed', phase: 'execution' })
    return { ok: false, reason: 'execution-failed' }
  }
}

export { GESTURE_TTL_MS }
