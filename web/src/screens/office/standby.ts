// An editor kept ready (docs/office-speed-capacity.md, section 7). Most of a
// warm open's time on a person's computer was the editor's application
// loading itself: its code compiled and run, its interface built (0.5 to
// 0.9 s of about 2 s, measured). While Files lists office documents on a
// computer, this module frames the engine's hearth-standby.html (in the
// engine image, hearth-office's hearth/standby), hidden, and has it load
// the application for the file type listed most; when the person opens a
// document of that type to edit, the Office screen hands the open to that
// frame and shows it where its own frame would be (Frame.tsx), and the
// document appears without the application loading first.
//
// A frame cannot be moved in the page without loading again, so the frame
// lives at the end of the body and the screen places it over its stage
// (position: fixed, kept to the stage's box). It is used once: after an
// open it is that document's editor, and it is removed with the screen. The
// next listing keeps a new one ready.
//
// It holds back where the prime does (the admins' switch, Boot.office.prime;
// a costly connection) and on phones' browsers, whose memory a second
// editor would take; and it starts only when the page is idle. In Hearth's
// native apps a phone gets one, the phone's editor (the app keeps one web
// view for it and drops it when Android asks for memory back). A frame the engine does
// not answer within LIMIT is removed.
import type { Boot } from '../../api/client'
import { api } from '../../api/client'
import { affordable, kindOf } from './prime'
import { isDark, isPhone, type OfficeSession } from './api'
import { inApp } from '../../lib/inApp'

type Info = { action: string; config: string; engineOrigin: string }

// LIMIT: a frame that has not said it is waiting by then is removed (an
// engine without the page, or down); the next listing tries again.
const LIMIT = 60_000

/** A frame kept ready, and what it was kept ready for. */
export type Standby = {
  frame: HTMLIFrameElement
  ext: string
  dark: boolean
  /** Kept ready as the phone's editor (in Hearth's native apps only). */
  phone: boolean
  origin: string
  state: 'loading' | 'waiting' | 'used'
}

let current: Standby | null = null

/** extOf is a file name's extension, lower case. */
const extOf = (name: string) => {
  const dot = name.lastIndexOf('.')
  return dot > 0 ? name.slice(dot + 1).toLowerCase() : ''
}

// mostListed is the office file type listed most among names ('' when none).
export function mostListed(names: string[]): string {
  const counts = new Map<string, number>()
  for (const n of names) {
    if (!kindOf(n)) continue
    const e = extOf(n)
    counts.set(e, (counts.get(e) ?? 0) + 1)
  }
  let best = '', most = 0
  for (const [e, c] of counts) if (c > most) { best = e; most = c }
  return best
}

/**
 * keep makes sure an editor is kept ready for the office file type listed
 * most among names, if Boot allows it and this is a computer on a fine
 * connection. Safe to call on every listing: a frame already kept ready (or
 * one in use) is left as it is.
 */
export function keep(office: Boot['office'], names: string[], phone = isPhone(), app = inApp): void {
  // The app asks only on an unmetered network (its own check): a phone's
  // pointer does not count as a costly connection there.
  if (!office?.enabled || !office.prime || !office.origin || (phone && !app) || current || inOffice() || !affordable(undefined, phone && !app)) return
  const ext = mostListed(names)
  if (!ext) return
  const dark = isDark()
  const s: Standby = { frame: document.createElement('iframe'), ext, dark, phone, origin: office.origin, state: 'loading' }
  current = s
  api<Info>('POST', '/office/standby', { ext, dark, phone }).then(
    (info) => { if (current === s) start(s, info) },
    () => { if (current === s) current = null },
  )
}

// inOffice: the Office screen is showing (a listing's idle callback can come
// after the person opened a document); no second editor beside it.
const inOffice = () => location.pathname.startsWith('/office/')

function start(s: Standby, info: Info) {
  if (info.engineOrigin !== s.origin || inOffice()) { current = null; return }
  const f = s.frame
  f.className = 'office-standby'
  // Hidden but laid out at the window's size, so the editor's interface is
  // built at about the size it will be shown at. Styles here, not in
  // office.css: that sheet comes with the Office screen, this frame with
  // Files.
  Object.assign(f.style, { position: 'fixed', left: '0', top: '0', width: '100vw', height: '100vh', border: '0',
    visibility: 'hidden', pointerEvents: 'none' })
  f.title = 'Editor'
  f.setAttribute('aria-hidden', 'true')
  f.tabIndex = -1
  f.allow = 'clipboard-read; clipboard-write; microphone; fullscreen'
  f.allowFullscreen = true
  // nginx sends this unversioned address on to the engine's current
  // version, as for hearth-prime.html.
  f.src = `${s.origin}/web-apps/apps/api/documents/hearth-standby.html?host=${encodeURIComponent(location.origin)}`
  const timer = window.setTimeout(() => { if (s.state === 'loading') drop(s) }, LIMIT)
  const onMessage = (e: MessageEvent) => {
    if (e.origin !== s.origin || e.source !== f.contentWindow || typeof e.data !== 'string') return
    let m: { hearthStandby?: string }
    try { m = JSON.parse(e.data) } catch { return }
    if (m.hearthStandby === 'loaded' && s.state === 'loading') {
      post(s, { hearthStandby: 'prepare', action: info.action, config: info.config, fileType: s.ext })
    } else if (m.hearthStandby === 'waiting' && s.state === 'loading') {
      s.state = 'waiting'
      clearTimeout(timer)
      performance.mark('hearth-office-standby', { detail: { ext: s.ext } })
    } else if (m.hearthStandby === 'failed' && s.state === 'loading') {
      clearTimeout(timer)
      drop(s)
    }
    if (s.state !== 'loading') removeEventListener('message', onMessage)
  }
  addEventListener('message', onMessage)
  document.body.appendChild(f)
}

function post(s: Standby, msg: object) {
  s.frame.contentWindow?.postMessage(JSON.stringify(msg), s.origin)
}

function drop(s: Standby) {
  s.frame.remove()
  if (current === s) current = null
}

/**
 * fits says whether the frame kept ready would take an open of the file
 * named name for editing now (claim's test, before there is a session),
 * so the open can ask Hearth for the engine's page with it (early.ts).
 */
export function fits(name: string): boolean {
  const s = current
  return !!s && s.state === 'waiting' && isPhone() === s.phone && isDark() === s.dark && extOf(name) === s.ext
}

/**
 * claim hands the frame kept ready to an editor opening session, when it
 * was kept ready for this: a document of its type, to edit, on a computer,
 * in the same theme, from the same engine. The frame is then the caller's:
 * open() gives it the document, release() removes it. Without a match it
 * answers null and the editor opens in a frame of its own.
 */
export function claim(session: OfficeSession): Claimed | null {
  const s = current
  if (!s || s.state !== 'waiting' || session.mode !== 'edit' || isPhone() !== s.phone || isDark() !== s.dark
    || session.engineOrigin !== s.origin || extOf(session.name) !== s.ext) return null
  s.state = 'used'
  current = null
  return {
    frame: s.frame,
    // page: the engine's page, when Hearth fetched it with the open
    // (internal/office page.go); the frame then posts nothing itself.
    open: () => post(s, { hearthStandby: 'open', action: session.action, fields: session.fields, page: session.page }),
    release: () => s.frame.remove(),
  }
}

/** A claimed frame: the screen's to place, open and remove. */
export type Claimed = { frame: HTMLIFrameElement; open: () => void; release: () => void }

/** forget removes a frame kept ready but not used: the Office screen opened
 * a document without it. */
export function forget(): void {
  if (current) drop(current)
}
