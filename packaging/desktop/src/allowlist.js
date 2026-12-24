'use strict'

const fs = require('fs')
const path = require('path')
const net = require('net')

const file = path.join(__dirname, '..', 'allowlist.json')
const raw = JSON.parse(fs.readFileSync(file, 'utf8'))
if (raw.scheme !== 'https' || !Array.isArray(raw.hosts) || raw.hosts.length === 0) {
  throw new Error('allowlist.json must be https hosts only')
}
const hosts = Object.freeze(raw.hosts.slice())

function checkOpenExternal(input, options) {
  const gesture = !!(options && options.userGesture)
  if (!gesture) return deny('no-gesture')
  let url
  try {
    url = new URL(input)
  } catch {
    return deny('bad-url')
  }
  if (url.protocol !== 'https:') return deny('scheme')
  if (url.username || url.password) return deny('userinfo')
  if (url.port && url.port !== '443') return deny('port')
  let host = url.hostname
  if (host.startsWith('[') && host.endsWith(']')) host = host.slice(1, -1)
  if (!host || host.includes('*') || net.isIP(host)) return deny('ip')
  if (!hosts.includes(host)) return deny('host')
  return { ok: true, host }
}

function deny(reason) {
  return { ok: false, reason, audited: true }
}

module.exports = { hosts, checkOpenExternal }
