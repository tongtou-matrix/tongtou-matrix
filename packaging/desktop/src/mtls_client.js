'use strict'

const crypto = require('crypto')
const http = require('http')
const tls = require('tls')

const PROTO_VER = 'desktop-core.v1'
const SERVER_NAME = 'tongtou-core.internal'

function sha256Hex(buf) {
  return crypto.createHash('sha256').update(buf).digest('hex')
}

function generateEphemeralKey() {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ec', { namedCurve: 'prime256v1' })
  return {
    publicKey,
    privateKey,
    publicKeyPem: publicKey.export({ type: 'spki', format: 'pem' }),
    privateKeyPem: privateKey.export({ type: 'pkcs8', format: 'pem' }),
  }
}

function buildBootstrapFrame() {
  const key = generateEphemeralKey()
  const frame = {
    proto_ver: PROTO_VER,
    client_pubkey_pem: key.publicKeyPem,
    bootstrap_token: crypto.randomBytes(32).toString('hex'),
    parent_pid: process.pid,
  }
  return { frame, key }
}

function bootstrapLine(built) {
  const packet = built || buildBootstrapFrame()
  return JSON.stringify(packet.frame) + '\n'
}

function parseReadyFrame(line) {
  const msg = JSON.parse(String(line).trim())
  if (msg.status !== 'READY' || msg.proto_ver !== PROTO_VER) {
    throw new Error('ready frame rejected')
  }
  if (msg.transport !== 'uds' && msg.transport !== 'pipe') {
    throw new Error('tcp fallback refused')
  }
  if (msg.server_name !== SERVER_NAME || String(msg.server_name).includes('.local')) {
    throw new Error('server name rejected')
  }
  if (typeof msg.endpoint !== 'string' || msg.endpoint.trim() === '') {
    throw new Error('ready endpoint rejected')
  }
  if (/[\0\r\n]/.test(msg.endpoint)) throw new Error('ready endpoint rejected')
  if (msg.transport === 'uds') {
    if (!msg.endpoint.startsWith('/') || Buffer.byteLength(msg.endpoint) > 100) {
      throw new Error('ready endpoint rejected')
    }
  }
  if (msg.transport === 'pipe' && !msg.endpoint.startsWith('\\\\.\\pipe\\')) {
    throw new Error('ready endpoint rejected')
  }
  for (const field of ['root_ca_cert_pem', 'root_ca_spki_sha256', 'server_cert_pem', 'server_cert_fingerprint', 'signed_client_cert_pem']) {
    if (typeof msg[field] !== 'string' || msg[field] === '') {
      throw new Error('ready frame missing ' + field)
    }
  }
  return msg
}

function verifyOfflineChain(spec) {
  const root = new crypto.X509Certificate(spec.rootCaPem)
  const server = new crypto.X509Certificate(spec.serverCertPem)
  const client = new crypto.X509Certificate(spec.clientCertPem)
  if (!server.verify(root.publicKey)) throw new Error('server chain rejected')
  if (!client.verify(root.publicKey)) throw new Error('client chain rejected')
  const spki = sha256Hex(root.publicKey.export({ type: 'spki', format: 'der' }))
  if (spki !== String(spec.rootCaSpkiSha256).toLowerCase()) throw new Error('spki mismatch')
  const fingerprint = sha256Hex(server.raw)
  if (fingerprint !== String(spec.serverCertFingerprint).toLowerCase()) throw new Error('fingerprint mismatch')
  const localDer = spec.localPublicKey.export({ type: 'spki', format: 'der' })
  const certDer = client.publicKey.export({ type: 'spki', format: 'der' })
  if (!localDer.equals(certDer)) throw new Error('client key mismatch')
  return { root, server, client, spki, fingerprint }
}

function assertSecurePeer(sock, expectedDer, expectedFingerprint) {
  const destroy = (reason) => {
    if (typeof sock.destroy === 'function') sock.destroy(new Error(reason))
    return false
  }
  if (typeof sock.isSessionReused === 'function' && sock.isSessionReused()) {
    return destroy('session reused')
  }
  const peer = typeof sock.getPeerCertificate === 'function' ? sock.getPeerCertificate(true) : null
  if (!peer || !peer.raw || !Buffer.isBuffer(expectedDer) || !peer.raw.equals(expectedDer)) {
    return destroy('peer cert mismatch')
  }
  if (sha256Hex(peer.raw) !== String(expectedFingerprint).toLowerCase()) {
    return destroy('fingerprint mismatch')
  }
  return true
}

function createPinnedAgent(options) {
  const connect = options && options.connect ? options.connect : tls.connect.bind(tls)
  const agent = new http.Agent({ keepAlive: false })
  agent.createConnection = function createConnection(_requestOptions, callback) {
    if (typeof callback !== 'function') {
      throw new TypeError('createConnection callback required')
    }
    let settled = false
    const finish = (err, sock) => {
      if (settled) return
      settled = true
      if (err) callback(err)
      else callback(null, sock)
    }
    if (!options || !options.socketPath) {
      queueMicrotask(() => finish(new Error('tcp fallback refused')))
      return undefined
    }
    const sock = connect({
      path: options.socketPath,
      servername: SERVER_NAME,
      ALPNProtocols: ['http/1.1'],
      minVersion: 'TLSv1.3',
      maxVersion: 'TLSv1.3',
      cert: options.cert,
      key: options.key,
      ca: options.ca,
      rejectUnauthorized: true,
    })
    sock.once('secureConnect', () => {
      if (!assertSecurePeer(sock, options.expectedServerCertDer, options.serverCertFingerprint)) {
        finish(new Error('pin rejected'))
        return
      }
      finish(null, sock)
    })
    sock.once('error', (err) => finish(err || new Error('tls error')))
    return undefined
  }
  return agent
}

module.exports = {
  PROTO_VER,
  SERVER_NAME,
  sha256Hex,
  generateEphemeralKey,
  buildBootstrapFrame,
  bootstrapLine,
  parseReadyFrame,
  verifyOfflineChain,
  assertSecurePeer,
  createPinnedAgent,
}
