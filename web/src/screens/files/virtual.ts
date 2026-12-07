// Windowing for long folders: only the rows near the screen are drawn, so
// a folder of thousands of files scrolls as smoothly as one of ten. The
// page itself scrolls (no inner scroll box), and every row has one fixed
// height, so positions are arithmetic and nothing shifts while loading.
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react'

// OVERSCAN rows are drawn above and below the screen, so a fast scroll
// does not show blank space.
const OVERSCAN = 8

// windowFor works out which of count rows of height h (in lines of
// perLine items) to draw for a viewport.
export function windowFor(count: number, h: number, perLine: number, listTop: number, viewTop: number, viewHeight: number) {
  const lines = Math.ceil(count / perLine)
  const first = Math.max(0, Math.floor((viewTop - listTop) / h) - OVERSCAN)
  const last = Math.min(lines, Math.ceil((viewTop + viewHeight - listTop) / h) + OVERSCAN)
  return { start: Math.min(count, first * perLine), end: Math.min(count, Math.max(first, last) * perLine), padTop: first * h, padBottom: Math.max(0, lines - Math.max(first, last)) * h }
}

// useWindow gives the range to draw for a list whose element is ref.
// perLine is 1 for a list; for a grid, how many cards fit across.
export function useWindow(ref: RefObject<HTMLElement | null>, count: number, rowHeight: number, perLine = 1) {
  const [view, setView] = useState({ top: 0, height: typeof window === 'undefined' ? 800 : innerHeight, listTop: 0 })
  const frame = useRef(0)
  const measure = useCallback(() => {
    cancelAnimationFrame(frame.current)
    frame.current = requestAnimationFrame(() => {
      const el = ref.current
      if (!el) return
      const listTop = el.getBoundingClientRect().top + scrollY
      setView((v) => (v.top === scrollY && v.height === innerHeight && v.listTop === listTop ? v : { top: scrollY, height: innerHeight, listTop }))
    })
  }, [ref])
  useLayoutEffect(measure, [measure, count, rowHeight, perLine])
  useEffect(() => {
    addEventListener('scroll', measure, { passive: true })
    addEventListener('resize', measure)
    return () => {
      removeEventListener('scroll', measure)
      removeEventListener('resize', measure)
      cancelAnimationFrame(frame.current)
    }
  }, [measure])
  const w = windowFor(count, rowHeight, perLine, view.listTop, view.top, view.height)
  // scrollTo brings item i into view (keyboard moves to rows not drawn).
  const scrollTo = useCallback((i: number) => {
    const el = ref.current
    if (!el) return
    const top = el.getBoundingClientRect().top + scrollY + Math.floor(i / perLine) * rowHeight
    // The header and the sticky Files row cover the top 100px.
    if (top < scrollY + 100) scrollTo0(top - 100)
    else if (top + rowHeight > scrollY + innerHeight) scrollTo0(top + rowHeight - innerHeight + 8)
  }, [ref, rowHeight, perLine])
  // topOf is where item i's row starts on the page, drawn or not (the
  // place a list is put back at, place.ts).
  const topOf = useCallback((i: number) => {
    const el = ref.current
    return el ? el.getBoundingClientRect().top + scrollY + Math.floor(i / perLine) * rowHeight : null
  }, [ref, rowHeight, perLine])
  return { ...w, scrollTo, topOf }
}

function scrollTo0(y: number) {
  window.scrollTo({ top: Math.max(0, y) })
}

// useWidth tracks an element's width (for how many grid cards fit).
// active is whether the element is on the page: it is measured again when
// it appears (the grid is not there while the list view shows).
export function useWidth(ref: RefObject<HTMLElement | null>, active = true): number {
  const [w, setW] = useState(0)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    setW(el.clientWidth)
    const ro = new ResizeObserver(() => setW(el.clientWidth))
    ro.observe(el)
    return () => ro.disconnect()
  }, [ref, active])
  return w
}
