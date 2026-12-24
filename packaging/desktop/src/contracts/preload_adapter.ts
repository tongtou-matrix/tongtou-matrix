import type { ContextBridge, IpcRenderer } from 'electron'

export type PreloadElectron = {
  contextBridge: {
    exposeInMainWorld(key: string, api: {
      invoke(command: string, payload: unknown): Promise<unknown>
    }): void
  }
  ipcRenderer: {
    on(channel: string, listener: (event: unknown, token: unknown) => void): void
    invoke(channel: string, command: string, payload: unknown): Promise<unknown>
  }
}

type AssertExtends<Actual extends Expected, Expected> = true

type BridgeCheck = AssertExtends<ContextBridge, PreloadElectron['contextBridge']>
type IpcCheck = AssertExtends<IpcRenderer, PreloadElectron['ipcRenderer']>

export type PreloadAdapterChecks = [BridgeCheck, IpcCheck]
