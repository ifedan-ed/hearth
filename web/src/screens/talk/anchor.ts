// Keeping the reading place in a chat's messages (Talk.tsx Messages).
//
// The list scrolls from its foot (column-reverse), so at the foot the
// newest message stays in view as messages come, and an older page added
// above moves nothing. Away from the foot, though, the browser keeps the
// distance from the foot: a message arriving, a reaction, a picture or a
// thread chip growing anywhere below what is read pushed the words being
// read up (46 px a message, measured on live, 2026-12-03). And Chrome's own
// scroll anchoring corrects for the same change a second time in a
// reversed list (an older page jumped the view by 600 to 1,400 px), while
// Safari has none. So the browser's anchoring is off (talk.css,
// overflow-anchor: none) and this keeps the place itself, the same way in
// every engine:
//
// - after each scroll, the message lowest in view is the anchor, with its
//   distance from the list's top edge;
// - after anything changes the list's size (a render, a picture's box, a
//   font), before the frame is drawn (a layout effect and a
//   ResizeObserver, both run before paint), the anchor is put back at that
//   distance by moving scrollTop by what it moved;
// - at the foot nothing is done: the foot is the place kept there.
//
// Writing scrollTop only when something actually moved keeps iOS's
// momentum scrolling alone (any write stops a fling).
import { useEffect, useLayoutEffect, useRef, type DependencyList, type RefObject } from 'react'

// FOOT is how near the foot (in px) still counts as at the foot.
const FOOT = 2

type Anchor = { el: Element; top: number } | null

export function useReadingPlace(box: RefObject<HTMLElement | null>, inner: RefObject<HTMLElement | null>, deps: DependencyList) {
  const anchor = useRef<Anchor>(null)
  // restore puts the anchor back where it was seen, then takes a fresh one.
  const restore = useRef(() => {})
  useEffect(() => {
    const el = box.current
    const content = inner.current
    if (!el || !content) return
    // atFoot: scrollTop is 0 at the foot of a column-reverse list and
    // negative above it (every engine Hearth supports).
    const atFoot = () => el.scrollTop > -FOOT
    const take = () => {
      if (atFoot()) {
        anchor.current = null
        return
      }
      const r = el.getBoundingClientRect()
      // The lowest message whose top is above the list's bottom edge: what
      // is being read. The rows are in order, so a binary search finds it
      // in a few measurements however long the history (scrolling only
      // moves boxes, so these read a layout already made).
      const rows = content.querySelectorAll('[data-anchor]')
      let lo = 0
      let hi = rows.length - 1
      let found = -1
      while (lo <= hi) {
        const mid = (lo + hi) >> 1
        if (rows[mid].getBoundingClientRect().top < r.bottom) {
          found = mid
          lo = mid + 1
        } else hi = mid - 1
      }
      const t = found >= 0 ? rows[found].getBoundingClientRect() : null
      anchor.current = t && t.bottom > r.top ? { el: rows[found], top: t.top - r.top } : null
    }
    restore.current = () => {
      const a = anchor.current
      if (a && a.el.isConnected && !atFoot()) {
        const moved = a.el.getBoundingClientRect().top - el.getBoundingClientRect().top - a.top
        if (Math.abs(moved) >= 0.5) el.scrollTop += moved
      }
      take()
    }
    take()
    el.addEventListener('scroll', take, { passive: true })
    const ro = new ResizeObserver(() => restore.current())
    ro.observe(content)
    return () => {
      el.removeEventListener('scroll', take)
      ro.disconnect()
    }
  }, [box, inner])
  // A render that changed the rows (a message came, a reaction): put the
  // place back before the browser paints.
  useLayoutEffect(() => restore.current(), deps)
}
