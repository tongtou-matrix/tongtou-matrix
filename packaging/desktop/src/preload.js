'use strict'

const { contextBridge, ipcRenderer } = require('electron')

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
  invoke(command, payload) {
    if (!channels.includes(command)) {
      return Promise.reject(new Error('bridge denied'))
    }
    if (command === 'shell.openExternal') {
      const url = payload && typeof payload.url === 'string' ? payload.url : ''
      return ipcRenderer.invoke('tongtou:bridge', command, { url, gestureToken })
    }
    return ipcRenderer.invoke('tongtou:bridge', command, payload)
  },
})
