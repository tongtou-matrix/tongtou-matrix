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

contextBridge.exposeInMainWorld('tongtou', {
  invoke(command, payload) {
    if (!channels.includes(command)) {
      return Promise.reject(new Error('bridge denied'))
    }
    return ipcRenderer.invoke('tongtou:bridge', command, payload)
  },
})
