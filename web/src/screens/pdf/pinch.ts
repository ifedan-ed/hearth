// The PDF workspace's pinch zoom on touch screens: two fingers zoom the
// pages, not the page around them.
//
// The browser's own pinch zooms the whole screen (Hearth's header, the
// tools, the bar on the keyboard) and cannot go below the screen's own
// scale, so a view zoomed in by pdf.js (the Edit mode zooms in on small
// text as a block opens, TextLayer zoomTo; the zoom tools) could not be
// pinched back out: on an iPhone, editing a paragraph wider than the
// screen left it running off the right edge with no way to see it all
// (Maintainer, 2026-12-06: "zooming and pinching no longer works"). Here the
// pinch is pdf.js's zoom, as the reader's (reader/zoom.ts, whose gesture
// code this shares): while the fingers move, the pages and the layers
// over them are scaled by one CSS transform, the point under the fingers
// kept under them and panned with them; when they lift, pdf.js is set to
// the new scale, the scroll put so that point is where the fingers left
// it, and the pages are drawn again, sharp. The browser's pinch is off
// over the pages for this (pdf.css, touch-action; Safari's gesture events
// refused in zoom.ts).
import type { PDFViewer } from 'pdfjs-dist/web/pdf_viewer.mjs'
import { attachZoom, type Pt } from '../reader/zoom'
import { MAX_SCALE, MIN_SCALE } from './scale'

/**
 * attachPinch makes two fingers zoom viewer's pages in the scroller sc.
 * on says whether they may now (not while a drawing mode takes every
 * touch). It returns the function that stops it.
 */
export function attachPinch(viewer: PDFViewer, sc: HTMLElement, on: () => boolean): () => void {
  // The layers that move together: pdf.js's pages and the layers over
  // them (the shapes, the text editor's), each laid out from the
  // scroller's top left corner. The page chip and the like stand outside
  // the scroller and stay.
  const layers = () => [...sc.children].filter((el): el is HTMLElement => el instanceof HTMLElement)
  return attachZoom<number>(sc, layers, {
    shown: () => viewer.currentScale,
    range: () => [MIN_SCALE, MAX_SCALE],
    scroll: () => ({ left: sc.scrollLeft, top: sc.scrollTop }),
    factor: (z) => z,
    on,
    // A double tap is the page's (the Edit mode selects a word with it).
    tap2: () => null,
    commit: ({ z, from, to }) => {
      // Where from was on the pages, as a page and the fractions across
      // and down it, read with the gesture's transform taken away (the
      // layout as it was when the fingers came down).
      for (const el of layers()) el.style.transform = ''
      const at = spot(viewer, sc, from)
      viewer.currentScale = Math.min(MAX_SCALE, Math.max(MIN_SCALE, z))
      if (!at) return
      // The same point, laid out at the new scale, goes where the fingers
      // left it.
      const r = (viewer.getPageView(at.page)?.div as HTMLElement | undefined)?.getBoundingClientRect()
      if (!r) return
      const box = sc.getBoundingClientRect()
      sc.scrollLeft += r.left + at.x * r.width - (box.left + to.x)
      sc.scrollTop += r.top + at.y * r.height - (box.top + to.y)
    },
  })
}

// spot is the page (0-based) under p (a point in the scroller's box) and
// the fractions across and down it; off the pages, the nearest page by
// height, its fractions past 0 or 1.
function spot(viewer: PDFViewer, sc: HTMLElement, p: Pt): { page: number; x: number; y: number } | null {
  const box = sc.getBoundingClientRect()
  const x = box.left + p.x
  const y = box.top + p.y
  let best: { page: number; x: number; y: number; d: number } | null = null
  for (let i = 0; i < viewer.pagesCount; i++) {
    const div = viewer.getPageView(i)?.div as HTMLElement | undefined
    if (!div) continue
    const r = div.getBoundingClientRect()
    // Pages are in order down the scroller: past p's height, the rest are further.
    if (best && r.top > y) break
    const d = y < r.top ? r.top - y : y > r.bottom ? y - r.bottom : 0
    if (!best || d < best.d) best = { page: i, x: (x - r.left) / Math.max(1, r.width), y: (y - r.top) / Math.max(1, r.height), d }
    if (d === 0) break
  }
  return best && { page: best.page, x: best.x, y: best.y }
}
