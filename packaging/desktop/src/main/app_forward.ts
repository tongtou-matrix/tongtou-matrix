import * as http from 'http'
import { Readable } from 'stream'
import { classifyAppPath } from './bridge_policy.js'

const FORWARD_HEADERS = new Set(['accept', 'accept-language', 'content-type', 'last-event-id', 'range'])
const HOP_HEADERS = new Set(['connection', 'keep-alive', 'transfer-encoding', 'content-length', 'proxy-connection'])

interface HeaderBag {
  forEach?: (fn: (value: unknown, key: unknown) => void) => void
}

interface IncomingLike {
  headers?: Record<string, string | string[] | undefined>
  statusCode?: number
  on?: (event: string, listener: () => void) => void
  destroy?: () => void
  resume?: () => void
}

interface UpstreamLike {
  on(event: string, listener: () => void): unknown
  destroy?: (err?: Error) => unknown
  end(): unknown
}

interface ForwardRequest {
  url: string
  method?: string
  headers?: unknown
  signal?: AbortSignal
  body?: unknown
}

function headerEntries(headers: unknown): [string, unknown][] {
  if (!headers || typeof headers !== 'object') return []
  const bag = headers as HeaderBag
  if (typeof bag.forEach === 'function') {
    const out: [string, unknown][] = []
    bag.forEach((value, key) => out.push([String(key), value]))
    return out
  }
  return Object.entries(headers as Record<string, unknown>)
}

export function forwardAppRequest(
  request: ForwardRequest,
  agent: unknown,
  httpRequest: (options: http.RequestOptions, callback: (incoming: IncomingLike) => void) => UpstreamLike = (options, callback) => {
    return http.request(options, callback as (incoming: http.IncomingMessage) => void) as UpstreamLike
  },
): Promise<Response> {
  let url: URL
  try {
    url = new URL(request.url)
  } catch {
    return Promise.resolve(new Response('forbidden', { status: 403 }))
  }
  const decision = classifyAppPath(url.pathname)
  if (!decision.ok) return Promise.resolve(new Response('forbidden', { status: 403 }))
  return new Promise((resolve) => {
    let settled = false
    const finish = (response: Response) => {
      if (settled) return
      settled = true
      resolve(response)
    }
    const headers: Record<string, unknown> = {}
    for (const [key, value] of headerEntries(request.headers)) {
      const lower = String(key).toLowerCase()
      if (FORWARD_HEADERS.has(lower)) headers[lower] = value
    }
    let upstream: UpstreamLike
    try {
      upstream = httpRequest({
        agent: agent as http.Agent,
        protocol: 'http:',
        hostname: 'tongtou-core.internal',
        method: request.method || 'GET',
        path: url.pathname + url.search,
        headers: headers as http.OutgoingHttpHeaders,
      }, (incoming) => {
        const fail = () => {
          try {
            if (incoming && typeof incoming.destroy === 'function') incoming.destroy()
          } catch { /* already closed */ }
          finish(new Response('bad gateway', { status: 502 }))
        }
        if (incoming && typeof incoming.on === 'function') {
          incoming.on('error', () => {
            if (!settled) fail()
          })
        }
        try {
          const responseHeaders = new Headers()
          for (const [key, value] of Object.entries(incoming.headers || {})) {
            const lower = key.toLowerCase()
            if (HOP_HEADERS.has(lower)) continue
            const text = Array.isArray(value) ? value.join(', ') : String(value)
            responseHeaders.set(lower, text)
          }
          const status = incoming.statusCode || 200
          const method = String(request.method || 'GET').toUpperCase()
          const nullBody = status === 204 || status === 205 || status === 304 || method === 'HEAD'
          if (nullBody) {
            if (typeof incoming.resume === 'function') incoming.resume()
            finish(new Response(null, { status, headers: responseHeaders }))
            return
          }
          const web: unknown = Readable.toWeb(incoming as Readable)
          finish(new Response(web as BodyInit, { status, headers: responseHeaders }))
        } catch {
          fail()
        }
      })
    } catch {
      finish(new Response('bad gateway', { status: 502 }))
      return
    }
    upstream.on('error', () => finish(new Response('bad gateway', { status: 502 })))
    const abort = () => {
      if (typeof upstream.destroy === 'function') upstream.destroy(new Error('aborted'))
    }
    if (request.signal) {
      if (request.signal.aborted) abort()
      else request.signal.addEventListener('abort', abort, { once: true })
    }
    const rawBody: unknown = request.body
    if (rawBody && typeof rawBody === 'object' && 'getReader' in rawBody && typeof rawBody.getReader === 'function') {
      Readable.fromWeb(rawBody as Parameters<typeof Readable.fromWeb>[0]).pipe(upstream as NodeJS.WritableStream)
    } else {
      upstream.end()
    }
  })
}
