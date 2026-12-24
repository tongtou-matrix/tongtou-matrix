export type BridgeCommand =
  | 'app.getVersion'
  | 'window.minimize'
  | 'window.maximize'
  | 'window.close'
  | 'dialog.pickDirectory'
  | 'shell.openExternal'
  | 'update.check'
  | 'update.apply'
  | 'core.status'

export type AdmitReason = 'origin' | 'command' | 'no-gesture' | 'bad-url' | 'scheme' | 'userinfo' | 'port' | 'ip' | 'host'

export type ExecutionReason = 'execution-failed' | 'unavailable'

export type RejectReason = AdmitReason | ExecutionReason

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

export interface AckResponse {
  ok: true
}

export interface RejectedResponse {
  ok: false
  reason: string
}

export type BridgeResponse =
  | VersionResponse
  | StatusResponse
  | DirectoryResponse
  | HostResponse
  | AckResponse
  | RejectedResponse

export interface GestureSpec {
  windowId: number
  action: string
}
