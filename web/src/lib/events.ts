// The live event stream: one EventSource per tab (GET /api/v1/events).
// Screens subscribe to the event types they care about.
//
// The browser reconnects an EventSource by itself only after a network
// error. An answer that is not the stream (a 502 or 503 from the proxy
// while Hearth restarts for a deploy, a 401) closes it for good, and the
// tab then heard nothing more until it was reloaded: new files, mail and
// changes stopped showing after every deploy. So a closed stream is
// opened again here, after a short wait that grows while it keeps
// failing, and at once when the tab comes back into view or the network
// returns. Each (re)connection starts with "hello"; screens that keep
// data on screen catch up on it (onCatchUp), since what happened while
// the stream was down was never sent.
//
// A computer that slept, or changed networks, can leave the stream "open"
// with nothing at its other end, and the browser says nothing: the page
// showed what was there before until it was reloaded. Hearth sends a
// ping every 25 seconds, so a stream silent for longer than two of them
// is taken for dead and opened anew (looked at when the tab comes into
// view and every half minute). When the network returns it is opened anew
// whatever it says (back).
type Handler = (data: any) => void
const handlers = new Map<string, Set<Handler>>()
let source: EventSource | null = null
// wanted: connect() was called and disconnect() not since.
let wanted = false
// failures in a row, for the wait before the next try; timer: that try.
let failures = 0
let timer: ReturnType<typeof setTimeout> | undefined
// missed: the stream failed since its last hello, so events may have
// gone unsent; the next hello is a catch-up. catchUps: who wants to know.
let missed = false
const catchUps = new Set<() => void>()

const types = ['hello', 'notification', 'notifications', 'session_ended', 'files', 'ping', 'pim.object', 'pim.collection', 'pim.inbox', 'mail', 'mail.unread', 'mail.new', 'mail.accounts', 'mail.signatures', 'notes.update', 'notes.reset', 'notes.presence', 'notes.saved', 'scanner', 'deck', 'photos', 'typst.live', 'typst.presence', 'typst.saved', 'typst.unsaved', 'copilot_presentation', 'copilot_report', 'copilot_infographic', 'copilot_chat', 'copilot_title', 'talk', 'tables', 'tables.import', 'spaces', 'files.archive', 'files.link', 'files.copy', 'files.ended']

// RETRY_MS is the first wait before a closed stream is opened again; it
// doubles with each failure in a row, up to RETRY_MAX_MS.
const RETRY_MS = 1000
const RETRY_MAX_MS = 30_000

// SILENT_MS without a word from the stream, and it is dead: more than two
// of Hearth's pings (internal/httpapi, pingEvery). heard: the last word,
// or the opening; look: the regular look at it.
const SILENT_MS = 60_000
const LOOK_MS = 30_000
let heard = 0
let look: ReturnType<typeof setInterval> | undefined

function open() {
  clearTimeout(timer)
  timer = undefined
  heard = Date.now()
  const es = new EventSource('/api/v1/events')
  source = es
  for (const t of types) {
    es.addEventListener(t, (e) => {
      heard = Date.now()
      const data = JSON.parse((e as MessageEvent).data || '{}')
      handlers.get(t)?.forEach((h) => h(data))
      if (t === 'hello') {
        failures = 0
        if (missed) catchUps.forEach((h) => h())
        missed = false
      }
    })
  }
  es.onerror = () => {
    missed = true
    // CONNECTING: the browser is already trying again by itself.
    if (es.readyState !== EventSource.CLOSED || source !== es) return
    source = null
    if (!wanted) return
    const wait = Math.min(RETRY_MAX_MS, RETRY_MS * 2 ** failures++)
    timer = setTimeout(open, wait)
  }
}

// revive replaces a stream that is open and went silent (one still
// connecting is the browser's own try).
function revive() {
  if (source?.readyState === EventSource.OPEN && Date.now() - heard >= SILENT_MS) back()
}

// now opens a closed stream at once (the tab seen again, or left: it is
// tried once more) instead of waiting out the current pause. It, revive
// and back are only listening between connect and disconnect.
function now() {
  revive()
  if (!source) open()
}

// back: the network returned. The stream from before it went may still
// count as open, and the browser's own next try is seconds away: a call
// that started meanwhile would ring late. So a new one is opened at once,
// in a tab out of sight too (it rings there as well).
function back() {
  source?.close()
  missed = true
  open()
}

export function connect() {
  if (wanted) return
  wanted = true
  addEventListener('online', back)
  document.addEventListener('visibilitychange', now)
  look = setInterval(revive, LOOK_MS)
  open()
}

export function disconnect() {
  wanted = false
  clearTimeout(timer)
  timer = undefined
  clearInterval(look)
  removeEventListener('online', back)
  document.removeEventListener('visibilitychange', now)
  source?.close()
  source = null
}

export function on(type: string, h: Handler): () => void {
  if (!handlers.has(type)) handlers.set(type, new Set())
  handlers.get(type)!.add(h)
  return () => {
    handlers.get(type)!.delete(h)
  }
}

/** onCatchUp runs h when the stream is back after failing (dropped, refused, the tab asleep): events may have been missed meanwhile. */
export function onCatchUp(h: () => void): () => void {
  catchUps.add(h)
  return () => {
    catchUps.delete(h)
  }
}
