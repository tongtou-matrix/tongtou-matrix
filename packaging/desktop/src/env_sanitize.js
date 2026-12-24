'use strict'

const EXACT = new Set([
  'NODE_OPTIONS',
  'NODE_DEBUG',
  'NODE_EXTRA_CA_CERTS',
  'SSLKEYLOGFILE',
])

const PROXY_BYPASS = 'localhost,127.0.0.1,::1,tongtou-core.internal'

function shouldStrip(key) {
  if (EXACT.has(key)) return true
  if (key.startsWith('ELECTRON_')) return true
  if (key.startsWith('INSPECT')) return true
  if (key.startsWith('NODE_INSPECT')) return true
  if (key.startsWith('V8_')) return true
  return false
}

function sanitizeEnv(env) {
  const out = {}
  for (const [key, value] of Object.entries(env || {})) {
    if (shouldStrip(key)) continue
    out[key] = value
  }
  out.NO_PROXY = PROXY_BYPASS
  out.no_proxy = PROXY_BYPASS
  return out
}

module.exports = { PROXY_BYPASS, shouldStrip, sanitizeEnv }
