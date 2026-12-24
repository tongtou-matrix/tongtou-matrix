'use strict'

const crypto = require('crypto')
const { spawn } = require('child_process')
const { sanitizeEnv } = require('./env_sanitize')
const { reclaimChild } = require('./lifecycle')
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

function failLaunch(child, err) {
  reclaimChild(child)
  if (err && typeof err === 'object') err.child = child
  else {
    const wrapped = new Error(String(err))
    wrapped.child = child
    return wrapped
  }
  return err
}

async function startPinnedCore(options) {
  if (!options || !options.bin) {
    throw new Error('TONGTOU_BIN missing')
  }
  const built = (options.buildBootstrapFrame || buildBootstrapFrame)()
  const launch = options.spawn || spawn
  const child = launch(options.bin, options.args || ['desktop-core'], {
    env: sanitizeEnv(options.env || process.env, options.goos),
    stdio: ['pipe', 'pipe', 'pipe'],
    detached: process.platform !== 'win32',
  })
  try {
    const line = bootstrapLine(built)
    const echoed = JSON.parse(line)
    if (echoed.client_pubkey_pem !== built.key.publicKeyPem || echoed.parent_pid !== built.frame.parent_pid) {
      throw new Error('bootstrap key mismatch')
    }
    child.stdin.write(line)
    const readyLine = await readLineWithTimeout(child.stdout, options.readyTimeoutMs || 5000)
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
    return { child, agent, ready, key: built.key }
  } catch (err) {
    throw failLaunch(child, err)
  }
}

module.exports = { readLineWithTimeout, startPinnedCore }
