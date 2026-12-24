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

function isTongtouAppURL(url) {
  if (typeof url !== 'string') return false
  let parsed
  try {
    parsed = new URL(url)
  } catch {
    return false
  }
  return parsed.protocol === 'app:' && parsed.hostname === 'tongtou' && parsed.port === ''
}

function classifyAppPath(pathname) {
  if (typeof pathname !== 'string' || pathname.includes('..') || pathname.includes('\\')) {
    return { ok: false, status: 403, reason: 'path' }
  }
  if (pathname === '/' || pathname === '/index.html' || pathname === '/favicon.ico') {
    return { ok: true, kind: 'static' }
  }
  if (pathname.startsWith('/assets/') || pathname.startsWith('/css/') || pathname.startsWith('/js/')) {
    return { ok: true, kind: 'static' }
  }
  if (pathname.startsWith('/api/')) return { ok: true, kind: 'api' }
  if (pathname.startsWith('/events/')) return { ok: true, kind: 'events' }
  return { ok: false, status: 403, reason: 'path' }
}

function allowNavigation(url) {
  return isTongtouAppURL(url)
}

function allowWindowOpen() {
  return false
}

function allowRequest(url) {
  return isTongtouAppURL(url)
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
  isTongtouAppURL,
  classifyAppPath,
  allowNavigation,
  allowWindowOpen,
  allowRequest,
  cspHeader,
}
