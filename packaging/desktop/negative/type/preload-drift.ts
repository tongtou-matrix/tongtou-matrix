import type { IpcRenderer } from 'electron'

type DriftedInvoke = (channel: string, command: string, payload: unknown) => number
type AssertExtends<Actual extends Expected, Expected> = Actual
export type Drift = AssertExtends<IpcRenderer['invoke'], DriftedInvoke>
