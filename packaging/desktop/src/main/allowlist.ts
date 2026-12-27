import * as fs from 'fs'
import * as path from 'path'
import * as net from 'net'
import type { RejectReason } from '../shared/bridge.js'

const file = path.join(__dirname, '..', 'allowlist.json')
let hostsPromise: Promise<readonly string[]> | null = null

export function loadAllowlist(): Promise<readonly string[]> {
  if (!hostsPromise) {
    const pending = fs.promises.readFile(file, 'utf8').then((text) => {
      const parsed: unknown = JSON.parse(text)
      if (!isAllowlist(parsed)) throw new Error('allowlist.json must be https hosts only')
      return Object.freeze(parsed.hosts.slice())
    })
    hostsPromise = pending
    pending.catch(() => {
      if (hostsPromise === pending) hostsPromise = null
    })
  }
  return hostsPromise
}

export function resetAllowlistCache(): void {
  hostsPromise = null
}

function isAllowlist(value: unknown): value is { scheme: string; hosts: string[] } {
  if (typeof value !== 'object' || value === null) return false
  if (!('scheme' in value) || !('hosts' in value)) return false
  const scheme = value.scheme
  const hosts = value.hosts
  return scheme === 'https' && Array.isArray(hosts) && hosts.length > 0 && hosts.every((host) => typeof host === 'string')
}

export type OpenDecision =
  | { ok: true; host: string; reason?: string }
  | { ok: false; reason: RejectReason; host?: string; audited: true }

export async function checkOpenExternal(input: string, options?: { userGesture?: boolean }): Promise<OpenDecision> {
  const hosts = await loadAllowlist()
  const gesture = !!(options && options.userGesture)
  if (!gesture) return deny('no-gesture')
  let url: URL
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

function deny(reason: RejectReason): OpenDecision {
  return { ok: false, reason, audited: true }
}


