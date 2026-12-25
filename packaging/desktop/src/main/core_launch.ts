import * as crypto from 'crypto'
import * as http from 'http'
import * as path from 'path'
import { spawn } from 'child_process'
import { sanitizeEnv } from './env_sanitize.js'
import { latchChildExit, reclaimChild } from './lifecycle.js'
import type { CoreChild, KillDeps } from './lifecycle.js'
import {
  buildBootstrapFrame,
  bootstrapLine,
  createPinnedAgent,
  parseReadyFrame,
  verifyOfflineChain,
} from './mtls_client.js'
import type { BootstrapFrame, EphemeralKey } from './mtls_client.js'

interface LineStream {
  on(event: string, listener: (...args: unknown[]) => void): unknown
  off(event: string, listener: (...args: unknown[]) => void): unknown
}

interface LaunchOptions {
  bin?: string
  args?: string[]
  env?: Record<string, string | undefined> | null
  goos?: string
  signal?: AbortSignal
  launchEpoch?: { current: number }
  spawn?: (bin: string, args: string[], options: object) => CoreChild
  onSpawn?: (child: CoreChild) => void
  readyTimeoutMs?: number
  probeTimeoutMs?: number
  probeHealth?: (target: object) => Promise<{ statusCode?: number; status?: number } | null | undefined> | { statusCode?: number; status?: number }
  connect?: Parameters<typeof createPinnedAgent>[0]['connect']
  shutdownBudget?: () => KillDeps | null
  reclaim?: KillDeps['reclaim']
  buildBootstrapFrame?: () => { frame: BootstrapFrame; key: EphemeralKey }
}

export function readLineWithTimeout(stream: LineStream, ms: number): Promise<string> {
  return new Promise((resolve, reject) => {
    let buf = ''
    const timer = setTimeout(() => {
      cleanup()
      reject(new Error('ready frame timed out'))
    }, ms)
    const onData = (chunk: unknown) => {
      buf += String(chunk)
      if (buf.length > 1024 * 1024) {
        cleanup()
        reject(new Error('ready frame too large'))
        return
      }
      const nl = buf.indexOf('\n')
      if (nl < 0) return
      cleanup()
      resolve(buf.slice(0, nl))
    }
    const onErr = (err: unknown) => {
      cleanup()
      reject(err)
    }
    const onEnd = () => {
      cleanup()
      reject(new Error('ready frame closed'))
    }
    function cleanup() {
      clearTimeout(timer)
      stream.off('data', onData)
      stream.off('error', onErr)
      stream.off('end', onEnd)
    }
    stream.on('data', onData)
    stream.on('error', onErr)
    stream.on('end', onEnd)
  })
}

function launchReclaimDeps(options: LaunchOptions | null | undefined): KillDeps {
  const raw = options && typeof options.shutdownBudget === 'function' ? options.shutdownBudget() : null
  const deps: KillDeps = {}
  if (raw && typeof raw.timeoutMs === 'number') deps.timeoutMs = raw.timeoutMs
  if (raw && typeof raw.deadline === 'number') deps.deadline = raw.deadline
  if (options && typeof options.reclaim === 'function') deps.reclaim = options.reclaim
  return deps
}

function failLaunch(child: CoreChild | undefined, err: unknown, deps: KillDeps): Error {
  reclaimChild(child, deps)
  if (err && typeof err === 'object') {
    const target = err as Error & { child?: CoreChild | undefined }
    target.child = child
    return target
  }
  const wrapped = new Error(String(err)) as Error & { child?: CoreChild | undefined }
  wrapped.child = child
  return wrapped
}

function watchEarlyFailure(child: CoreChild) {
  let settled = false
  let rejectFn = (_err: Error) => {}
  let resolveFn = () => {}
  const promise = new Promise<void>((resolve, reject) => {
    resolveFn = resolve
    rejectFn = reject
  })
  promise.catch(() => {})
  const fail = (err: unknown) => {
    if (settled) return
    settled = true
    rejectFn(err instanceof Error ? err : new Error(String(err || 'core failed before ready')))
  }
  const onError = (err?: Error) => fail(err || new Error('core spawn error'))
  const onExit = (code?: unknown, signal?: unknown) => {
    const detail = code == null ? String(signal || 'signal') : String(code)
    fail(new Error('core exited before ready: ' + detail))
  }
  const onStdin = (err?: Error) => fail(err || new Error('stdin write failed'))
  const listen = (emitter: { on?: (event: string, fn: (...args: unknown[]) => void) => void } | null | undefined, event: string, fn: (...args: unknown[]) => void) => {
    if (emitter && typeof emitter.on === 'function') emitter.on(event, fn)
  }
  listen(child, 'error', onError as (...args: unknown[]) => void)
  listen(child, 'exit', onExit as (...args: unknown[]) => void)
  listen(child.stdin, 'error', onStdin as (...args: unknown[]) => void)
  return {
    promise,
    detach() {
      if (settled) return
      settled = true
      const unlisten = (emitter: { off?: (event: string, fn: (...args: unknown[]) => void) => void } | null | undefined, event: string, fn: (...args: unknown[]) => void) => {
        if (emitter && typeof emitter.off === 'function') emitter.off(event, fn)
      }
      unlisten(child, 'error', onError as (...args: unknown[]) => void)
      unlisten(child, 'exit', onExit as (...args: unknown[]) => void)
      unlisten(child.stdin, 'error', onStdin as (...args: unknown[]) => void)
      resolveFn()
    },
  }
}

function writeStdin(child: CoreChild, line: string): Promise<void> {
  return new Promise((resolve, reject) => {
    if (!child || !child.stdin || typeof child.stdin.write !== 'function') {
      reject(new Error('stdin write failed'))
      return
    }
    let done = false
    const finish = (err?: Error | null) => {
      if (done) return
      done = true
      if (err) reject(err)
      else resolve()
    }
    try {
      child.stdin.write(line, finish)
    } catch (err) {
      finish(err instanceof Error ? err : new Error(String(err)))
    }
  })
}

export function probeCoreHealth(
  agent: unknown,
  probeHealth?: LaunchOptions['probeHealth'],
  options: { timeoutMs?: number; signal?: AbortSignal } = {},
): Promise<void> {
  const timeoutMs = options.timeoutMs || 5000
  const signal = options.signal
  const target = {
    agent,
    protocol: 'http:',
    hostname: 'tongtou-core.internal',
    path: '/api/v1/health',
    method: 'GET',
  }
  return new Promise((resolve, reject) => {
    let settled = false
    let req: { destroy?: () => void; on?: (event: string, listener: (err: unknown) => void) => void } | null = null
    const finish = (err?: Error) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      if (signal) signal.removeEventListener('abort', onAbort)
      if (err && req && typeof req.destroy === 'function') req.destroy()
      if (err) reject(err)
      else resolve()
    }
    const timer = setTimeout(() => finish(new Error('health probe timed out')), timeoutMs)
    const onAbort = () => finish(new Error('restart cancelled'))
    if (signal) {
      if (signal.aborted) {
        finish(new Error('restart cancelled'))
        return
      }
      signal.addEventListener('abort', onAbort)
    }
    const accept = (res: { statusCode?: number | undefined; status?: number | undefined } | null | undefined) => {
      const status = res && (res.statusCode || res.status)
      if (status !== 200) finish(new Error('health probe failed: ' + status))
      else finish()
    }
    if (typeof probeHealth === 'function') {
      Promise.resolve().then(() => probeHealth(target)).then(accept, (err: unknown) => {
        finish(err instanceof Error ? err : new Error(String(err)))
      })
      return
    }
    const reqOptions: http.RequestOptions = {
      protocol: 'http:',
      hostname: 'tongtou-core.internal',
      path: '/api/v1/health',
      method: 'GET',
    }
    if (typeof agent === 'object' && agent) reqOptions.agent = agent as http.Agent
    req = http.get(reqOptions, (res) => {
      res.resume()
      accept(res)
    })
    if (req && typeof req.on === 'function') req.on('error', (err) => finish(err instanceof Error ? err : new Error(String(err))))
  })
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null
}

export function resolveTongtouBin(options: {
  packaged: boolean
  platform: string
  resourcesPath: string
  envBin: string | undefined
}): string {
  const name = options.platform === 'win32' ? 'tongtou.exe' : 'tongtou'
  const fallback = path.join(options.resourcesPath, name)
  if (options.packaged) return fallback
  const override = typeof options.envBin === 'string' ? options.envBin.trim() : ''
  return override || fallback
}

export async function startPinnedCore(options: LaunchOptions): Promise<{ child: CoreChild; agent: unknown; ready: ReturnType<typeof parseReadyFrame>; key: EphemeralKey }> {
  if (!options || !options.bin) throw new Error('TONGTOU_BIN missing')
  if (options.signal && options.signal.aborted) throw new Error('restart cancelled')
  const epochAtStart = options.launchEpoch ? options.launchEpoch.current : 0
  const childEnv = await sanitizeEnv(options.env ?? process.env, options.goos)
  if (options.signal?.aborted || (options.launchEpoch && options.launchEpoch.current !== epochAtStart)) {
    throw new Error('restart cancelled')
  }
  const built = (options.buildBootstrapFrame || buildBootstrapFrame)()
  const launch = options.spawn || ((bin: string, args: string[], spawnOptions: object) => {
    return spawn(bin, args, spawnOptions as Parameters<typeof spawn>[2]) as CoreChild
  })
  let child: CoreChild | undefined
  try {
    child = launch(options.bin, options.args || ['desktop-core'], {
      env: childEnv,
      stdio: ['pipe', 'pipe', 'pipe'],
      detached: process.platform !== 'win32',
    })
  } catch (err) {
    throw failLaunch(child, err, launchReclaimDeps(options))
  }
  latchChildExit(child)
  if (typeof options.onSpawn === 'function') options.onSpawn(child)
  const early = watchEarlyFailure(child)
  try {
    const line = bootstrapLine(built)
    const echoed: unknown = JSON.parse(line)
    if (!isRecord(echoed) || echoed['client_pubkey_pem'] !== built.key.publicKeyPem || echoed['parent_pid'] !== built.frame.parent_pid) {
      throw new Error('bootstrap key mismatch')
    }
    await Promise.race([writeStdin(child, line), early.promise])
    const readyLine = await Promise.race([
      readLineWithTimeout(child.stdout as LineStream, options.readyTimeoutMs || 5000),
      early.promise,
    ])
    const ready = parseReadyFrame(readyLine)
    const server = new crypto.X509Certificate(ready.server_cert_pem)
    const verified = verifyOfflineChain({
      rootCaPem: ready.root_ca_cert_pem,
      serverCertPem: ready.server_cert_pem,
      clientCertPem: ready.signed_client_cert_pem,
      rootCaSpkiSha256: ready.root_ca_spki_sha256,
      serverCertFingerprint: ready.server_cert_fingerprint,
      localPublicKey: built.key.publicKey,
    })
    const pinned: Parameters<typeof createPinnedAgent>[0] = {
      socketPath: ready.endpoint,
      cert: ready.signed_client_cert_pem,
      key: built.key.privateKeyPem,
      ca: ready.root_ca_cert_pem,
      expectedServerCertDer: server.raw,
      serverCertFingerprint: verified.fingerprint,
    }
    if (options.connect) pinned.connect = options.connect
    const agent = createPinnedAgent(pinned)
    const probeOptions: { timeoutMs?: number; signal?: AbortSignal } = {
      timeoutMs: options.probeTimeoutMs || 5000,
    }
    if (options.signal) probeOptions.signal = options.signal
    await Promise.race([
      probeCoreHealth(agent, options.probeHealth, probeOptions),
      early.promise,
    ])
    early.detach()
    return { child, agent, ready, key: built.key }
  } catch (err) {
    early.detach()
    throw failLaunch(child, err, launchReclaimDeps(options))
  }
}
