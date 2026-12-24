import type { BridgeCommandMap } from '../../src/shared/bridge.js'

type VersionSuccess = BridgeCommandMap['app.getVersion']['success']
export const mismatch: VersionSuccess = { ok: true, version: 1 }
