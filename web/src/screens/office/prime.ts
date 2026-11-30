// Preparing the editor in the background (docs/office-speed-capacity.md,
// step 2). A first open of a document downloaded the whole editor (about
// 23 MB, two thirds of it fonts) before showing anything: 8 s on a good
// home line, 29 s on 4G. When Files lists office documents, this module
// frames Hearth Office's own page for it (hearth-prime.html in the
// engine image, hearth-office's hearth/prime), hidden, while the page is
// idle; that page lets the editor's service worker fetch the editor's
// code and base fonts for the kinds listed. The first open is then a
// later open, and so is the first open after an engine update.
//
// It holds back when the download would cost the person: on a
// data-saving connection, a slow one (2G or 3G as the browser rates it),
// mobile data, or a phone whose browser does not say what its connection
// is (Safari); while the tab is hidden; and when the admins have switched
// it off (Boot.office.prime). It runs once per tab and engine; the page
// it frames finds what is already cached and fetches only the rest.
//
// Files' listing calls prime() only (modules/office.ts); it also starts the
// editor kept ready (standby.ts), which has its own conditions.
//
// The page reports back by postMessage; when it is done, the frame is
// removed and performance.mark('hearth-office-primed') is set (the speed
// measurement waits for it).
import type { Boot } from '../../api/client'
import { isPhone } from './api'

// Kinds of the engine's editors, as its sdkjs folders name them.
export type EditorKind = 'word' | 'cell' | 'slide'

// kindOf says which editor a file name opens in (none for a PDF, a
// drawing or anything else the core list does not cover).
const kinds: Record<string, EditorKind> = {
  docx: 'word', docm: 'word', dotx: 'word', dotm: 'word', doc: 'word', dot: 'word', odt: 'word', ott: 'word', rtf: 'word', txt: 'word', fodt: 'word',
  xlsx: 'cell', xlsm: 'cell', xltx: 'cell', xltm: 'cell', xls: 'cell', xlt: 'cell', ods: 'cell', ots: 'cell', csv: 'cell', fods: 'cell',
  pptx: 'slide', pptm: 'slide', potx: 'slide', potm: 'slide', ppt: 'slide', pot: 'slide', ppsx: 'slide', pps: 'slide', odp: 'slide', otp: 'slide', fodp: 'slide',
}
export function kindOf(name: string): EditorKind | undefined {
  const dot = name.lastIndexOf('.')
  return dot > 0 ? kinds[name.slice(dot + 1).toLowerCase()] : undefined
}

// The Network Information API (Chromium; absent in Safari and Firefox).
type Connection = EventTarget & { saveData?: boolean; effectiveType?: string; type?: string }
const connection = () => (navigator as Navigator & { connection?: Connection }).connection

// affordable says whether the download is fine on this connection now.
export function affordable(c: Connection | undefined = connection(), phone = matchMedia('(pointer: coarse)').matches): boolean {
  if (!c) return !phone
  if (c.saveData) return false
  if (c.type === 'cellular') return false
  return !['slow-2g', '2g', '3g'].includes(c.effectiveType ?? '')
}

// Each engine is primed once per tab; the kinds already asked for.
const asked = new Map<string, Set<EditorKind>>()

// LIMIT: a frame that has not reported by then is removed (the engine is
// down, or an older engine without the page); the next listing tries again.
const LIMIT = 5 * 60_000

/**
 * prime prepares the editor for the kinds among names, if Boot allows it
 * and the connection is fine. Safe to call on every listing.
 */
export function prime(office: Boot['office'], names: string[], phone = isPhone()): void {
  // The editor kept ready for the type listed most (standby.ts) starts
  // here too, so the first page carries nothing of it.
  import('./standby').then((m) => m.keep(office, names, phone)).catch(() => {})
  if (!office?.enabled || !office.prime || !office.origin || !affordable()) return
  const done = asked.get(office.origin) ?? new Set<EditorKind>()
  const want = [...new Set(names.map(kindOf).filter((k): k is EditorKind => !!k))].filter((k) => !done.has(k))
  if (!want.length) return
  want.forEach((k) => done.add(k))
  asked.set(office.origin, done)
  // Not finished (stopped, refused, timed out): the next listing asks again.
  run(office.origin, want, phone, (ok) => { if (!ok) want.forEach((k) => done.delete(k)) })
}

function run(origin: string, want: EditorKind[], phone: boolean, ended: (ok: boolean) => void) {
  const q = new URLSearchParams({ kinds: want.join(','), ui: phone ? 'mobile' : 'main', lang: document.documentElement.lang || 'en', host: location.origin })
  const frame = document.createElement('iframe')
  frame.hidden = true
  frame.setAttribute('aria-hidden', 'true')
  frame.tabIndex = -1
  frame.title = 'Editor'
  // nginx sends this unversioned address on to the engine's current
  // version, inside its service worker's scope.
  frame.src = `${origin}/web-apps/apps/api/documents/hearth-prime.html?${q}`
  let timer = 0
  const c = connection()
  const stop = (ok: boolean) => {
    clearTimeout(timer)
    removeEventListener('message', onMessage)
    c?.removeEventListener('change', onChange)
    frame.remove()
    ended(ok)
  }
  // A connection that turns costly mid-way stops it; the page's own
  // pause covers a hidden tab.
  const onChange = () => { if (!affordable()) stop(false) }
  const onMessage = (e: MessageEvent) => {
    if (e.origin !== origin || e.source !== frame.contentWindow || typeof e.data !== 'string') return
    let m: { hearthPrime?: string }
    try {
      m = JSON.parse(e.data)
    } catch {
      return
    }
    if (!m.hearthPrime) return
    if (m.hearthPrime === 'done') performance.mark('hearth-office-primed', { detail: m })
    // 'skipped': this browser has no service worker; not asked again.
    stop(m.hearthPrime !== 'failed')
  }
  addEventListener('message', onMessage)
  c?.addEventListener('change', onChange)
  timer = window.setTimeout(() => stop(false), LIMIT)
  document.body.appendChild(frame)
}
