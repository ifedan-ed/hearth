// Video and audio on an end-to-end link's page, played as they download
// (decisions.md, "End-to-end public links": video streams). A service
// worker scoped to /e/ (public/elink-sw.js) answers the player's ranged
// requests for /e/<token>/stream/<id> by asking this page, which has the
// encryption worker open only the sealed chunks each range touches. The
// service worker holds no key. Where it is not in control (a hard reload,
// a browser that refuses it), playMedia says so and the page opens the
// whole file first instead.
import { call } from '../../crypt/client'

type Source = { token: string; path: string; fileKey: Uint8Array; mime: string }

const sources = new Map<string, Source>()
let listening = false

// The service worker's script goes through a Trusted Types policy of its
// own (named in the link page's CSP) that accepts exactly it.
type TT = { createPolicy: (name: string, rules: { createScriptURL: (u: string) => string }) => { createScriptURL: (u: string) => unknown } }
const SW = '/elink-sw.js'
let policy: { createScriptURL: (u: string) => unknown } | undefined

// ready registers the service worker once and says whether it controls
// this page (in at most a few seconds).
let readying: Promise<boolean> | null = null
function ready(): Promise<boolean> {
  readying ??= (async () => {
    const sw = navigator.serviceWorker
    if (!sw) return false
    try {
      const tt = (globalThis as { trustedTypes?: TT }).trustedTypes
      policy ??= tt?.createPolicy('hearth-elink-sw', {
        createScriptURL: (u) => {
          if (u !== SW) throw new TypeError('hearth-elink-sw: only the link page’s relay')
          return u
        },
      })
      const reg = await sw.register((policy ? policy.createScriptURL(SW) : SW) as string, { scope: '/e/' })
      if (sw.controller) return true
      // Active already but not in control: a hard reload, which bypasses
      // service workers until the next load.
      if (reg.active && !reg.installing && !reg.waiting) return false
      // A first visit: the worker claims the page when it is active.
      return await new Promise<boolean>((resolve) => {
        const t = setTimeout(() => resolve(false), 4000)
        sw.addEventListener('controllerchange', () => { clearTimeout(t); resolve(true) }, { once: true })
      })
    } catch {
      return false
    }
  })()
  return readying
}

// listen answers the service worker's range requests from this page's
// sources.
function listen() {
  if (listening) return
  listening = true
  navigator.serviceWorker.addEventListener('message', (e: MessageEvent<{ type?: string; id: string; start: number; end: number }>) => {
    if (e.data?.type !== 'elink-range' || !e.ports[0]) return
    const port = e.ports[0]
    const s = sources.get(e.data.id)
    if (!s) return port.postMessage({ ok: false, status: 404 })
    call('linkRange', { token: s.token, path: s.path, fileKey: s.fileKey, start: e.data.start, end: e.data.end }).then(
      (r) => port.postMessage({ ok: true, mime: s.mime, start: r.start, total: r.total, bytes: r.bytes }, [r.bytes]),
      () => port.postMessage({ ok: false, status: 502 }),
    )
  })
}

// playMedia gives the address a <video> or <audio> plays a file below the
// link from, or null when the relay is not in control (the caller then
// opens the whole file).
export async function playMedia(token: string, path: string, fileKey: Uint8Array, mime: string): Promise<string | null> {
  if (!(await ready())) return null
  listen()
  const id = Array.from(crypto.getRandomValues(new Uint8Array(12)), (b) => b.toString(16).padStart(2, '0')).join('')
  sources.set(id, { token, path, fileKey, mime })
  return `/e/${token}/stream/${id}`
}
