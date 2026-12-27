export type NoArgRequest = null | undefined | Record<string, never>

export interface OpenExternalRequest {
  url: string
  gestureToken: string
}

export interface VersionResponse {
  ok: true
  version: string
}

export interface StatusResponse {
  ok: true
  state: string
}

export interface DirectoryResponse {
  ok: true
  dir: string
}

export interface HostResponse {
  ok: true
  host: string
}

export interface WindowResponse {
  ok: true
}

export type AdmitReason = 'origin' | 'command' | 'no-gesture' | 'bad-url' | 'scheme' | 'userinfo' | 'port' | 'ip' | 'host' | 'audit-failed' | 'allowlist-unavailable' | 'shutting-down'

export type ExecutionReason = 'execution-failed' | 'unavailable'

export type RejectReason = AdmitReason | ExecutionReason

export interface RejectedResponse {
  ok: false
  reason: RejectReason
}

export interface BridgeCommandMap {
  'app.getVersion': { request: NoArgRequest; success: VersionResponse; reject: RejectReason }
  'window.minimize': { request: NoArgRequest; success: WindowResponse; reject: RejectReason }
  'window.maximize': { request: NoArgRequest; success: WindowResponse; reject: RejectReason }
  'window.close': { request: NoArgRequest; success: WindowResponse; reject: RejectReason }
  'dialog.pickDirectory': { request: NoArgRequest; success: DirectoryResponse; reject: RejectReason }
  'shell.openExternal': { request: OpenExternalRequest; success: HostResponse; reject: RejectReason }
  'update.check': { request: NoArgRequest; success: never; reject: RejectReason }
  'update.apply': { request: NoArgRequest; success: never; reject: RejectReason }
  'core.status': { request: NoArgRequest; success: StatusResponse; reject: RejectReason }
}

export type BridgeCommand = keyof BridgeCommandMap

export type BridgeResult<C extends BridgeCommand> = C extends unknown
  ? BridgeCommandMap[C]['success'] | { ok: false; reason: BridgeCommandMap[C]['reject']; executed?: boolean }
  : never

export type BridgeResponse = { [C in BridgeCommand]: BridgeResult<C> }[BridgeCommand]

export type BridgeHandler<C extends BridgeCommand> = (
  payload: BridgeCommandMap[C]['request'],
) => BridgeResult<C> | Promise<BridgeResult<C>>

export type BridgeHandlers = { [C in BridgeCommand]: BridgeHandler<C> }

export interface GestureSpec {
  windowId: number
  action: string
}
