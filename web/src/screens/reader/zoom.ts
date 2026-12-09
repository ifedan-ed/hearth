// The PDF reader's zoom gestures (Pdf.tsx): a pinch of two fingers, a
// trackpad's pinch (Ctrl+wheel in Chromium and Firefox, gesture events in
// Safari on a Mac), Ctrl or Cmd with the mouse wheel, and a double tap.
//
// While a gesture goes on, nothing is laid out or drawn: the pages'
// column is scaled and moved by one CSS transform, so the point under the
// fingers (or the cursor) stays under them and the fingers can pan as
// they pinch. When it ends, the view is told the new zoom and which point
// of the pages goes where on screen; it lays the pages out at that zoom
// (keeping the point there), takes the transform away in the same frame,
// and draws the pages again, sharp, at the new scale.
//
// It works the same in a browser and in the native apps' web views
// (Android's WebView, iOS's WKWebView): only touch, wheel and gesture
// events, the page's own pinch kept off over the pages by touch-action
// (reader.css) and by refusing Safari's gesture events there.
import type { Box } from './order'

// Pt is a point in the scroller's own box (CSS pixels from its top left
// corner, as seen).
export type Pt = { x: number; y: number }

// A Jump is where a zoom goes: the new zoom (a factor, or fit width) and
// the point of the pages at from that is to end up at to.
export type Jump<Z> = { z: Z; from: Pt; to: Pt }

export type Target<Z> = {
  // shown is the factor the pages are shown at now.
  shown: () => number
  // range is the factors a gesture may reach.
  range: () => [number, number]
  // scroll is the scroller's scroll offsets as last seen (no layout read).
  scroll: () => { left: number; top: number }
  // commit sets the new zoom, keeping from at to. The view takes the
  // column's transform away when it has laid the pages out again.
  commit: (j: Jump<Z | number>) => void
  // tap2 is what a double tap at p zooms to, or null for nothing.
  tap2: (p: Pt) => Jump<Z> | null
  // factor is what a jump's zoom comes to as a factor (a fit's).
  factor: (z: Z | number) => number
  // on, when given, says whether gestures zoom now (the PDF workspace's
  // drawing modes keep two fingers for themselves); a gesture under way
  // goes on to its end.
  on?: () => boolean
}

// How near and quick two taps are to be one double tap, and how far a
// finger may move in a tap.
const TAP_GAP = 300
const TAP_NEAR = 30
const TAP_STILL = 10
// How long a wheel's pinch may pause before it ends, and a double tap's
// zoom takes.
const WHEEL_END = 150
const GLIDE = 180

// attachZoom listens on the scroller; column() is the pages' column the
// transform goes on (or several layers laid over each other from the
// scroller's top left corner, as the PDF workspace's pages and the
// editor's layers over them, screens/pdf/pinch.ts, which all move as
// one). It returns the function that stops it.
export function attachZoom<Z>(sc: HTMLElement, column: () => HTMLElement | HTMLElement[] | null, t: Target<Z>): () => void {
  const columns = () => {
    const c = column()
    return c === null ? [] : Array.isArray(c) ? c : [c]
  }
  // What is going on: nothing, a wheel's pinch, two fingers, Safari's
  // trackpad gesture, or a double tap's glide.
  let mode: '' | 'wheel' | 'touch' | 'gesture' | 'glide' = ''
  let k = 1
  let from: Pt = { x: 0, y: 0 }
  let to: Pt = { x: 0, y: 0 }
  let d0 = 0
  let wheelEnd = 0
  let glide = 0
  // A tap under way (where and when it began, and whether it moved), and
  // the last tap that ended.
  let tap: (Pt & { t: number }) | null = null
  let lastTap: (Pt & { t: number }) | null = null

  const clampK = (v: number) => {
    const [lo, hi] = t.range()
    const s = t.shown()
    return Math.min(hi / s, Math.max(lo / s, v))
  }
  const local = (cx: number, cy: number): Pt => {
    const r = sc.getBoundingClientRect()
    return { x: cx - r.left, y: cy - r.top }
  }
  // show scales the column by k around from (in the pages' own pixels)
  // and moves that point to to.
  const show = () => {
    const s = t.scroll()
    for (const col of columns()) {
      col.style.transformOrigin = `${s.left + from.x}px ${s.top + from.y}px`
      col.style.transform = `translate(${to.x - from.x}px, ${to.y - from.y}px) scale(${k})`
    }
  }
  const clear = () => {
    for (const col of columns()) col.style.transform = ''
  }
  // end ends a gesture: the new factor is set, or the column is put back
  // when it comes to the same.
  const end = (z?: Z) => {
    clearTimeout(wheelEnd)
    mode = ''
    const s = t.shown()
    const next = z ?? Math.round(s * k * 100) / 100
    if (Math.abs(t.factor(next) - s) < 0.005) clear()
    else t.commit({ z: next, from, to })
    k = 1
  }

  const off = () => t.on !== undefined && !t.on()

  const wheel = (e: WheelEvent) => {
    if ((!e.ctrlKey && !e.metaKey) || (mode === '' && off())) return
    e.preventDefault()
    if (mode !== '' && mode !== 'wheel') return
    if (mode === '') {
      mode = 'wheel'
      from = to = local(e.clientX, e.clientY)
      k = 1
    }
    // A trackpad's pinch sends small steps in pixels; a mouse wheel's
    // notch is about 100 px (or 3 lines): a notch is about a quarter.
    const px = e.deltaMode === 1 ? e.deltaY * 33 : e.deltaMode === 2 ? e.deltaY * 800 : e.deltaY
    k = clampK(k * Math.exp(-Math.max(-50, Math.min(50, px)) / 200))
    show()
    clearTimeout(wheelEnd)
    wheelEnd = window.setTimeout(() => end(), WHEEL_END)
  }

  const dist = (l: TouchList) => Math.hypot(l[0].clientX - l[1].clientX, l[0].clientY - l[1].clientY)
  const mid = (l: TouchList) => local((l[0].clientX + l[1].clientX) / 2, (l[0].clientY + l[1].clientY) / 2)
  const tstart = (e: TouchEvent) => {
    if (e.touches.length === 2 && !off()) {
      // Two fingers: a pinch (whatever went on before, even a glide).
      cancelAnimationFrame(glide)
      mode = 'touch'
      d0 = dist(e.touches) || 1
      from = to = mid(e.touches)
      k = 1
      tap = lastTap = null
      return
    }
    if (e.touches.length === 1 && mode === '') {
      const p = local(e.touches[0].clientX, e.touches[0].clientY)
      tap = { ...p, t: e.timeStamp }
    } else tap = null
  }
  const tmove = (e: TouchEvent) => {
    if (mode === 'touch' && e.touches.length === 2) {
      if (e.cancelable) e.preventDefault()
      k = clampK(dist(e.touches) / d0)
      to = mid(e.touches)
      show()
      return
    }
    if (tap && e.touches.length === 1) {
      const p = local(e.touches[0].clientX, e.touches[0].clientY)
      if (Math.hypot(p.x - tap.x, p.y - tap.y) > TAP_STILL) tap = null
    }
  }
  const tend = (e: TouchEvent) => {
    if (mode === 'touch') {
      // One finger lifted ends the pinch; the other then only pans.
      if (e.touches.length < 2) end()
      return
    }
    const done = tap
    tap = null
    // A tap on a link is the link's (pdflinks.ts): never half of a double
    // tap, so following links in a row never zooms.
    if ((e.target as Element | null)?.closest?.('.rpdf-links a')) {
      lastTap = null
      return
    }
    if (!done || e.touches.length || e.timeStamp - done.t > TAP_GAP || mode !== '') return
    const prev = lastTap
    lastTap = { ...done, t: e.timeStamp }
    if (!prev || e.timeStamp - prev.t > TAP_GAP || Math.hypot(done.x - prev.x, done.y - prev.y) > TAP_NEAR) return
    lastTap = null
    const j = t.tap2(done)
    if (!j) return
    // A double tap is the zoom's, not a second click on the page.
    if (e.cancelable) e.preventDefault()
    glideTo(j)
  }
  const tcancel = () => {
    tap = null
    if (mode === 'touch') end()
  }

  // glideTo goes to a double tap's zoom in a short glide of the same
  // transform, then sets it.
  const glideTo = (j: Jump<Z>) => {
    mode = 'glide'
    from = j.from
    const kEnd = t.factor(j.z) / t.shown()
    const t0 = performance.now()
    const step = (now: number) => {
      if (mode !== 'glide') return
      const f = Math.min(1, (now - t0) / GLIDE)
      // Eased out: quick at first, settling into place.
      const e = 1 - (1 - f) ** 3
      k = 1 + (kEnd - 1) * e
      to = { x: j.from.x + (j.to.x - j.from.x) * e, y: j.from.y + (j.to.y - j.from.y) * e }
      show()
      if (f < 1) glide = requestAnimationFrame(step)
      else {
        to = j.to
        end(j.z)
      }
    }
    glide = requestAnimationFrame(step)
  }

  // Safari: its own pinch would zoom the whole page, so its gesture
  // events are always refused over the pages. On a Mac they are the
  // trackpad's pinch (no touches), and zoom the pages here; on iOS the
  // touches already do.
  type Gesture = Event & { scale: number; clientX: number; clientY: number }
  const gstart = (e: Event) => {
    e.preventDefault()
    if (mode !== '' || off()) return
    const g = e as Gesture
    mode = 'gesture'
    from = to = local(g.clientX, g.clientY)
    k = 1
  }
  const gchange = (e: Event) => {
    e.preventDefault()
    if (mode !== 'gesture') return
    k = clampK((e as Gesture).scale)
    show()
  }
  const gend = (e: Event) => {
    e.preventDefault()
    if (mode === 'gesture') end()
  }

  sc.addEventListener('wheel', wheel, { passive: false })
  sc.addEventListener('touchstart', tstart, { passive: true })
  sc.addEventListener('touchmove', tmove, { passive: false })
  sc.addEventListener('touchend', tend, { passive: false })
  sc.addEventListener('touchcancel', tcancel)
  sc.addEventListener('gesturestart', gstart)
  sc.addEventListener('gesturechange', gchange)
  sc.addEventListener('gestureend', gend)
  return () => {
    clearTimeout(wheelEnd)
    cancelAnimationFrame(glide)
    sc.removeEventListener('wheel', wheel)
    sc.removeEventListener('touchstart', tstart)
    sc.removeEventListener('touchmove', tmove)
    sc.removeEventListener('touchend', tend)
    sc.removeEventListener('touchcancel', tcancel)
    sc.removeEventListener('gesturestart', gstart)
    sc.removeEventListener('gesturechange', gchange)
    sc.removeEventListener('gestureend', gend)
  }
}

// columnAt is the text column at (x, y) on a page, as [left, right]
// fractions of the page's width, from the page's text boxes (fractions
// too), or null when there is no text there. It looks at the lines near
// that height (a heading across the page elsewhere does not join two
// columns), and counts how many lines cover each sliver of the width: a
// gutter is where almost none do. A narrow gap between words is bridged.
export function columnAt(boxes: Box[], x: number, y: number): [number, number] | null {
  const BINS = 200
  const near = boxes.filter((b) => b.y1 > y - 0.15 && b.y0 < y + 0.15 && b.x1 > b.x0)
  if (near.length < 2) return null
  const cover = new Float64Array(BINS)
  const bin = (v: number) => Math.max(0, Math.min(BINS - 1, Math.floor(v * BINS)))
  for (const b of near) for (let i = bin(b.x0); i <= bin(b.x1); i++) cover[i]++
  let peak = 0
  for (const c of cover) peak = Math.max(peak, c)
  const on = (i: number) => i >= 0 && i < BINS && cover[i] > peak * 0.15
  // The tap may fall between words or just off a line's end.
  let at = bin(x)
  if (!on(at)) {
    let found = -1
    for (let d = 1; d <= 10 && found < 0; d++) found = on(at - d) ? at - d : on(at + d) ? at + d : -1
    if (found < 0) return null
    at = found
  }
  // Spread out from there, across gaps of at most two slivers (1 %).
  const spread = (i: number, dir: 1 | -1) => {
    let last = i
    for (let j = i + dir, gap = 0; j >= 0 && j < BINS; j += dir) {
      if (on(j)) {
        last = j
        gap = 0
      } else if (++gap > 2) break
    }
    return last
  }
  return [spread(at, -1) / BINS, (spread(at, 1) + 1) / BINS]
}
