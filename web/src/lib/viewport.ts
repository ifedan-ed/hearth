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
  let lastSeen = ''
  const update = () => {
    const kb = keyboardInset(innerHeight, vv)
    // --vv-top and --vv-h: where what is seen begins (how far the browser
    // has panned the page up over the keyboard) and how tall it is, above
    // Safari's toolbar, the keyboard and all. A fixed layer that must fill
    // exactly what is seen (Office's editor on a phone) uses them. While
    // pinch-zoomed they stay the whole window, as --kb stays 0.
    const zoomed = vv.scale > 1.01
    const top = zoomed ? 0 : Math.max(0, Math.round(vv.offsetTop))
    const seen = `${top}/${zoomed ? innerHeight : Math.round(vv.height)}`
    if (seen !== lastSeen) {
      lastSeen = seen
      document.documentElement.style.setProperty('--vv-top', `${top}px`)
      document.documentElement.style.setProperty('--vv-h', `${zoomed ? innerHeight : Math.round(vv.height)}px`)
    }
    if (kb === last) return
    last = kb
    document.documentElement.style.setProperty('--kb', `${kb}px`)
    // The keyboard just came up: the focused field may be under it. (Not
    // a field that keeps itself in view, data-own-keyboard: the PDF
    // editor's, unseen, whose line the editor shows itself.)
    const el = document.activeElement
    if (kb > 0 && el instanceof HTMLElement && el.matches('input, textarea, select, [contenteditable]') && !el.matches('[data-own-keyboard]')) {
      const r = el.getBoundingClientRect()
      if (r.bottom > vv.offsetTop + vv.height || r.top < vv.offsetTop) el.scrollIntoView({ block: 'center' })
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
let seq = 0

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

if (typeof window !== 'undefined') {
  window.addEventListener('popstate', (e) => {
    // Only the browser's own back and forward (a script may dispatch its
    // own popstate after a pushState, as a test does to move the router).
    if (!e.isTrusted) return
    console.log('DBG popstate', JSON.stringify(history.state), 'stale', staleTop, 'open', open.map((x) => x.id).join(','))
    const wasStale = staleTop
    staleTop = false
    const at = (history.state?.overlay as number | undefined) ?? 0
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
      history.pushState({ ...history.state, overlay: e.id }, '')
    }
    if (kept.length) return
    // Landed on an entry an overlay left behind, or back left one and
    // closed nothing: step on, so back never seems to do nothing.
    if ((at > 0 && !open.some((e) => e.id === at)) || (wasStale && closed === 0)) history.back()
  })
}

/**
 * Whether a navigation now should replace the current entry (lib/router):
 * it belongs to an overlay (open or left behind), or back is closing one.
 * Called as the navigation happens, so the entry it replaces is no longer
 * a left-behind one.
 */
export function replaceOnNavigate(): boolean {
  const replace = closingFromBack || (typeof history !== 'undefined' && !!history.state?.overlay)
  staleTop = false
  return replace
}

/**
 * useBackCloses gives an open overlay a history entry on a touch screen
 * (or a window as narrow as a phone): back calls close. When the overlay
 * closes another way, its entry stays and the next back steps over it.
 * close may say false to stay open (it is asking first): the overlay
 * then takes a new entry, so the next back reaches it again.
 */
export function useBackCloses(isOpen: boolean, close: () => boolean | void) {
  const ref = useRef(close)
  ref.current = close
  useEffect(() => {
    if (!isOpen || !handheld()) return
    const entry: Entry = { id: ++seq, close: () => ref.current() }
    open.push(entry)
    history.pushState({ ...history.state, overlay: entry.id }, '')
    staleTop = false
    return () => {
      const i = open.indexOf(entry)
      if (i < 0) return // closed by back: its entry is gone already
      open.splice(i, 1)
      if (history.state?.overlay === entry.id) staleTop = true
    }
  }, [isOpen])
}
