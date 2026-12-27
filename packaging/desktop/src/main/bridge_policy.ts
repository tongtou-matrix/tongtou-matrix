import type { BridgeCommand } from '../shared/bridge.js'

const CSP = "default-src 'self' app:; connect-src app:; object-src 'none'; base-uri 'none'"

const COMMAND_SPECS = {
  'app.getVersion': { arg: 'none' },
  'window.minimize': { arg: 'none' },
  'window.maximize': { arg: 'none' },
  'window.close': { arg: 'none' },
  'dialog.pickDirectory': { arg: 'none' },
  'shell.openExternal': { arg: 'url' },
  'update.check': { arg: 'none' },
  'update.apply': { arg: 'none' },
  'core.status': { arg: 'none' },
} as const satisfies Record<BridgeCommand, { arg: 'none' | 'url' }>

type SpecKey = keyof typeof COMMAND_SPECS
type MissingCommand = Exclude<BridgeCommand, SpecKey>
type ExtraCommand = Exclude<SpecKey, BridgeCommand>
type ExhaustiveCommands = MissingCommand extends never ? (ExtraCommand extends never ? true : never) : never
const exhaustiveCommands: ExhaustiveCommands = true
void exhaustiveCommands

const COMMANDS = Object.freeze(Object.keys(COMMAND_SPECS).slice()) as readonly BridgeCommand[]
const commandSet = new Set<string>(COMMANDS)

export function isAllowedCommand(command: string): command is BridgeCommand {
  return commandSet.has(command)
}

export function isTongtouAppURL(url: string): boolean {
  if (typeof url !== 'string') return false
  let parsed: URL
  try {
    parsed = new URL(url)
  } catch {
    return false
  }
  return parsed.protocol === 'app:' && parsed.hostname === 'tongtou' && parsed.port === ''
}

export type PathDecision =
  | { ok: true; kind: 'static' | 'api' | 'events' }
  | { ok: false; status: 403; reason: 'path' }

export function classifyAppPath(pathname: string): PathDecision {
  if (typeof pathname !== 'string' || pathname.includes('..') || pathname.includes('\\')) {
    return { ok: false, status: 403, reason: 'path' }
  }
  if (pathname === '/' || pathname === '/index.html' || pathname === '/favicon.ico') {
    return { ok: true, kind: 'static' }
  }
  if (pathname.startsWith('/assets/') || pathname.startsWith('/css/') || pathname.startsWith('/js/')) {
    return { ok: true, kind: 'static' }
  }
  if (pathname.startsWith('/api/')) return { ok: true, kind: 'api' }
  if (pathname.startsWith('/events/')) return { ok: true, kind: 'events' }
  return { ok: false, status: 403, reason: 'path' }
}

export function allowNavigation(url: string): boolean {
  return isTongtouAppURL(url)
}

export function allowWindowOpen(): boolean {
  return false
}

export function allowRequest(url: string): boolean {
  return isTongtouAppURL(url)
}

export function cspHeader(): string {
  if (CSP.includes('unsafe-eval') || CSP.includes('unsafe-inline')) {
    throw new Error('csp rejected')
  }
  return CSP
}

export { CSP, COMMANDS, COMMAND_SPECS }
