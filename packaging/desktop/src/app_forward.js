'use strict'

const http = require('http')
const { Readable } = require('stream')
const { classifyAppPath } = require('./bridge_policy')

const FORWARD_HEADERS = new Set(['accept', 'accept-language', 'content-type', 'last-event-id', 'range'])
const HOP_HEADERS = new Set(['connection', 'keep-alive', 'transfer-encoding', 'content-length', 'proxy-connection'])

function headerEntries(headers) {
  if (!headers) return []
  if (typeof headers.forEach === 'function') {
    const out = []
    headers.forEach((value, key) => out.push([key, value]))
    return out
  }
  return Object.entries(headers)
}

function forwardAppRequest(request, agent, httpRequest = http.request) {
  let url
  try {
    url = new URL(request.url)
  } catch {
    return Promise.resolve(new Response('forbidden', { status: 403 }))
  }
  const decision = classifyAppPath(url.pathname)
  if (!decision.ok) return Promise.resolve(new Response('forbidden', { status: 403 }))
  return new Promise((resolve) => {
    let settled = false
    const finish = (response) => {
      if (settled) return
      settled = true
      resolve(response)
    }
    const headers = {}
    for (const [key, value] of headerEntries(request.headers)) {
      const lower = String(key).toLowerCase()
      if (FORWARD_HEADERS.has(lower)) headers[lower] = value
    }
    let upstream
    try {
      upstream = httpRequest({
        agent,
        protocol: 'http:',
        hostname: 'tongtou-core.internal',
        method: request.method || 'GET',
        path: url.pathname + url.search,
        headers,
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
          finish(new Response(Readable.toWeb(incoming), { status, headers: responseHeaders }))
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
    if (request.body && typeof request.body.getReader === 'function') {
      Readable.fromWeb(request.body).pipe(upstream)
    } else {
      upstream.end()
    }
  })
}

module.exports = { forwardAppRequest }
