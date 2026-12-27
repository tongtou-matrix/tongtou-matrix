declare function require(id: 'electron'): {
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

const { contextBridge, ipcRenderer } = require('electron')

;(() => {
  const channels = Object.freeze([
    'app.getVersion',
    'window.minimize',
    'window.maximize',
    'window.close',
    'dialog.pickDirectory',
    'shell.openExternal',
    'update.check',
    'update.apply',
    'core.status',
  ])

  let gestureToken = ''
  ipcRenderer.on('tongtou:gesture-token', (_event, token) => {
    gestureToken = typeof token === 'string' ? token : ''
  })

  contextBridge.exposeInMainWorld('tongtou', {
    invoke(command: string, payload: unknown): Promise<unknown> {
      if (!channels.includes(command)) {
        return Promise.reject(new Error('bridge denied'))
      }
      let body: unknown = payload
      if (command === 'shell.openExternal') {
        let url = ''
        if (payload && typeof payload === 'object' && 'url' in payload && typeof payload.url === 'string') {
          url = payload.url
        }
        body = { url, gestureToken }
      }
      const pending: Promise<unknown> = ipcRenderer.invoke('tongtou:bridge', command, body)
      return pending.then((value: unknown) => {
        if (typeof value !== 'object' || value === null) {
          throw new Error('bridge denied')
        }
        return value
      })
    },
  })
})()
