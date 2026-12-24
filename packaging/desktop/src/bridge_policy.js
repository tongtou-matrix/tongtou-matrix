'use strict'

const CSP = "default-src 'self' app:; connect-src app:; object-src 'none'; base-uri 'none'"

const COMMANDS = Object.freeze([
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

const commandSet = new Set(COMMANDS)

function isAllowedCommand(command) {
  return commandSet.has(command)
}

function classifyAppPath(pathname) {
  if (typeof pathname !== 'string' || pathname.includes('..')) {
    return { ok: false, status: 403, reason: 'path' }
  }
  if (pathname === '/' || pathname === '/index.html' || pathname.startsWith('/assets/')) {
    return { ok: true, kind: 'static' }
  }
  if (pathname.startsWith('/api/')) return { ok: true, kind: 'api' }
  if (pathname.startsWith('/events/')) return { ok: true, kind: 'events' }
  return { ok: false, status: 403, reason: 'path' }
}

function allowNavigation(url) {
  return typeof url === 'string' && url.startsWith('app://')
}

function allowWindowOpen() {
  return false
}

function allowRequest(url) {
  return typeof url === 'string' && url.startsWith('app://')
}

function cspHeader() {
  if (CSP.includes('unsafe-eval') || CSP.includes('unsafe-inline')) {
    throw new Error('csp rejected')
  }
  return CSP
}

module.exports = {
  CSP,
  COMMANDS,
  isAllowedCommand,
  classifyAppPath,
  allowNavigation,
  allowWindowOpen,
  allowRequest,
  cspHeader,
}
