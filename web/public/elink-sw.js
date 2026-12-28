// The relay for end-to-end encrypted video and audio (decisions.md,
// "End-to-end public links": video streams). Scoped to /e/, registered by
// web/src/crypt/stream.ts and nothing else.
//
// A <video> on a link's page plays /e/<token>/stream/<id>; one in Files
// stands in a frame at /e/player, whose empty page is given here, and
// plays /e/player/stream/<id>. Its ranged requests come here; each is
// passed to the page that owns the video, whose encryption worker fetches
// only the sealed chunks the range touches and opens them, and the
// plaintext part comes back to be answered as a 206. This worker holds no
// key and keeps no bytes beyond the answer it is giving: it only relays.
// Anything else under /e/ (a link's page itself) goes to the network
// untouched.
'use strict'

const STREAM = /^\/e\/(?:[A-Za-z0-9]{22}|player)\/stream\/([A-Za-z0-9]{1,40})$/
const PLAYER = '/e/player'

self.addEventListener('install', () => self.skipWaiting())
self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()))

self.addEventListener('fetch', (e) => {
  const url = new URL(e.request.url)
  if (url.origin !== self.location.origin) return
  if (url.pathname === PLAYER) return e.respondWith(player())
  const m = STREAM.exec(url.pathname)
  if (!m) return
  e.respondWith(relay(e, m[1]))
})

// player is the frame's page: nothing but room for the player, which
// Files puts in it. No script runs there and it loads nothing but media
// of this origin.
function player() {
  const nonce = crypto.randomUUID()
  return new Response(`<!doctype html><html lang="en" data-relay="player"><meta charset="utf-8"><title>Player</title><style nonce="${nonce}">
html,body{margin:0;height:100%}body{display:grid;grid-template:minmax(0,1fr)/minmax(0,1fr);place-items:center;overflow:hidden}
video{max-width:100%;max-height:100%}audio{width:min(520px,90%)}</style><body></body></html>`, {
    headers: {
      'Content-Type': 'text/html; charset=utf-8',
      'Content-Security-Policy': `default-src 'none'; media-src 'self'; style-src 'nonce-${nonce}'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'`,
      'Referrer-Policy': 'no-referrer',
      'X-Content-Type-Options': 'nosniff',
      'Cache-Control': 'no-store',
    },
  })
}

// WHOLE: answer the whole range asked for, in parts one after the other.
// Chromium takes a shorter 206 and asks for the rest itself, which also
// outlives this worker being stopped in between. Safari's engine takes the
// answer's length for the file's and stops playing there, and Firefox does
// not begin to play.
const WHOLE = !/Chrom(e|ium)/.test(self.navigator.userAgent)

// relay answers with the bytes of the range the request names, or its
// first part (WHOLE).
async function relay(e, id) {
  const range = /^bytes=(\d+)-(\d*)$/.exec(e.request.headers.get('Range') || '')
  const start = range ? Number(range[1]) : 0
  const end = range && range[2] !== '' ? Number(range[2]) : -1
  const pages = await pagesOf(e)
  if (pages.length === 0) return new Response(null, { status: 503 })
  const answer = await ask(pages, id, start, end)
  if (!answer.ok) return new Response(null, { status: answer.status || 500 })
  let last = answer.start + answer.bytes.byteLength - 1
  let body = answer.bytes
  const wanted = end < 0 ? answer.total - 1 : Math.min(end, answer.total - 1)
  if (WHOLE && last < wanted) {
    body = rest(pages, id, answer.bytes, last + 1, wanted)
    last = wanted
  }
  return new Response(body, {
    status: 206,
    headers: {
      'Content-Type': answer.mime,
      'Content-Length': String(last - answer.start + 1),
      'Content-Range': `bytes ${answer.start}-${last}/${answer.total}`,
      'Accept-Ranges': 'bytes',
      'Cache-Control': 'no-store',
      'X-Content-Type-Options': 'nosniff',
    },
  })
}

// rest is first and then the bytes from next to last, each part asked for
// when the player has taken the one before.
function rest(pages, id, first, next, last) {
  return new ReadableStream({
    async pull(c) {
      if (first) {
        c.enqueue(new Uint8Array(first))
        first = null
        return
      }
      const a = await ask(pages, id, next, last)
      if (!a.ok || a.bytes.byteLength === 0) return c.error(new Error('The file does not open'))
      c.enqueue(new Uint8Array(a.bytes))
      next += a.bytes.byteLength
      if (next > last) c.close()
    },
  }, { highWaterMark: 0 })
}

// ask has the page that owns the file open one part of it.
function ask(pages, id, start, end) {
  return new Promise((resolve) => {
    let left = pages.length
    for (const p of pages) {
      const ch = new MessageChannel()
      // The owner's word is the answer; another page's "not mine" only
      // when nobody owns it.
      ch.port1.onmessage = (m) => { if (m.data.ok || m.data.mine || --left === 0) resolve(m.data) }
      p.postMessage({ type: 'elink-range', id, start, end }, [ch.port2])
    }
    // A page that went away never answers.
    setTimeout(() => resolve({ ok: false, status: 504 }), 60000)
  })
}

// pagesOf is the windows to ask. A link's video: its page (the request's
// own client), or, where a browser leaves it out for media, the link page
// of the same link. The player's frame: Hearth's pages, one of which put
// it there and knows the id, which nobody can guess; the others say it is
// not theirs.
async function pagesOf(e) {
  const token = new URL(e.request.url).pathname.split('/')[2]
  if (token === 'player') {
    const all = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
    return all.filter((c) => !new URL(c.url).pathname.startsWith('/e/'))
  }
  if (e.clientId) {
    const c = await self.clients.get(e.clientId)
    if (c) return [c]
  }
  const all = await self.clients.matchAll({ type: 'window' })
  return all.filter((c) => new URL(c.url).pathname === `/e/${token}`)
}
