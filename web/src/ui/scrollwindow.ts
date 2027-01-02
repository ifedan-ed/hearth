// Windowing inside a scrolling box (the contacts list scrolls on its own,
// so opening a contact never moves it): only the rows in view, plus a few
// either side, are drawn. Every row has one height, so positions are
// arithmetic and nothing shifts.
import { useCallback, useLayoutEffect, useState, type RefObject } from 'react'

const OVERSCAN = 10

export function useScrollWindow(ref: RefObject<HTMLElement | null>, count: number, rowHeight: number) {
  const [view, setView] = useState({ top: 0, height: 900 })
  // The box may come later than the list's own screen (Talk's stands
  // behind a loading list), or be another one.
  const [el, setEl] = useState<HTMLElement | null>(null)
  useLayoutEffect(() => setEl(ref.current))
  useLayoutEffect(() => {
    if (!el) return
    let frame = 0
    const measure = () => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => setView((v) => (v.top === el.scrollTop && v.height === el.clientHeight ? v : { top: el.scrollTop, height: el.clientHeight })))
    }
    setView({ top: el.scrollTop, height: el.clientHeight || 900 })
    el.addEventListener('scroll', measure, { passive: true })
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => {
      el.removeEventListener('scroll', measure)
      ro.disconnect()
      cancelAnimationFrame(frame)
    }
  }, [el])
  const first = Math.max(0, Math.floor(view.top / rowHeight) - OVERSCAN)
  const last = Math.min(count, Math.ceil((view.top + view.height) / rowHeight) + OVERSCAN)
  const scrollTo = useCallback((i: number) => {
    const el = ref.current
    if (!el) return
    const top = i * rowHeight
    if (top < el.scrollTop) el.scrollTop = top
    else if (top + rowHeight > el.scrollTop + el.clientHeight) el.scrollTop = top + rowHeight - el.clientHeight
  }, [ref, rowHeight])
  return { start: first, end: Math.max(first, last), padTop: first * rowHeight, padBottom: Math.max(0, count - Math.max(first, last)) * rowHeight, scrollTo }
}
