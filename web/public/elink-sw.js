// The end-to-end link page's video relay (decisions.md, "End-to-end
// public links": video streams). Scoped to /e/, registered by the link
// page (web/src/screens/elink/stream.ts) and nothing else.
//
// A <video> on the link page plays /e/<token>/stream/<id>. Its ranged
// requests come here; each is passed to the page that owns the video,
// whose encryption worker fetches only the sealed chunks the range touches
// and opens them, and the plaintext part comes back to be answered as a
// 206. This worker holds no key and keeps no bytes beyond the answer it
// is giving: it only relays. Anything else under /e/ (the page itself)
// goes to the network untouched.
'use strict'

const STREAM = /^\/e\/[A-Za-z0-9]{22}\/stream\/([A-Za-z0-9]{1,40})$/

self.addEventListener('install', () => self.skipWaiting())
self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()))

self.addEventListener('fetch', (e) => {
  const url = new URL(e.request.url)
  const m = url.origin === self.location.origin && STREAM.exec(url.pathname)
  if (!m) return
  e.respondWith(relay(e, m[1]))
})

// relay asks the page for the bytes of the range the request names.
async function relay(e, id) {
  const range = /^bytes=(\d+)-(\d*)$/.exec(e.request.headers.get('Range') || '')
  const start = range ? Number(range[1]) : 0
  const end = range && range[2] !== '' ? Number(range[2]) : -1
  const client = await pageOf(e)
  if (!client) return new Response(null, { status: 503 })
  const answer = await new Promise((resolve) => {
    const ch = new MessageChannel()
    ch.port1.onmessage = (m) => resolve(m.data)
    client.postMessage({ type: 'elink-range', id, start, end }, [ch.port2])
    // A page that went away never answers.
    setTimeout(() => resolve({ ok: false, status: 504 }), 60000)
  })
  if (!answer.ok) return new Response(null, { status: answer.status || 500 })
  const last = answer.start + answer.bytes.byteLength - 1
  return new Response(answer.bytes, {
    status: 206,
    headers: {
      'Content-Type': answer.mime,
      'Content-Length': String(answer.bytes.byteLength),
      'Content-Range': `bytes ${answer.start}-${last}/${answer.total}`,
      'Accept-Ranges': 'bytes',
      'Cache-Control': 'no-store',
    },
  })
}

// pageOf is the window the request came from: the video's page (the
// request's own client), or, where a browser leaves it out for media,
// the link page of the same link.
async function pageOf(e) {
  if (e.clientId) {
    const c = await self.clients.get(e.clientId)
    if (c) return c
  }
  const token = new URL(e.request.url).pathname.split('/')[2]
  const all = await self.clients.matchAll({ type: 'window' })
  return all.find((c) => new URL(c.url).pathname === `/e/${token}`) || null
}
