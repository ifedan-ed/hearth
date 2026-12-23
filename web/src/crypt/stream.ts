// Video and audio that are end-to-end encrypted, played as they download
// (decisions.md, "End-to-end public links": video streams; "End-to-end
// files open in place"). A service worker scoped to /e/
// (public/elink-sw.js) answers the player's ranged requests by asking the
// page that owns the file, which has the encryption worker open only the
// sealed chunks each range touches. The service worker holds no key.
//
// It controls only pages under /e/. An end-to-end link's page is one
// (playOnLink); in Files the player stands in a frame at /e/player, whose
// empty page the service worker itself gives (playInFrame), so Hearth's
// other pages keep having no service worker between them and the network.
//
// Where the relay does not work (a hard reload, a private window, an app's
// web view), both answer null and the caller opens the whole file first.
import { call, faultOf } from './client'

// Media is a sealed file at url, opened with fileKey. onFault is told why
// a part of it did not open: the player itself only learns that it failed.
export type Media = { url: string; fileKey: Uint8Array; mime: string; onFault?: (message: string) => void }

const sources = new Map<string, Media>()
let listening = false

// The service worker's script goes through a Trusted Types policy of its
// own (named in the pages' CSP) that accepts exactly it.
type TT = { createPolicy: (name: string, rules: { createScriptURL: (u: string) => string }) => { createScriptURL: (u: string) => unknown } }
const SW = '/elink-sw.js'
let policy: { createScriptURL: (u: string) => unknown } | undefined

const register = () => {
  const tt = (globalThis as { trustedTypes?: TT }).trustedTypes
  policy ??= tt?.createPolicy('hearth-elink-sw', {
    createScriptURL: (u) => {
      if (u !== SW) throw new TypeError('hearth-elink-sw: only the link page’s relay')
      return u
    },
  })
  return navigator.serviceWorker.register((policy ? policy.createScriptURL(SW) : SW) as string, { scope: '/e/' })
}

const WAIT = 4000
const within = (p: Promise<boolean>) => Promise.race([p, new Promise<boolean>((r) => setTimeout(() => r(false), WAIT))])

// controlled says whether the relay is in control of this page, a link's
// (in at most a few seconds).
let readying: Promise<boolean> | null = null
function controlled(): Promise<boolean> {
  readying ??= (async () => {
    const sw = navigator.serviceWorker
    if (!sw) return false
    try {
      const reg = await register()
      if (sw.controller) return true
      // Active already but not in control: a hard reload, which bypasses
      // service workers until the next load.
      if (reg.active && !reg.installing && !reg.waiting) return false
      // A first visit: the worker claims the page when it is active.
      return await within(new Promise((resolve) => sw.addEventListener('controllerchange', () => resolve(true), { once: true })))
    } catch {
      return false
    }
  })()
  return readying
}

// active says whether the relay, in its current version, is there for a
// frame under /e/ to be loaded through.
let starting: Promise<boolean> | null = null
function active(): Promise<boolean> {
  starting ??= (async () => {
    if (!navigator.serviceWorker) return false
    try {
      const reg = await register()
      if (reg.active) await reg.update().catch(() => {})
      const next = reg.installing ?? reg.waiting
      if (!next) return !!reg.active
      return await within(new Promise((resolve) => {
        const look = () => { if (next.state === 'activated') resolve(true) }
        next.addEventListener('statechange', look)
        look()
      }))
    } catch {
      return false
    }
  })()
  return starting
}

// listen answers the service worker's range requests from this page's
// sources. mine: the file is this page's, so no other page is waited for.
function listen() {
  if (listening) return
  listening = true
  navigator.serviceWorker.addEventListener('message', (e: MessageEvent<{ type?: string; id: string; start: number; end: number }>) => {
    if (e.data?.type !== 'elink-range' || !e.ports[0]) return
    const port = e.ports[0]
    const s = sources.get(e.data.id)
    if (!s) return port.postMessage({ ok: false, mine: false, status: 404 })
    call('range', { url: s.url, fileKey: s.fileKey, start: e.data.start, end: e.data.end }).then(
      (r) => port.postMessage({ ok: true, mine: true, mime: s.mime, start: r.start, total: r.total, bytes: r.bytes }, [r.bytes]),
      (err) => {
        port.postMessage({ ok: false, mine: true, status: 502 })
        s.onFault?.(faultOf(err).message)
      },
    )
  })
  // Messages wait until the page says it listens, for one added late.
  navigator.serviceWorker.startMessages()
}

function add(m: Media): string {
  listen()
  const id = Array.from(crypto.getRandomValues(new Uint8Array(12)), (b) => b.toString(16).padStart(2, '0')).join('')
  sources.set(id, m)
  return id
}

// playOnLink gives the address a <video> or <audio> on the link's page
// plays from.
export async function playOnLink(token: string, m: Media): Promise<string | null> {
  return (await controlled()) ? `/e/${token}/stream/${add(m)}` : null
}

// FRAME is the address of the frame a player outside a link's page stands
// in (screens/files/SealedPlayer.tsx).
export const FRAME = '/e/player'

// playInFrame gives the address a <video> or <audio> inside that frame
// plays from, and stop, which ends it.
export async function playInFrame(m: Media): Promise<{ src: string; stop: () => void } | null> {
  if (!(await active())) return null
  const id = add(m)
  return { src: `${FRAME}/stream/${id}`, stop: () => sources.delete(id) }
}
