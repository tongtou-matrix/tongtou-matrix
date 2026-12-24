'use strict'

const fs = require('fs')
const path = require('path')

const PROXY_BYPASS = '127.0.0.1,localhost,.internal'

const ALLOWED = {
  HOME: true,
  USER: true,
  LOGNAME: true,
  LANG: true,
  LC_ALL: true,
  LC_CTYPE: true,
  TERM: true,
  TMPDIR: true,
  TEMP: true,
  TMP: true,
  USERPROFILE: true,
  HOMEDRIVE: true,
  HOMEPATH: true,
  SYSTEMROOT: true,
  COMSPEC: true,
  APPDATA: true,
  LOCALAPPDATA: true,
  PROGRAMDATA: true,
  HTTP_PROXY: true,
  http_proxy: true,
  HTTPS_PROXY: true,
  https_proxy: true,
  ALL_PROXY: true,
  all_proxy: true,
}

const DARWIN_PATH = [
  '/opt/homebrew/bin',
  '/opt/homebrew/sbin',
  '/usr/local/bin',
  '/usr/bin',
  '/bin',
  '/usr/sbin',
  '/sbin',
]

const LINUX_PATH = ['/usr/local/bin', '/usr/bin', '/bin', '/usr/sbin', '/sbin']

function shouldStrip(key) {
  const upper = String(key).toUpperCase()
  if (upper.startsWith('ELECTRON_') || upper.startsWith('NODE_') || upper.startsWith('V8_')) return true
  if (upper.startsWith('DYLD_') || upper.startsWith('LD_')) return true
  if (upper.includes('INSPECT') || upper === 'SSLKEYLOGFILE') return true
  return false
}

function keyAllowed(key) {
  return Object.prototype.hasOwnProperty.call(ALLOWED, key) ||
    Object.prototype.hasOwnProperty.call(ALLOWED, String(key).toUpperCase())
}

function envGet(env, name) {
  if (!env) return ''
  const upper = name.toUpperCase()
  for (const [key, value] of Object.entries(env)) {
    if (String(key).toUpperCase() === upper) return String(value || '').trim()
  }
  return ''
}

function windowsPathCandidates(env, extraDirs) {
  const sysRoot = envGet(env, 'SystemRoot') || 'C:\\Windows'
  const progFiles = envGet(env, 'ProgramFiles') || 'C:\\Program Files'
  const candidates = [
    path.win32.join(sysRoot, 'System32'),
    sysRoot,
    path.win32.join(progFiles, 'Git', 'cmd'),
    path.win32.join(progFiles, 'Git', 'usr', 'bin'),
  ]
  for (const dir of extraDirs || []) {
    const trimmed = String(dir || '').trim()
    if (trimmed) candidates.push(trimmed)
  }
  return candidates
}

function safePathEntry(dir, platform) {
  const pathApi = platform === 'windows' ? path.win32 : path
  if (!pathApi.isAbsolute(dir)) return ''
  let resolved
  try {
    resolved = fs.realpathSync(dir)
  } catch {
    return ''
  }
  let st
  try {
    st = fs.statSync(resolved)
  } catch {
    return ''
  }
  if (!st.isDirectory()) return ''
  if (platform !== 'windows' && (st.mode & 0o002) !== 0) return ''
  return pathApi.resolve(resolved)
}

function buildSafePath(goos, env, extraDirs) {
  const platform = goos === 'win32' || goos === 'windows' ? 'windows' : goos
  let candidates = []
  if (platform === 'darwin') candidates = DARWIN_PATH.slice()
  else if (platform === 'windows') candidates = windowsPathCandidates(env, extraDirs)
  else candidates = LINUX_PATH.slice()
  if (platform !== 'windows') {
    for (const dir of extraDirs || []) {
      const trimmed = String(dir || '').trim()
      if (trimmed) candidates.push(trimmed)
    }
  }
  const seen = new Set()
  const out = []
  const delimiter = platform === 'windows' ? path.win32.delimiter : path.delimiter
  for (const dir of candidates) {
    const clean = safePathEntry(dir, platform)
    if (!clean || seen.has(clean)) continue
    seen.add(clean)
    out.push(clean)
  }
  return out.join(delimiter)
}

function sanitizeEnv(env, goos = process.platform, extraDirs = []) {
  const out = {}
  const seen = new Set()
  for (const [key, value] of Object.entries(env || {})) {
    if (!key || shouldStrip(key)) continue
    const upper = key.toUpperCase()
    if (upper === 'PATH' || upper === 'NO_PROXY') continue
    if (!keyAllowed(key) || seen.has(key)) continue
    seen.add(key)
    out[key] = String(value)
  }
  const safe = buildSafePath(goos, env, extraDirs)
  if (safe) out.PATH = safe
  out.NO_PROXY = PROXY_BYPASS
  out.no_proxy = PROXY_BYPASS
  return out
}

module.exports = {
  PROXY_BYPASS,
  ALLOWED,
  shouldStrip,
  sanitizeEnv,
  buildSafePath,
  windowsPathCandidates,
}
