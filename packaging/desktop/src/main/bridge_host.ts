import * as crypto from 'crypto'
import * as fs from 'fs'
import * as path from 'path'
import type { BrowserWindow } from 'electron'
import { checkOpenExternal, loadAllowlist } from './allowlist.js'
import { COMMAND_SPECS, isAllowedCommand, isTongtouAppURL } from './bridge_policy.js'
import type { BridgeCommand, BridgeHandlers, BridgeResponse, BridgeResult, NoArgRequest, OpenExternalRequest } from '../shared/bridge.js'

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
    peek(token: unknown, spec: GestureSpec | null | undefined) {
      return gestureLive(current, token, spec, now)
    },
    consume(token: unknown, spec: GestureSpec | null | undefined) {
      if (!gestureLive(current, token, spec, now)) return false
      current = null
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

let auditChain: Promise<void> = Promise.resolve()
let lastAuditJob: Promise<void> = Promise.resolve()
let bridgeOpen = true
const inFlightActions = new Set<Promise<void>>()
let auditSeq = 0
let auditWatermark = 0
let activeDrains = 0
let shutdownAnchorPinned = false
let shutdownAuditAnchor = 0
let windowCloseOwner: Promise<void> | null = null
const trackedAudits: { seq: number; settled: boolean; failed: boolean }[] = []

function gestureLive(saved: SavedGesture | null, token: unknown, spec: GestureSpec | null | undefined, now: () => number): boolean {
  if (!saved || !spec) return false
  if (typeof token !== 'string' || token.length === 0 || token !== saved.token) return false
  if (saved.windowId !== spec.windowId) return false
  if (saved.action !== spec.action) return false
  if (now() >= saved.expires) return false
  return true
}

function watchAdmitted<T>(start: () => Promise<T>): Promise<T> {
  return start()
}

function consumeSettledAudits(): void {
  let advanced = auditWatermark
  for (const item of trackedAudits) {
    if (item.seq <= advanced) continue
    if (item.seq !== advanced + 1 || !item.settled) break
    if (shutdownAnchorPinned && item.failed && item.seq > shutdownAuditAnchor) break
    advanced = item.seq
  }
  auditWatermark = advanced
}

function trimConsumedAudits(): void {
  if (activeDrains !== 0) return
  let drop = 0
  for (const item of trackedAudits) {
    if (item.seq > auditWatermark) break
    if (shutdownAnchorPinned && item.seq > shutdownAuditAnchor) break
    drop += 1
  }
  if (drop > 0) trackedAudits.splice(0, drop)
}

export function pinShutdownAuditAnchor(): void {
  if (shutdownAnchorPinned) return
  shutdownAnchorPinned = true
  consumeSettledAudits()
  shutdownAuditAnchor = auditWatermark
}

export function releaseShutdownAuditAnchor(): void {
  shutdownAnchorPinned = false
  consumeSettledAudits()
  trimConsumedAudits()
}

export function appendAudit(file: string, record: AuditRecord): Promise<void> {
  const line = JSON.stringify({
    at: new Date().toISOString(),
    command: record.command || '',
    ok: !!record.ok,
    reason: record.reason || '',
    host: record.host || '',
    phase: record.phase || '',
  }) + '\n'
  const seq = ++auditSeq
  const tracked = { seq, settled: false, failed: false }
  trackedAudits.push(tracked)
  const job = auditChain.then(async () => {
    await fs.promises.mkdir(path.dirname(file), { recursive: true })
    await fs.promises.appendFile(file, line, { mode: 0o600 })
  })
  lastAuditJob = job
  auditChain = job.then(() => undefined, () => undefined)
  job.then(
    () => {
      tracked.settled = true
      consumeSettledAudits()
      trimConsumedAudits()
    },
    () => {
      tracked.settled = true
      tracked.failed = true
      consumeSettledAudits()
      trimConsumedAudits()
    },
  )
  job.catch(() => undefined)
  return job
}

export function flushAudit(): Promise<void> {
  return auditChain
}

export function closeBridgeIntake(): void {
  bridgeOpen = false
  pinShutdownAuditAnchor()
}

export async function drainAudit(timeoutMs: number, excludeEntry?: Promise<void>): Promise<void> {
  activeDrains += 1
  consumeSettledAudits()
  const windowStart = shutdownAnchorPinned ? Math.min(auditWatermark, shutdownAuditAnchor) : auditWatermark
  const pending = [...inFlightActions].filter((item) => item !== excludeEntry)
  let timer: ReturnType<typeof setTimeout> | undefined
  const timeout = new Promise<never>((_, reject) => {
    timer = setTimeout(() => reject(new Error('audit drain timed out')), Math.max(0, timeoutMs))
  })
  const work = (async () => {
    await Promise.all(pending)
    await Promise.all([flushAudit(), lastAuditJob.then(() => undefined, () => undefined)])
    if (trackedAudits.some((item) => item.seq > windowStart && item.failed)) {
      throw new Error('audit write failed')
    }
  })()
  void work.catch(() => undefined)
  try {
    await Promise.race([work, timeout])
  } finally {
    if (timer) clearTimeout(timer)
    consumeSettledAudits()
    activeDrains -= 1
    trimConsumedAudits()
  }
}

export async function closeOwnedWindow(input: {
  state?: () => string
  beginShutdown?: (reason: string) => void
  shutdownBudget?: () => { timeoutMs: number } | null
  failShutdown?: (err: unknown) => void
  excludeEntry?: Promise<void> | undefined
  closeWindow: () => void
  fallbackTimeoutMs?: number
}): Promise<boolean> {
  if (input.state && input.state() === 'Running' && input.beginShutdown) {
    input.beginShutdown('window-close')
  }
  const budget = input.shutdownBudget ? input.shutdownBudget() : null
  const timeoutMs = budget ? budget.timeoutMs : (input.fallbackTimeoutMs ?? 3000)
  try {
    await drainAudit(timeoutMs, input.excludeEntry)
  } catch (err) {
    if (input.failShutdown) input.failShutdown(err)
    return false
  }
  input.closeWindow()
  return true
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
  peekGesture?: (token: unknown, spec: GestureSpec) => boolean
  consumeGesture?: (token: unknown, spec: GestureSpec) => boolean
  openExternal: (url: string) => unknown
  getVersion: () => string
  coreStatus: () => string
  windowAction: (name: string, context?: { excludeEntry?: Promise<void> | undefined }) => boolean | Promise<boolean>
  pickDirectory: () => Promise<string>
}

function openFields(payload: unknown): { url: string; gestureToken: string } {
  if (!isPlainRecord(payload)) return { url: '', gestureToken: '' }
  return {
    url: typeof payload['url'] === 'string' ? payload['url'] : '',
    gestureToken: typeof payload['gestureToken'] === 'string' ? payload['gestureToken'] : '',
  }
}

async function openExternalResult(
  event: BridgeEvent | null | undefined,
  payload: OpenExternalRequest,
  deps: BridgeDeps,
  audit: (record: AuditRecord) => Promise<void>,
): Promise<BridgeResult<'shell.openExternal'>> {
  let loaded = false
  try {
    await loadAllowlist()
    loaded = true
  } catch {
    loaded = false
  }
  const gestureSpec = {
    windowId: event && event.sender && event.sender.id,
    action: 'shell.openExternal',
  }
  const hasPeek = typeof deps.peekGesture === 'function'
  let trusted = false
  if (loaded && hasPeek) trusted = deps.peekGesture!(payload.gestureToken, gestureSpec) === true
  else if (loaded && typeof deps.consumeGesture === 'function') trusted = deps.consumeGesture(payload.gestureToken, gestureSpec) === true
  let decision: Awaited<ReturnType<typeof checkOpenExternal>>
  if (!loaded) {
    decision = { ok: false, reason: 'allowlist-unavailable', audited: true }
  } else {
    try {
      decision = await checkOpenExternal(payload.url, { userGesture: trusted })
    } catch {
      decision = { ok: false, reason: 'allowlist-unavailable', audited: true }
    }
  }
  try {
    await audit({
      command: 'shell.openExternal',
      ok: decision.ok,
      reason: decision.reason || '',
      host: decision.host || '',
      phase: 'admit',
    })
  } catch {
    return { ok: false, reason: 'audit-failed' }
  }
  if (!decision.ok) return { ok: false, reason: decision.reason }
  if (hasPeek) {
    const frameOK = isMainFrame(event) && isTongtouAppURL(frameURL(event))
    const live = frameOK && typeof deps.consumeGesture === 'function' && deps.consumeGesture(payload.gestureToken, gestureSpec) === true
    if (!live) {
      const reason = frameOK ? 'no-gesture' : 'origin'
      try {
        await audit({ command: 'shell.openExternal', ok: false, reason, host: decision.host || '', phase: 'execution' })
      } catch {
        return { ok: false, reason: 'audit-failed' }
      }
      return { ok: false, reason }
    }
  }
  try {
    await deps.openExternal(payload.url)
  } catch {
    try {
      await audit({ command: 'shell.openExternal', ok: false, reason: 'execution-failed', host: decision.host || '', phase: 'execution' })
    } catch {
      return { ok: false, reason: 'audit-failed' }
    }
    return { ok: false, reason: 'execution-failed' }
  }
  try {
    await audit({ command: 'shell.openExternal', ok: true, host: decision.host || '', phase: 'execution' })
  } catch {
    return { ok: false, reason: 'audit-failed', executed: true }
  }
  return { ok: true, host: decision.host || '' }
}

async function versionResult(deps: BridgeDeps, audit: (record: AuditRecord) => Promise<void>): Promise<BridgeResult<'app.getVersion'>> {
  const version = deps.getVersion()
  await audit({ command: 'app.getVersion', ok: true, phase: 'execution' })
  return { ok: true, version }
}

async function statusResult(deps: BridgeDeps, audit: (record: AuditRecord) => Promise<void>): Promise<BridgeResult<'core.status'>> {
  const coreState = deps.coreStatus()
  await audit({ command: 'core.status', ok: true, phase: 'execution' })
  return { ok: true, state: coreState }
}

async function windowResult(
  command: 'window.minimize' | 'window.maximize' | 'window.close',
  deps: BridgeDeps,
  audit: (record: AuditRecord) => Promise<void>,
  entry?: Promise<void>,
): Promise<BridgeResult<typeof command>> {
  let acted = false
  try {
    acted = await deps.windowAction(command.slice('window.'.length), { excludeEntry: entry }) === true
  } catch {
    try {
      await audit({ command, ok: false, reason: 'execution-failed', phase: 'execution' })
    } catch {
      return { ok: false, reason: 'audit-failed' }
    }
    return { ok: false, reason: 'execution-failed' }
  }
  if (!acted) {
    try {
      await audit({ command, ok: false, reason: 'unavailable', phase: 'execution' })
    } catch {
      return { ok: false, reason: 'audit-failed' }
    }
    return { ok: false, reason: 'unavailable' }
  }
  try {
    await audit({ command, ok: true, phase: 'execution' })
  } catch {
    return { ok: false, reason: 'audit-failed', executed: true }
  }
  return { ok: true }
}

function noArg(payload: unknown): NoArgRequest {
  if (payload == null) return payload
  return {}
}

async function directoryResult(deps: BridgeDeps, audit: (record: AuditRecord) => Promise<void>): Promise<BridgeResult<'dialog.pickDirectory'>> {
  let dir = ''
  let failed = false
  try {
    dir = await deps.pickDirectory()
  } catch {
    failed = true
  }
  try {
    await audit({
      command: 'dialog.pickDirectory',
      ok: !failed,
      reason: failed ? 'execution-failed' : '',
      phase: 'execution',
    })
  } catch {
    return { ok: false, reason: 'audit-failed' }
  }
  if (failed) return { ok: false, reason: 'execution-failed' }
  return { ok: true, dir: dir || '' }
}

export async function dispatchBridge(event: BridgeEvent | null | undefined, command: unknown, payload: unknown, deps: BridgeDeps): Promise<BridgeResponse> {
  if (!bridgeOpen) return { ok: false, reason: 'shutting-down' }
  let releaseEntry = () => {}
  const entry = new Promise<void>((resolve) => { releaseEntry = resolve })
  const gate = { skipFlush: false }
  inFlightActions.add(entry)
  try {
    return await dispatchBridgeBody(event, command, payload, deps, entry, gate)
  } finally {
    try {
      if (!gate.skipFlush) await flushAudit()
    } finally {
      inFlightActions.delete(entry)
      if (windowCloseOwner === entry) windowCloseOwner = null
      releaseEntry()
    }
  }
}

async function dispatchBridgeBody(event: BridgeEvent | null | undefined, command: unknown, payload: unknown, deps: BridgeDeps, entry: Promise<void>, gate: { skipFlush: boolean }): Promise<BridgeResponse> {
  const audit = (record: AuditRecord): Promise<void> => appendAudit(deps.auditFile, record)
  if (!isMainFrame(event) || !isTongtouAppURL(frameURL(event))) {
    try {
      await audit({ command, ok: false, reason: 'origin', phase: 'admit' })
    } catch {
      return { ok: false, reason: 'audit-failed' }
    }
    return { ok: false, reason: 'origin' }
  }
  if (command === 'window.close') {
    if (windowCloseOwner) {
      gate.skipFlush = true
      return { ok: false, reason: 'shutting-down' }
    }
    windowCloseOwner = entry
  }
  if (typeof command !== 'string' || !isAllowedCommand(command) || !payloadAllowed(command, payload)) {
    try {
      await audit({ command: String(command), ok: false, reason: 'command', phase: 'admit' })
    } catch {
      return { ok: false, reason: 'audit-failed' }
    }
    return { ok: false, reason: 'command' }
  }
  const handlers = {
    'app.getVersion': (_request: NoArgRequest) => versionResult(deps, audit),
    'window.minimize': (_request: NoArgRequest) => windowResult('window.minimize', deps, audit, entry),
    'window.maximize': (_request: NoArgRequest) => windowResult('window.maximize', deps, audit, entry),
    'window.close': (_request: NoArgRequest) => windowResult('window.close', deps, audit, entry),
    'dialog.pickDirectory': (_request: NoArgRequest) => directoryResult(deps, audit),
    'shell.openExternal': (request: OpenExternalRequest) => openExternalResult(event, request, deps, audit),
    'update.check': async (_request: NoArgRequest) => {
      await audit({ command: 'update.check', ok: false, reason: 'unavailable', phase: 'execution' })
      const denied: BridgeResult<'update.check'> = { ok: false, reason: 'unavailable' }
      return denied
    },
    'update.apply': async (_request: NoArgRequest) => {
      await audit({ command: 'update.apply', ok: false, reason: 'unavailable', phase: 'execution' })
      const denied: BridgeResult<'update.apply'> = { ok: false, reason: 'unavailable' }
      return denied
    },
    'core.status': (_request: NoArgRequest) => statusResult(deps, audit),
  } satisfies BridgeHandlers
  if (command === 'shell.openExternal') {
    const response: BridgeResult<'shell.openExternal'> = await watchAdmitted(() => handlers['shell.openExternal'](openFields(payload)))
    return response
  }
  try {
    await audit({ command, ok: true, phase: 'admit' })
  } catch {
    return { ok: false, reason: 'audit-failed' }
  }
  try {
    return await watchAdmitted(async () => {
      switch (command) {
      case 'app.getVersion': {
        const response: BridgeResult<'app.getVersion'> = await handlers['app.getVersion'](noArg(payload))
        return response
      }
      case 'core.status': {
        const response: BridgeResult<'core.status'> = await handlers['core.status'](noArg(payload))
        return response
      }
      case 'window.minimize': {
        const response: BridgeResult<'window.minimize'> = await handlers['window.minimize'](noArg(payload))
        return response
      }
      case 'window.maximize': {
        const response: BridgeResult<'window.maximize'> = await handlers['window.maximize'](noArg(payload))
        return response
      }
      case 'window.close': {
        const response: BridgeResult<'window.close'> = await handlers['window.close'](noArg(payload))
        return response
      }
      case 'dialog.pickDirectory': {
        const response: BridgeResult<'dialog.pickDirectory'> = await handlers['dialog.pickDirectory'](noArg(payload))
        return response
      }
      case 'update.check': {
        const response: BridgeResult<'update.check'> = await handlers['update.check'](noArg(payload))
        return response
      }
      case 'update.apply': {
        const response: BridgeResult<'update.apply'> = await handlers['update.apply'](noArg(payload))
        return response
      }
      default: {
        const exhaustive: never = command
        return exhaustive
      }
    }
    })
  } catch {
    try {
      await audit({ command, ok: false, reason: 'execution-failed', phase: 'execution' })
    } catch {
      return { ok: false, reason: 'audit-failed' }
    }
    return { ok: false, reason: 'execution-failed' }
  }
}

export { GESTURE_TTL_MS }
