// Where each page of a PDF sits in the reader's scrolling column, worked
// out in code rather than left to the browser's flow, so the reader can
// find the page at any height with a binary search (no layout read per
// scroll event), keep one's place exactly when sizes, the window or the
// zoom change, and know which pages to draw before anything is drawn.
//
// Pages may differ in size (a landscape plate in a portrait book, a
// rotated scan): each has its own size as shown (the page's rotation
// applied). All pages share one scale, fitted to the first page's width;
// a page wider than that is fitted to the column on its own.

// The zoom's range (the reader's buttons and a pinch). A zoom of 1 is
// the page at the column's reading width (fitScale: the window's width,
// at most 900 px).
export const MIN_ZOOM = 0.5
export const MAX_ZOOM = 4

// Zoom is what a person chose: a factor, or a fit that is worked out
// again whenever the window or the page changes (the whole width of the
// window, or the whole page in view). It is kept per file with one's
// place (PdfPosition.zoom).
export type Zoom = number | 'width' | 'page'

// ZOOMS are the zoom menu's factors; STEPS the zoom in and out buttons'
// and keys' stops.
export const ZOOMS = [0.5, 0.75, 1, 1.25, 1.5, 2, 3, 4]
const STEPS = [0.5, 0.75, 1, 1.25, 1.5, 1.75, 2, 2.5, 3, 3.5, 4]

// stepZoom is the next stop above (dir 1) or below (-1) the factor z
// shown now, within the range.
export function stepZoom(z: number, dir: 1 | -1): number {
  const next = dir > 0 ? STEPS.find((s) => s > z + 0.01) : [...STEPS].reverse().find((s) => s < z - 0.01)
  return next ?? (dir > 0 ? MAX_ZOOM : MIN_ZOOM)
}

// clampZoom keeps a factor in the range, to two decimals.
export const clampZoom = (z: number) => Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, Math.round(z * 100) / 100))

// asZoom reads a kept zoom (a place's zoom field), or null when there is
// none or it is not one.
export function asZoom(v: unknown): Zoom | null {
  if (v === 'width' || v === 'page') return v
  return typeof v === 'number' && Number.isFinite(v) ? clampZoom(v) : null
}

// Fits are the factors of the two fits for a column room x high CSS
// pixels whose first page is size s: the page as wide as the column, and
// the whole page in view (never wider than the column).
export type Fits = { width: number; page: number }
export function fits(s: Size | undefined, room: number, high: number, pad = PAD): Fits {
  const inner = room - 2 * pad
  if (!s || inner <= 0) return { width: 1, page: 1 }
  const reading = Math.min(Math.max(inner, 120), 900)
  const width = inner / reading
  const tall = (s.h * reading) / Math.max(s.w, 1)
  const page = Math.min(width, (high - 2 * pad) / Math.max(tall, 1))
  return { width: clampZoom(width), page: clampZoom(page) }
}

// resolveZoom is the factor a choice comes to with these fits.
export const resolveZoom = (z: Zoom, f: Fits) => clampZoom(z === 'width' ? f.width : z === 'page' ? f.page : z)

// Size is a page's width and height in PDF points at scale 1, as shown.
export type Size = { w: number; h: number }

// GAP is the space between pages and PAD the space around them (the
// phone's are smaller), in CSS pixels.
export const GAP = 16
export const PAD = 12
export const PHONE_GAP = 10
export const PHONE_PAD = 8
// FOOT is the room under the last page (the read-aloud player floats
// there).
export const FOOT = 96

// Layout is every page's box in the column, in CSS pixels.
export type Layout = {
  // left, top, width and height of page i (0-based), and the scale it is
  // shown at (CSS pixels per PDF point).
  left: Float64Array
  top: Float64Array
  width: Float64Array
  height: Float64Array
  scale: Float64Array
  // The column's whole size.
  total: number
  span: number
}

// fitScale is the scale that fits a page of width w to a column of room
// CSS pixels (at most 900 wide: lines longer than that are hard to read),
// times the zoom.
export function fitScale(room: number, w: number, zoom: number): number {
  const fit = Math.min(Math.max(room, 120), 900) / Math.max(w, 1)
  return Math.max(0.1, fit * zoom)
}

// layout places pages of the given sizes in a column room CSS pixels wide.
export function layout(sizes: Size[], room: number, zoom: number, gap = GAP, pad = PAD): Layout {
  const n = sizes.length
  const out: Layout = {
    left: new Float64Array(n), top: new Float64Array(n), width: new Float64Array(n),
    height: new Float64Array(n), scale: new Float64Array(n), total: 0, span: 0,
  }
  if (!n) return out
  const inner = room - 2 * pad
  const base = fitScale(inner, sizes[0].w, zoom)
  let y = pad
  let widest = 0
  for (let i = 0; i < n; i++) {
    const s = sizes[i]
    // A page wider than the first is fitted on its own, so a landscape
    // plate is as wide as the book's pages, not wider.
    const scale = s.w > sizes[0].w ? fitScale(inner, s.w, zoom) : base
    const w = s.w * scale
    const h = s.h * scale
    out.scale[i] = scale
    out.width[i] = w
    out.height[i] = h
    out.top[i] = y
    y += h + gap
    widest = Math.max(widest, w)
  }
  out.total = y - gap + FOOT
  out.span = Math.max(room, widest + 2 * pad)
  for (let i = 0; i < n; i++) out.left[i] = (out.span - out.width[i]) / 2
  return out
}

// pageAt is the page (0-based) at height y in the column: the last page
// whose top is at or above y.
export function pageAt(l: Layout, y: number): number {
  let lo = 0
  let hi = l.top.length - 1
  if (hi < 0) return 0
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1
    if (l.top[mid] <= y) lo = mid
    else hi = mid - 1
  }
  return lo
}

// A Spot is a point in the column given by its page: how far down and
// across that page (fractions, which survive any change of scale).
export type Spot = { page: number; y: number; x: number }

// spotAt is the spot at a point of the column (CSS pixels).
export function spotAt(l: Layout, x: number, y: number): Spot {
  const i = pageAt(l, y)
  return {
    page: i,
    y: l.height[i] ? Math.min(1, Math.max(0, (y - l.top[i]) / l.height[i])) : 0,
    x: l.width[i] ? (x - l.left[i]) / l.width[i] : 0.5,
  }
}

// pointOf is where a spot is in the column (CSS pixels).
export function pointOf(l: Layout, s: Spot): { x: number; y: number } {
  const i = Math.min(Math.max(0, s.page), l.top.length - 1)
  return { x: l.left[i] + s.x * l.width[i], y: l.top[i] + s.y * l.height[i] }
}

// near are the pages to have drawn, nearest first: those on screen (from
// top to bottom, the one at the middle first), then up to `ahead` screen
// heights beyond in both directions, the way one is scrolling first.
export function near(l: Layout, top: number, height: number, ahead: number, down = true): number[] {
  if (!l.top.length) return []
  const first = pageAt(l, top)
  const last = pageAt(l, top + height)
  const mid = pageAt(l, top + height / 2)
  const out: number[] = [mid]
  for (let d = 1; mid - d >= first || mid + d <= last; d++) {
    if (mid + d <= last) out.push(mid + d)
    if (mid - d >= first) out.push(mid - d)
  }
  const after = pageAt(l, top + height + ahead * height)
  const before = pageAt(l, Math.max(0, top - ahead * height))
  const forth: number[] = []
  const back: number[] = []
  for (let i = last + 1; i <= after; i++) forth.push(i)
  for (let i = first - 1; i >= before; i--) back.push(i)
  // Interleave, the way one is going first.
  const [a, b] = down ? [forth, back] : [back, forth]
  for (let i = 0; i < Math.max(a.length, b.length); i++) {
    if (i < a.length) out.push(a[i])
    if (i < b.length) out.push(b[i])
  }
  return out
}

// keepCount is how many drawn pages to keep: as many as fit in budget
// pixels at this size, between 3 and 12 (at a high zoom a page is many
// times larger, and twelve of them were gigabytes).
export function keepCount(pixelsPerPage: number, budget: number): number {
  return Math.max(3, Math.min(12, Math.floor(budget / Math.max(1, pixelsPerPage))))
}
