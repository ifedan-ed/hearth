// Where a Files list was left, so coming back to it lands where the person
// was rather than at the top: Back (the browser's or a phone's gesture),
// a viewer's close, or an editor's back arrow (navigate's `back`). A
// fresh visit (the navigation, a link) starts at the top as always.
//
// Kept per list for this tab's session (sessionStorage), never on the
// server. A list is a folder ("files:" + its path) or a view's address
// (Recent, Favourites, a Shared tab).
//
// What is kept: the page's scroll, and, when an item was opened from the
// list, that item and where on the screen its row was. Coming back to the
// same rows (the signature of their ids, order and layout matches) puts
// the page back exactly; rows that changed meanwhile (an upload, a
// rename, another sort or width) put the opened item where its row was
// on the screen instead, so it is in view either way.
import { useCallback, useEffect, useRef } from 'react'
import { arrival } from '../../lib/router'

export type Place = {
  /** The page's scroll. */
  y: number
  /** The rows' signature (signature below). */
  sig: string
  /** The item opened from the list, and its row's top on the screen. */
  id?: number
  top?: number
  /** Only holds the rows still under other rows than these (the version
   *  it was taken on): takes no focus. */
  still?: { on: unknown }
}

const PREFIX = 'hearth-files-place:'
// LAST is the list a file was last opened from: an editor's back arrow
// (a new address, not a Back) restores only that list, so a folder
// visited long ago and reached by an arrow from elsewhere starts at the top.
const LAST = 'hearth-files-place-last'

function read(list: string): Place | null {
  try {
    const v = sessionStorage.getItem(PREFIX + list)
    return v ? (JSON.parse(v) as Place) : null
  } catch {
    return null
  }
}

function write(list: string, p: Place, left: boolean) {
  try {
    sessionStorage.setItem(PREFIX + list, JSON.stringify(p))
    if (left) sessionStorage.setItem(LAST, list)
  } catch {
    /* storage full or off: the list starts at the top, as before */
  }
}

// signature names the rows as drawn: their ids in order and the layout
// (a view and how many cards fit across), FNV-1a over them. Equal
// signatures mean the same rows at the same places.
export function signature(ids: readonly number[], layout = ''): string {
  let h = 0x811c9dc5
  const mix = (n: number) => {
    h ^= n
    h = Math.imul(h, 0x01000193) >>> 0
  }
  for (const id of ids) {
    mix(id & 0xffff)
    mix(id >>> 16)
  }
  for (let i = 0; i < layout.length; i++) mix(layout.charCodeAt(i))
  return `${ids.length}.${h.toString(36)}`
}

// returning is the place to restore for list now, or null: only on a
// Back or Forward, or an editor's back arrow to the list it was opened from.
export function returning(list: string): Place | null {
  const how = arrival()
  if (how === 'push') return null
  if (how === 'return') {
    try {
      if (sessionStorage.getItem(LAST) !== list) return null
    } catch {
      return null
    }
  }
  return read(list)
}

// restoreTo works out the scroll for a place over the rows now: the same
// rows, the same scroll; changed rows, the opened item's row where it was
// on the screen (at: its row's top on the page, null when it is gone).
export function restoreTo(p: Place, sig: string, at: number | null): number {
  if (sig !== p.sig && at !== null && p.top !== undefined) return Math.max(0, at - p.top)
  return p.y
}

export type PlaceOptions = {
  /** The list's name ("files:/Documents", or the view's address). */
  list: string
  /** The rows' signature now. */
  sig: string
  /** Whether the rows are drawn (the listing is in). */
  ready: boolean
  /** Changes whenever the rows do (a reload): a place waiting for its
   *  rows is tried again then. */
  version: unknown
  /** The top of item id's row on the page, or null when it is not in the
   *  list. Default: its element marked data-place. */
  locate?: (id: number) => number | null
  /** Gives item id's row the focus, bringing it into view if it is not. */
  focus?: (id: number) => void
}

const rowOf = (id: number) => [...document.querySelectorAll<HTMLElement>(`[data-place="${id}"]`)].find((r) => r.getClientRects().length > 0) ?? null

function locateRow(id: number): number | null {
  const el = rowOf(id)
  return el ? el.getBoundingClientRect().top + scrollY : null
}

// focusRow focuses a row (or, when the row itself takes no focus, its
// first button or link) without scrolling, then brings it into view if
// it is not.
function focusRow(id: number) {
  const el = rowOf(id)
  if (!el) return
  const target = el.tabIndex >= 0 ? el : el.querySelector<HTMLElement>('button, a[href]')
  target?.focus({ preventScroll: true })
  const r = el.getBoundingClientRect()
  if (r.top < 0 || r.bottom > innerHeight) el.scrollIntoView({ block: 'nearest' })
}

// usePlace keeps a list's place as the person scrolls and restores it
// when they come back. leave(id) is called as an item opens from the
// list; again(id) after an overlay over the list closes on item id (the
// list stayed mounted: no Back is involved).
export function usePlace({ list, sig, ready, version, locate = locateRow, focus = focusRow }: PlaceOptions) {
  // The place waiting for its rows, decided as the list is reached.
  const pending = useRef<Place | null>(null)
  // The address the list is shown under: the scroll is kept only while
  // it is still the address (a navigation's scroll to the top, which
  // comes after the address changed, is not this list's).
  const shownAt = useRef('')
  const live = useRef({ sig, ready, version, locate, focus })
  live.current = { sig, ready, version, locate, focus }

  useEffect(() => {
    pending.current = returning(list)
    shownAt.current = location.pathname
    // The place is put back here. The browser would do it too, a moment
    // later and from what it last noted, which a press right after a
    // scroll is ahead of. It is set for this entry of the history alone.
    history.scrollRestoration = 'manual'
    return () => { history.scrollRestoration = 'auto' }
  }, [list])

  // The scroll, kept a moment after it settles (one write per pause, not
  // per frame).
  useEffect(() => {
    let t: ReturnType<typeof setTimeout> | undefined
    const kept = () => {
      clearTimeout(t)
      t = setTimeout(() => {
        // Not while a place waits to be restored: the page is still at
        // the top it started from.
        if (location.pathname !== shownAt.current || !live.current.ready || pending.current) return
        write(list, { y: scrollY, sig: live.current.sig }, false)
      }, 150)
    }
    addEventListener('scroll', kept, { passive: true })
    return () => {
      removeEventListener('scroll', kept)
      clearTimeout(t)
    }
  }, [list])

  const apply = useCallback((p: Place) => {
    const { sig: now, locate: loc, focus: foc } = live.current
    const at = p.id !== undefined ? loc(p.id) : null
    window.scrollTo({ top: restoreTo(p, now, at), behavior: 'instant' })
    if (at !== null && !p.still) foc(p.id!)
  }, [])

  useEffect(() => {
    const p = pending.current
    // This may be the effect of the rows still was called on, run late.
    if (!ready || !p || (p.still && p.still.on === version)) return
    pending.current = null
    apply(p)
  }, [ready, version, apply])

  // leave keeps the place with the item opened (and where its row is).
  // Only while the list's address is still the one shown: called again
  // after a link already moved on, the page is at the top it was sent to.
  const leave = useCallback((id: number) => {
    if (location.pathname !== shownAt.current) return
    const at = live.current.locate(id)
    write(list, { y: scrollY, sig: live.current.sig, id, top: at === null ? undefined : at - scrollY }, true)
  }, [list])

  // again restores the place kept by leave once the rows are next drawn
  // (with version), on item id: the one the overlay ended on. When that
  // is another item (a viewer's Next), or the file was opened by its
  // address rather than from the list, the page stays where it is and
  // the item is brought into view.
  const again = useCallback((id: number) => {
    const p = read(list)
    pending.current = p?.id === id ? p : { y: scrollY, sig: live.current.sig, id }
  }, [list])

  // still is called just before other rows take the place of the ones on
  // screen, and holds the page where it is: the row that top gives stays
  // where it stands. Rows just drawn may not have their place yet (the
  // effect above runs after they are painted): they get it first.
  const still = useCallback((top: () => number | undefined) => {
    const p = pending.current
    if (p) {
      if (!live.current.ready) return
      pending.current = null
      apply(p)
    }
    const id = top()
    const at = id === undefined ? null : live.current.locate(id)
    if (at !== null) pending.current = { y: scrollY, sig: live.current.sig, id, top: at - scrollY, still: { on: live.current.version } }
  }, [apply])

  return { leave, again, still }
}
