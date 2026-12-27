// The phone's own behaviour, in one place (docs/design.md, "Phone"):
//
// - The on-screen keyboard. iOS Safari does not shrink the page for the
//   keyboard (Chrome on Android may), so a bar fixed to the bottom sits
//   under it. visualViewport says how much of the window is still seen;
//   the rest at the bottom is the keyboard, written to the --kb custom
//   property, which fixed sheets and bars subtract (styles.css); what is
//   seen is --vv-top (the pan over it) and --vv-h. A field
//   that takes focus inside a fixed sheet is brought into view once the
//   keyboard is up.
// - The back gesture and button. On a touch screen an open overlay (a
//   dialog, a menu, the navigation drawer, a sidebar, the viewer) takes
//   one history entry, so Android's back button and iOS's edge swipe close
//   it instead of leaving the page. With a mouse on a wide window nothing
//   changes.
import { useEffect, useRef } from 'react'

// A phone or tablet, or a window as narrow as a phone: where an overlay
// covers the screen and back is how people leave it.
export const handheld = () => typeof matchMedia === 'function' && matchMedia('(pointer: coarse), (max-width: 720px)').matches

/** The keyboard's height over the layout viewport, in CSS px (0 when shut). */
export function keyboardInset(innerH: number, vv: { height: number; offsetTop: number; scale: number }): number {
  // Zoomed in, the visual viewport is smaller for that reason alone.
  if (vv.scale > 1.01) return 0
  return Math.max(0, Math.round(innerH - vv.height - vv.offsetTop))
}

// What the browser's own bar is tinted as: the signed-out pages stand on
// the primary colour (their drawing or picture), the signed-in ones under
// a header that has the page's neutral colour.
let barTone: 'brand' | 'page' = 'brand'

/**
 * syncThemeColor gives the browser's own bar (Safari's toolbar tint,
 * Chrome's status bar on Android) the colour of what is under it: the
 * primary colour on the signed-out pages (dimmed in dark themes), the
 * page's neutral colour under the signed-in header. The page ships the
 * default colour in its meta tag; this follows theming, the light or
 * dark choice and signing in.
 */
export function syncThemeColor() {
  const meta = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]')
  if (!meta || !document.body) return
  const probe = document.createElement('span')
  probe.style.color = barTone === 'page' ? 'var(--page-bg)' : 'color-mix(in srgb, var(--brand), #000 calc(var(--dim) * 100%))'
  document.body.append(probe)
  const c = getComputedStyle(probe).color
  probe.remove()
  if (c) meta.content = c
}

/** setBarTone says which of the two the browser's bar follows (the header sets it while it is on screen). */
export function setBarTone(tone: 'brand' | 'page') {
  barTone = tone
  syncThemeColor()
}

/**
 * installViewport starts the keyboard watch once, at boot. It costs one
 * listener and does nothing until the visual viewport changes. It also
 * keeps the browser's bar in the header's colour as the system switches
 * between light and dark.
 */
export function installViewport() {
  syncThemeColor()
  matchMedia('(prefers-color-scheme: dark)').addEventListener?.('change', syncThemeColor)
  const vv = window.visualViewport
  if (!vv) return
  let last = -1
  // up: the keyboard's own height when last seen (what the visual viewport
  // lacks of the window, however far the page is panned over it; under
  // 80 px it is a browser's bar, not a keyboard).
  let up = 0
  const set = (name: string, px: number) => document.documentElement.style.setProperty(name, `${px}px`)
  const update = () => {
    const kb = keyboardInset(innerHeight, vv)
    // --vv-top and --vv-h: where what is seen begins (how far the browser
    // has panned the page up over the keyboard) and how tall it is, above
    // Safari's toolbar, the keyboard and all. A fixed layer that must fill
    // exactly what is seen (Office's editor on a phone) uses them. While
    // pinch-zoomed they stay the whole window, as --kb stays 0.
    // (Written as they are: the visual viewport's events come only when
    // what is seen changes.)
    const zoomed = vv.scale > 1.01
    set('--vv-top', zoomed ? 0 : Math.max(0, Math.round(vv.offsetTop)))
    set('--vv-h', zoomed ? innerHeight : Math.round(vv.height))
    // The keyboard just came up (its own height went from nothing to
    // something): the focused field may be under it. Only then. --kb
    // follows the person's panning over the keyboard too (offsetTop), and
    // this ran on each of those changes: a field taller than what is
    // seen (a long note) was scrolled to its middle on every frame of a
    // swipe, and the page shook against the finger (Maintainer, 2026-12-06,
    // Safari, Notes). A field that tall is left to the browser, which
    // keeps its caret in sight itself; and so is one that keeps itself in
    // view (data-own-keyboard: the PDF editor's, whose line it shows).
    const was = up
    up = zoomed ? 0 : innerHeight - vv.height
    if (kb === last) return
    last = kb
    set('--kb', kb)
    const el = document.activeElement
    if (up > 80 && was <= 80 && el instanceof HTMLElement && el.matches('input, textarea, select, [contenteditable]') && !el.matches('[data-own-keyboard]')) {
      const r = el.getBoundingClientRect()
      if (r.height < vv.height && (r.bottom > vv.offsetTop + vv.height || r.top < vv.offsetTop)) el.scrollIntoView({ block: 'center' })
    }
  }
  vv.addEventListener('resize', update)
  vv.addEventListener('scroll', update)
}

// The open overlays that hold a history entry, oldest first. Each entry's
// state carries the overlay's number, so a back press can tell which are
// above the entry it lands on.
// close says false when the overlay stays open after all (a dialog asking
// whether to lose changes): it takes a new entry at once.
type Entry = { id: number; close: () => boolean | void }
const open: Entry[] = []
// (Loaded again, the page may stand on an entry of an overlay that is gone:
// a new one never takes its number, or Back would take it for that one.)
let seq: number = typeof history === 'undefined' ? 0 : history.state?.overlay ?? 0

// True while back is closing overlays: a close that goes to another
// address (a task's panel closing to the list) replaces the entry back
// landed on, rather than adding one after it (lib/router).
let closingFromBack = false

// True when the current entry belongs to an overlay that closed another
// way (its button, Escape, a pick). The entry is left in place rather
// than stepped back over at once: a step back is asynchronous, and one
// taken then could undo whatever came next (a dialog the closing menu
// opened, an address the person went to). The next back steps over it.
let staleTop = false

// Every page of the visit has its number in the history (at, lib/router),
// kept by the entries of the overlays over it; up counts those entries.
const pageAt = () => history.state?.at as number | undefined
export const up = (): number => history.state?.up ?? 0
const above = () => ({ ...history.state, up: up() + 1 })
// The page the left-behind entry is of.
let staleAt: number | undefined

// leaving: the page is being left by its own way back (leavePage), so its
// overlays end with it, unasked. stepping: this step of the history only
// passes over a left-behind entry; another follows, and no screen is to
// draw the address between (lib/router).
// uncovered: it reached an overlay, and the page under it stays.
let leaving = false
let stepping = false
let uncovered = false
export const isLeaving = () => leaving
export const isStepping = () => stepping
export const isUncovered = () => uncovered

/** Leaves the page by the history: past its overlays' entries, to the page
 * before it. */
export function leavePage() {
  leaving = true
  history.go(-1 - up())
}

function step() {
  stepping = true
  history.back()
}

if (typeof window !== 'undefined') {
  // Left for a page outside, and come back to as it stood.
  window.addEventListener('pageshow', () => { leaving = false })
  window.addEventListener('popstate', (e) => {
    // Only the browser's own back and forward (a script may dispatch its
    // own popstate after a pushState, as a test does to move the router).
    if (!e.isTrusted) return
    const at = (history.state?.overlay as number | undefined) ?? 0
    // Step past a closed sidebar before a close can navigate. A dirty
    // editor's Save must replace the editor's own address below that
    // sidebar, or Back would take the person straight back to editing.
    // Keep staleTop across a run of closed overlays. Only reaching a
    // live entry tells us whether this Back closed anything.
    stepping = uncovered = false
    if (at && !open.some((e) => e.id === at)) return step()
    const wasStale = staleTop
    staleTop = false
    if (leaving) {
      leaving = false
      while (open.length && open[open.length - 1].id > at) open.pop()
      return
    }
    // Close every overlay above the entry landed on, newest first.
    let closed = 0
    const kept: Entry[] = []
    closingFromBack = true
    try {
      while (open.length && open[open.length - 1].id > at) {
        const e = open.pop()!
        if (e.close() === false) kept.unshift(e)
        else closed++
      }
    } finally {
      closingFromBack = false
    }
    // An overlay that stayed open takes its entry back now, before
    // anything it opens to ask (whose own entry goes above it).
    for (const e of kept) {
      open.push(e)
      history.pushState({ ...above(), overlay: e.id }, '')
    }
    uncovered = closed + kept.length > 0
    if (kept.length) return
    // Stepping off a stale top entry closed nothing, so go on.
    if (wasStale && closed === 0 && pageAt() === staleAt) step()
  })
}

/**
 * How a navigation now takes its entry (lib/router): '' in the page's own,
 * as back is closing an overlay to go elsewhere; 'replaceState' in that of
 * an overlay (open or left behind), which gives way to the new page; or in
 * a new one.
 */
export function entryFor(): '' | 'replaceState' | 'pushState' {
  if (closingFromBack) return ''
  if (!history.state?.overlay) return 'pushState'
  staleTop = false
  return 'replaceState'
}

/**
 * useBackCloses gives an open overlay a history entry on a touch screen
 * (or a window as narrow as a phone): back calls close. When the overlay
 * closes another way, its entry stays and the next back steps over it.
 * close may say false to stay open (it is asking first): the overlay
 * then takes a new entry, so the next back reaches it again.
 * desktop: on a computer too, for what covers the window as a page does
 * (an open file, a document's editor).
 */
export function useBackCloses(isOpen: boolean, close: () => boolean | void, desktop = false) {
  const ref = useRef(close)
  ref.current = close
  const page = pageAt()
  useEffect(() => {
    if (!isOpen || (!desktop && !handheld())) return
    // Back left the page between its drawing and this: an entry here would
    // stand over another page, and take away the way forward.
    if (page !== pageAt()) return
    const entry: Entry = { id: ++seq, close: () => ref.current() }
    open.push(entry)
    // Reuse a closed entry between edits of the same document. Adding
    // an entry per save would eventually evict the previous page.
    if (desktop && staleTop) history.replaceState({ ...history.state, overlay: entry.id }, '')
    else history.pushState({ ...above(), overlay: entry.id }, '')
    staleTop = false
    return () => {
      const i = open.indexOf(entry)
      if (i < 0) return // closed by back: its entry is gone already
      open.splice(i, 1)
      if (history.state?.overlay === entry.id) {
        staleTop = true
        staleAt = pageAt()
      }
    }
  }, [isOpen, desktop])
}
