import * as fs from 'fs'
import * as path from 'path'

const PROXY_BYPASS = '127.0.0.1,localhost,.internal'
const MANAGED_LOOPBACK = 'TONGTOU_DESKTOP_MANAGED_LOOPBACK'

const ALLOWED: Record<string, true> = {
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

type EnvMap = Record<string, string | undefined>

// Opt in only after checking the local compositor, input method and pinned runtime together.
export function configureWaylandIME(
  platform: string, env: EnvMap, electron: string | undefined,
  switches: Pick<Electron.CommandLine, 'appendSwitch' | 'hasSwitch' | 'getSwitchValue'>,
): void {
  if (platform !== 'linux' || env.XDG_SESSION_TYPE !== 'wayland' || !env.WAYLAND_DISPLAY?.trim()) return
  if (electron !== '45.8.2' || env.TONGTOU_WAYLAND_IME !== 'verified-45.8.2-v3') return
  if (!/^(zh|ja|ko)(?:[_.@-]|$)/i.test(env.LC_ALL || env.LC_CTYPE || env.LANG || '')) return
  if (switches.hasSwitch('ozone-platform') && switches.getSwitchValue('ozone-platform') !== 'wayland') return
  if (['disable-wayland-ime', 'enable-wayland-ime', 'wayland-text-input-version'].some(
    (name) => switches.hasSwitch(name),
  )) return
  switches.appendSwitch('enable-wayland-ime')
  switches.appendSwitch('wayland-text-input-version', '3')
}

export function shouldStrip(key: string): boolean {
  const upper = String(key).toUpperCase()
  if (upper.startsWith('ELECTRON_') || upper.startsWith('NODE_') || upper.startsWith('V8_')) return true
  if (upper.startsWith('DYLD_') || upper.startsWith('LD_')) return true
  if (upper.includes('INSPECT') || upper === 'SSLKEYLOGFILE') return true
  return false
}

export function keyAllowed(key: string): boolean {
  return Object.prototype.hasOwnProperty.call(ALLOWED, key) ||
    Object.prototype.hasOwnProperty.call(ALLOWED, String(key).toUpperCase())
}

function envGet(env: EnvMap | null | undefined, name: string): string {
  if (!env) return ''
  const upper = name.toUpperCase()
  for (const [key, value] of Object.entries(env)) {
    if (String(key).toUpperCase() === upper) return String(value || '').trim()
  }
  return ''
}

export function windowsPathCandidates(env: EnvMap | null | undefined, extraDirs?: readonly string[]): string[] {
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

async function safePathEntry(dir: string, platform: string): Promise<string> {
  const pathApi = platform === 'windows' ? path.win32 : path
  if (!pathApi.isAbsolute(dir)) return ''
  let resolved: string
  try {
    resolved = await fs.promises.realpath(dir)
  } catch {
    return ''
  }
  let st: fs.Stats
  try {
    st = await fs.promises.stat(resolved)
  } catch {
    return ''
  }
  if (!st.isDirectory()) return ''
  if (platform !== 'windows' && (st.mode & 0o002) !== 0) return ''
  return pathApi.resolve(resolved)
}

export async function buildSafePath(goos: string, env: EnvMap | null | undefined, extraDirs?: readonly string[]): Promise<string> {
  const platform = goos === 'win32' || goos === 'windows' ? 'windows' : goos
  let candidates: string[] = []
  if (platform === 'darwin') candidates = DARWIN_PATH.slice()
  else if (platform === 'windows') candidates = windowsPathCandidates(env, extraDirs)
  else candidates = LINUX_PATH.slice()
  if (platform !== 'windows') {
    for (const dir of extraDirs || []) {
      const trimmed = String(dir || '').trim()
      if (trimmed) candidates.push(trimmed)
    }
  }
  const seen = new Set<string>()
  const out: string[] = []
  const delimiter = platform === 'windows' ? path.win32.delimiter : path.delimiter
  for (const dir of candidates) {
    const clean = await safePathEntry(dir, platform)
    if (!clean || seen.has(clean)) continue
    seen.add(clean)
    out.push(clean)
  }
  return out.join(delimiter)
}

export async function sanitizeEnv(env?: EnvMap | null, goos: string | undefined = process.platform, extraDirs: readonly string[] = []): Promise<Record<string, string>> {
  const out: Record<string, string> = {}
  const seen = new Set<string>()
  for (const [key, value] of Object.entries(env || {})) {
    if (!key || shouldStrip(key)) continue
    const upper = key.toUpperCase()
    if (upper === 'PATH' || upper === 'NO_PROXY' || key === MANAGED_LOOPBACK) continue
    if (!keyAllowed(key) || seen.has(key)) continue
    seen.add(key)
    out[key] = String(value)
  }
  const safe = await buildSafePath(goos ?? process.platform, env, extraDirs)
  if (safe) out.PATH = safe
  out.NO_PROXY = PROXY_BYPASS
  out.no_proxy = PROXY_BYPASS
  out[MANAGED_LOOPBACK] = '1'
  return out
}

export { PROXY_BYPASS, MANAGED_LOOPBACK, ALLOWED }
