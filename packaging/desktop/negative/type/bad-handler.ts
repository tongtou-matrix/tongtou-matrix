import type { BridgeHandler } from '../../src/shared/bridge.js'

export const wrong: BridgeHandler<'app.getVersion'> = () => ({ ok: true, state: 'Running' })
