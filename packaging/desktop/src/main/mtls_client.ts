import * as crypto from 'crypto'
import * as http from 'http'
import * as tls from 'tls'

const PROTO_VER = 'desktop-core.v1'
const SERVER_NAME = 'tongtou-core.internal'

export interface EphemeralKey {
  publicKey: crypto.KeyObject
  privateKey: crypto.KeyObject
  publicKeyPem: string
  privateKeyPem: string
}

export interface BootstrapFrame {
  proto_ver: string
  client_pubkey_pem: string
  bootstrap_token: string
  parent_pid: number
}

export interface ReadyFrame {
  status: string
  proto_ver: string
  transport: string
  endpoint: string
  server_name: string
  root_ca_cert_pem: string
  root_ca_spki_sha256: string
  server_cert_pem: string
  server_cert_fingerprint: string
  signed_client_cert_pem: string
}

interface ChainSpec {
  rootCaPem: string
  serverCertPem: string
  clientCertPem: string
  rootCaSpkiSha256: string
  serverCertFingerprint: string
  localPublicKey: crypto.KeyObject
}

interface PeerSocket {
  destroy?: (err?: Error) => void
  isSessionReused?: () => boolean
  getPeerCertificate?: (detailed?: boolean) => { raw?: Buffer } | null
  once(event: string, listener: (err?: Error) => void): void
}

function pemText(value: string | Buffer): string {
  if (typeof value !== 'string') throw new Error('pem export failed')
  return value
}

function derBuffer(value: string | Buffer): Buffer {
  if (!Buffer.isBuffer(value)) throw new Error('der export failed')
  return value
}

export function sha256Hex(buf: crypto.BinaryLike): string {
  return crypto.createHash('sha256').update(buf).digest('hex')
}

export function generateEphemeralKey(): EphemeralKey {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ec', { namedCurve: 'prime256v1' })
  return {
    publicKey,
    privateKey,
    publicKeyPem: pemText(publicKey.export({ type: 'spki', format: 'pem' })),
    privateKeyPem: pemText(privateKey.export({ type: 'pkcs8', format: 'pem' })),
  }
}

export function buildBootstrapFrame(): { frame: BootstrapFrame; key: EphemeralKey } {
  const key = generateEphemeralKey()
  const frame = {
    proto_ver: PROTO_VER,
    client_pubkey_pem: key.publicKeyPem,
    bootstrap_token: crypto.randomBytes(32).toString('hex'),
    parent_pid: process.pid,
  }
  return { frame, key }
}

export function bootstrapLine(built?: { frame: BootstrapFrame; key: EphemeralKey }): string {
  const packet = built || buildBootstrapFrame()
  return JSON.stringify(packet.frame) + '\n'
}

const INIT_FIELDS = ['proto_ver', 'client_pubkey_pem', 'bootstrap_token', 'parent_pid']

function publicKeyAllowed(pem: string): boolean {
  try {
    const key = crypto.createPublicKey(pem)
    if (key.asymmetricKeyType === 'ed25519') return true
    if (key.asymmetricKeyType !== 'ec') return false
    return key.asymmetricKeyDetails?.namedCurve === 'prime256v1'
  } catch {
    return false
  }
}

function jsonValueEnd(src: string): number {
  let depth = 0
  let inStr = false
  let esc = false
  let started = false
  for (let i = 0; i < src.length; i += 1) {
    const ch = src.charAt(i)
    if (inStr) {
      if (esc) {
        esc = false
        continue
      }
      if (ch === '\\') {
        esc = true
        continue
      }
      if (ch === '"') inStr = false
      continue
    }
    if (ch === '"') {
      inStr = true
      started = true
      continue
    }
    if (ch === '{' || ch === '[') {
      depth += 1
      started = true
      continue
    }
    if (ch === '}' || ch === ']') {
      depth -= 1
      if (started && depth === 0) return i + 1
    }
  }
  return started ? src.length : -1
}

function readJSONValue(text: string): { value: unknown; rest: string } {
  const src = String(text).trim()
  const end = jsonValueEnd(src)
  if (end < 0) {
    const raw: unknown = JSON.parse(src)
    return { value: raw, rest: '' }
  }
  const raw: unknown = JSON.parse(src.slice(0, end))
  return { value: raw, rest: src.slice(end).trim() }
}

function rejectInit(category: string): never {
  throw new Error('init frame rejected: ' + category)
}

export function parseBootstrapFrame(line: unknown): BootstrapFrame {
  let parsed: unknown
  let rest = ''
  try {
    const decoded = readJSONValue(String(line))
    parsed = decoded.value
    rest = decoded.rest
  } catch {
    rejectInit('invalid')
  }
  if (rest !== '') rejectInit('trailing')
  if (!isRecord(parsed)) rejectInit('invalid')
  const keys = Object.keys(parsed)
  if (keys.some((key) => !INIT_FIELDS.includes(key))) rejectInit('unknown-field')
  if (parsed['proto_ver'] !== PROTO_VER) rejectInit('version')
  const token = parsed['bootstrap_token']
  const tokenText = typeof token === 'string' ? token.trim() : ''
  if (!/^[0-9a-fA-F]+$/.test(tokenText) || tokenText.length < 64 || tokenText.length % 2 !== 0) rejectInit('token')
  const pem = parsed['client_pubkey_pem']
  if (typeof pem !== 'string' || !publicKeyAllowed(pem)) rejectInit('pubkey')
  const parent = parsed['parent_pid']
  if (typeof parent !== 'number' || !Number.isInteger(parent) || parent <= 0) rejectInit('parent-pid')
  return {
    proto_ver: PROTO_VER,
    client_pubkey_pem: pem,
    bootstrap_token: tokenText,
    parent_pid: parent,
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null
}

function isReadyFrame(value: unknown): value is ReadyFrame {
  if (!isRecord(value)) return false
  const msg = value
  return typeof msg['status'] === 'string'
    && typeof msg['proto_ver'] === 'string'
    && typeof msg['transport'] === 'string'
    && typeof msg['endpoint'] === 'string'
    && typeof msg['server_name'] === 'string'
    && typeof msg['root_ca_cert_pem'] === 'string'
    && typeof msg['root_ca_spki_sha256'] === 'string'
    && typeof msg['server_cert_pem'] === 'string'
    && typeof msg['server_cert_fingerprint'] === 'string'
    && typeof msg['signed_client_cert_pem'] === 'string'
}

function readyString(msg: Record<string, unknown>, field: string): string {
  const value = msg[field]
  if (typeof value !== 'string' || value === '') throw new Error('ready frame missing ' + field)
  return value
}

export function parseReadyFrame(line: unknown): ReadyFrame {
  let parsed: unknown
  let rest = ''
  try {
    const decoded = readJSONValue(String(line))
    parsed = decoded.value
    rest = decoded.rest
  } catch {
    throw new Error('ready frame rejected')
  }
  if (rest !== '') throw new Error('ready frame rejected: trailing')
  if (!isRecord(parsed)) throw new Error('ready frame rejected')
  const msg = parsed
  if (Object.prototype.hasOwnProperty.call(msg, 'endpoint') && msg['endpoint'] === null) {
    throw new Error('ready frame rejected: null')
  }
  if (msg['status'] !== 'READY' || msg['proto_ver'] !== PROTO_VER) {
    throw new Error('ready frame rejected')
  }
  if (msg['transport'] !== 'uds' && msg['transport'] !== 'pipe') {
    throw new Error('tcp fallback refused')
  }
  if (msg['server_name'] !== SERVER_NAME || String(msg['server_name']).includes('.local')) {
    throw new Error('server name rejected')
  }
  if (typeof msg['endpoint'] !== 'string' || msg['endpoint'].trim() === '') {
    throw new Error('ready endpoint rejected')
  }
  if (/[\0\r\n]/.test(msg['endpoint'])) throw new Error('ready endpoint rejected')
  if (msg['transport'] === 'uds') {
    if (!msg['endpoint'].startsWith('/') || Buffer.byteLength(msg['endpoint']) > 100) {
      throw new Error('ready endpoint rejected')
    }
  }
  if (msg['transport'] === 'pipe' && !msg['endpoint'].startsWith('\\\\.\\pipe\\')) {
    throw new Error('ready endpoint rejected')
  }
  for (const field of ['root_ca_cert_pem', 'root_ca_spki_sha256', 'server_cert_pem', 'server_cert_fingerprint', 'signed_client_cert_pem']) {
    readyString(msg, field)
  }
  if (!isReadyFrame(msg)) throw new Error('ready frame rejected')
  return msg
}

export function verifyOfflineChain(spec: ChainSpec): { root: crypto.X509Certificate; server: crypto.X509Certificate; client: crypto.X509Certificate; spki: string; fingerprint: string } {
  const root = new crypto.X509Certificate(spec.rootCaPem)
  const server = new crypto.X509Certificate(spec.serverCertPem)
  const client = new crypto.X509Certificate(spec.clientCertPem)
  if (!server.verify(root.publicKey)) throw new Error('server chain rejected')
  if (!client.verify(root.publicKey)) throw new Error('client chain rejected')
  const spki = sha256Hex(derBuffer(root.publicKey.export({ type: 'spki', format: 'der' })))
  if (spki !== String(spec.rootCaSpkiSha256).toLowerCase()) throw new Error('spki mismatch')
  const fingerprint = sha256Hex(server.raw)
  if (fingerprint !== String(spec.serverCertFingerprint).toLowerCase()) throw new Error('fingerprint mismatch')
  const localDer = derBuffer(spec.localPublicKey.export({ type: 'spki', format: 'der' }))
  const certDer = derBuffer(client.publicKey.export({ type: 'spki', format: 'der' }))
  if (!localDer.equals(certDer)) throw new Error('client key mismatch')
  return { root, server, client, spki, fingerprint }
}

export function assertSecurePeer(sock: PeerSocket, expectedDer: unknown, expectedFingerprint: unknown): boolean {
  const destroy = (reason: string) => {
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

export function createPinnedAgent(options: {
  socketPath?: string
  cert?: string
  key?: string
  ca?: string
  expectedServerCertDer?: Buffer
  serverCertFingerprint?: string
  connect?: (options: tls.ConnectionOptions) => PeerSocket
}): http.Agent {
  const connect = options && options.connect ? options.connect : (tlsOptions: tls.ConnectionOptions) => tls.connect(tlsOptions) as PeerSocket
  const agent = new http.Agent({ keepAlive: false })
  const openConnection: NonNullable<http.Agent['createConnection']> = function createConnection(_requestOptions, callback) {
    if (typeof callback !== 'function') {
      throw new TypeError('createConnection callback required')
    }
    const report = callback as (err: Error | null, stream?: tls.TLSSocket) => void
    let settled = false
    const finish = (err: Error | null, sock?: PeerSocket) => {
      if (settled) return
      settled = true
      if (err) report(err)
      else report(null, sock as tls.TLSSocket)
    }
    if (!options || !options.socketPath) {
      queueMicrotask(() => finish(new Error('tcp fallback refused')))
      return undefined
    }
    const tlsOptions: tls.ConnectionOptions = {
      path: options.socketPath,
      servername: SERVER_NAME,
      ALPNProtocols: ['http/1.1'],
      minVersion: 'TLSv1.3',
      maxVersion: 'TLSv1.3',
      rejectUnauthorized: true,
    }
    if (options.cert !== undefined) tlsOptions.cert = options.cert
    if (options.key !== undefined) tlsOptions.key = options.key
    if (options.ca !== undefined) tlsOptions.ca = options.ca
    const sock = connect(tlsOptions)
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
  agent.createConnection = openConnection
  return agent
}

export { PROTO_VER, SERVER_NAME }
