'use strict'

const crypto = require('crypto')
const http = require('http')
const { spawn } = require('child_process')
const { sanitizeEnv } = require('./env_sanitize')
const { reclaimChild, latchChildExit } = require('./lifecycle')
const {
  buildBootstrapFrame,
  bootstrapLine,
  parseReadyFrame,
  verifyOfflineChain,
  createPinnedAgent,
} = require('./mtls_client')

function readLineWithTimeout(stream, ms) {
  return new Promise((resolve, reject) => {
    let buf = ''
    const timer = setTimeout(() => {
      cleanup()
      reject(new Error('ready frame timed out'))
    }, ms)
    const onData = (chunk) => {
      buf += chunk.toString('utf8')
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
    const onErr = (err) => {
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

function launchReclaimDeps(options) {
  const raw = options && typeof options.shutdownBudget === 'function' ? options.shutdownBudget() : null
  const deps = raw && typeof raw === 'object' ? Object.assign({}, raw) : {}
  if (options && typeof options.reclaim === 'function') deps.reclaim = options.reclaim
  return deps
}

function failLaunch(child, err, deps) {
  reclaimChild(child, deps)
  if (err && typeof err === 'object') err.child = child
  else {
    const wrapped = new Error(String(err))
    wrapped.child = child
    return wrapped
  }
  return err
}

function watchEarlyFailure(child) {
  let settled = false
  let rejectFn = () => {}
  let resolveFn = () => {}
  const promise = new Promise((resolve, reject) => {
    resolveFn = resolve
    rejectFn = reject
  })
  promise.catch(() => {})
  const fail = (err) => {
    if (settled) return
    settled = true
    rejectFn(err instanceof Error ? err : new Error(String(err || 'core failed before ready')))
  }
  const onError = (err) => fail(err || new Error('core spawn error'))
  const onExit = (code, signal) => {
    const detail = code == null ? String(signal || 'signal') : String(code)
    fail(new Error('core exited before ready: ' + detail))
  }
  const onStdin = (err) => fail(err || new Error('stdin write failed'))
  const listen = (emitter, event, fn) => {
    if (emitter && typeof emitter.on === 'function') emitter.on(event, fn)
  }
  listen(child, 'error', onError)
  listen(child, 'exit', onExit)
  listen(child && child.stdin, 'error', onStdin)
  return {
    promise,
    detach() {
      if (settled) return
      settled = true
      const unlisten = (emitter, event, fn) => {
        if (emitter && typeof emitter.off === 'function') emitter.off(event, fn)
      }
      unlisten(child, 'error', onError)
      unlisten(child, 'exit', onExit)
      unlisten(child && child.stdin, 'error', onStdin)
      resolveFn()
    },
  }
}

function writeStdin(child, line) {
  return new Promise((resolve, reject) => {
    if (!child || !child.stdin || typeof child.stdin.write !== 'function') {
      reject(new Error('stdin write failed'))
      return
    }
    let done = false
    const finish = (err) => {
      if (done) return
      done = true
      if (err) reject(err)
      else resolve()
    }
    try {
      child.stdin.write(line, finish)
    } catch (err) {
      finish(err)
    }
  })
}

function probeCoreHealth(agent, probeHealth, options = {}) {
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
    let req = null
    const finish = (err) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      if (signal && onAbort) signal.removeEventListener('abort', onAbort)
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
    const accept = (res) => {
      const status = res && (res.statusCode || res.status)
      if (status !== 200) finish(new Error('health probe failed: ' + status))
      else finish()
    }
    if (typeof probeHealth === 'function') {
      Promise.resolve().then(() => probeHealth(target)).then(accept, (err) => {
        finish(err instanceof Error ? err : new Error(String(err)))
      })
      return
    }
    req = http.get(target, (res) => {
      res.resume()
      accept(res)
    })
    req.on('error', (err) => finish(err))
  })
}

async function startPinnedCore(options) {
  if (!options || !options.bin) throw new Error('TONGTOU_BIN missing')
  if (options.signal && options.signal.aborted) throw new Error('restart cancelled')
  const built = (options.buildBootstrapFrame || buildBootstrapFrame)()
  const launch = options.spawn || spawn
  let child
  try {
    child = launch(options.bin, options.args || ['desktop-core'], {
      env: sanitizeEnv(options.env || process.env, options.goos),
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
    const echoed = JSON.parse(line)
    if (echoed.client_pubkey_pem !== built.key.publicKeyPem || echoed.parent_pid !== built.frame.parent_pid) {
      throw new Error('bootstrap key mismatch')
    }
    await Promise.race([writeStdin(child, line), early.promise])
    const readyLine = await Promise.race([
      readLineWithTimeout(child.stdout, options.readyTimeoutMs || 5000),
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
    const agent = createPinnedAgent({
      socketPath: ready.endpoint,
      cert: ready.signed_client_cert_pem,
      key: built.key.privateKeyPem,
      ca: ready.root_ca_cert_pem,
      expectedServerCertDer: server.raw,
      serverCertFingerprint: verified.fingerprint,
      connect: options.connect,
    })
    await Promise.race([
      probeCoreHealth(agent, options.probeHealth, {
        timeoutMs: options.probeTimeoutMs || 5000,
        signal: options.signal,
      }),
      early.promise,
    ])
    early.detach()
    return { child, agent, ready, key: built.key }
  } catch (err) {
    early.detach()
    throw failLaunch(child, err, launchReclaimDeps(options))
  }
}

module.exports = { readLineWithTimeout, startPinnedCore, probeCoreHealth }
