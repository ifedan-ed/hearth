// The PDF reading view: pdf.js draws the pages near the screen, each with
// its text layer for selecting text and its highlights over it, and lets
// go of the ones far away, so a long book stays light. The file is
// fetched in ranges, so the first page shows before a large PDF has
// arrived. Read aloud walks each page's text layer in reading order,
// column by column (layer.ts, order.ts).
//
// Where pages sit is worked out in code (layout.ts), from every page's
// own size (read while the browser is idle after the first page), so a
// landscape plate or a rotated scan has its own shape, and one's place is
// kept exactly (a page and how far down it) whatever changes the layout:
// sizes arriving, the window, the zoom.
//
// What keeps it fast:
// - Drawing is a queue (two at a time), nearest the middle of the screen
//   first; pages flown past are never started, and work on a page that
//   has left is cancelled.
// - A canvas has at most 2^24 pixels (lib/pdfpixels.ts). A page that
//   would have more at its zoom is drawn whole at half that, and the
//   part of it on screen (and half a screen around) is drawn again at
//   full sharpness on a second canvas over it, its detail, drawn anew
//   when one scrolls off it. So a page at 400 % on an iPhone is as sharp
//   as at 100 %, and the canvases together stay within the budget that
//   kept iPad Safari drawing. Fewer pages are kept the larger each is.
// - A zoom (the bar's buttons and menu, Ctrl or Cmd with + - 0 or the
//   wheel, a trackpad's or two fingers' pinch, a double tap: zoom.ts)
//   stretches what is drawn at once and draws again only when it stops,
//   the page on screen first, swapping each canvas when its new one is
//   ready. Text layers are never drawn again: they follow the zoom
//   through --total-scale-factor, and highlights are fractions of the
//   page, so both stay on their words at any zoom.
// - Scrolling does one frame's work per frame (requestAnimationFrame):
//   no layout read per page, and the highlights are grouped by page once.
//
// Read dark (the Dark theme, or Auto while Hearth is dark), the pages are
// inverted by CSS and their photos laid over them as drawn (keep.ts).
// Only then does pdf.js record where pictures are, once per page.
import { memo, useCallback, useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type Ref } from 'react'
import { whenIdle } from '../../lib/idle'
import { drawScale, MAX_PIXELS } from '../../lib/pdfpixels'
import { dataOptions, keptWorker, pdfjs } from '../../lib/pdfjs'
import { destTarget, explicit, pagesOf, readOutline } from '../../ui/outline/pdf'
import { Button, ErrorText, Loading } from '../../ui/ui'
import { urls } from '../files/fapi'
import { pdfPercent, sentences, type Mark, type Opened, type PdfAnchor, type PdfPosition } from './api'
import { keepPictures } from './keep'
import { layerText } from './layer'
import { linkLayer, linksOf, type PdfLink } from './pdflinks'
import { clampZoom, fits, GAP, keepCount, layout, MAX_ZOOM, MIN_ZOOM, near, PAD, pageAt, PHONE_GAP, PHONE_PAD, pointOf, resolveZoom, spotAt, type Layout, type Size, type Spot, type Zoom } from './layout'
import type { Box } from './order'
import { useProgress } from './progress'
import { caretAt, foundAround, markedWords, pickFound, showFound, wordsPattern } from './text'
import type { Found, From, PdfEntry, ReadSource, Segment, Selected, ViewHandle } from './view'
import { attachZoom, columnAt, type Jump, type Pt } from './zoom'

// JOBS is how many pages are drawn at once.
const JOBS = 2
// BUDGET is the drawn pixels kept in all: three pages at the cap.
const BUDGET = 3 * MAX_PIXELS
// MAX_LOCAL is the most places a search in the browser lists, as the
// server's (internal/reader find.go MaxFound).
const MAX_LOCAL = 500
// SETTLE is how long after the last zoom step pages are drawn again.
const SETTLE = 200
// A page that cannot be drawn whole at full sharpness is drawn whole at
// BASE_PIXELS at most, its detail at DETAIL_PIXELS at most; the detail's
// share is kept out of the pages' budget.
const BASE_PIXELS = MAX_PIXELS / 2
const DETAIL_PIXELS = MAX_PIXELS / 2
// The room left at the screen's left edge when a double tap fits a
// column to it, in CSS pixels.
const COLUMN_MARGIN = 8

type Props = {
  opened: Opened
  marks: Mark[]
  // zoom: the zoom chosen (a factor or a fit).
  zoom: Zoom
  // onZoom: a pinch, the wheel or a double tap asks for a new zoom.
  onZoom?: (z: Zoom) => void
  // onShown: the factor the pages are shown at, when it changes (a fit's
  // depends on the window and the page).
  onShown?: (z: number) => void
  ref?: Ref<ViewHandle>
  onSelect: (s: Selected | null) => void
  onMark: (m: Mark) => void
  onPosition: (percent: number, label: string) => void
  // onTap: a click or tap on the page that was no selection and no
  // highlight (read aloud starts there while it is on).
  onTap?: (from: From) => void
  // aloud: read aloud is set up, so each drawn page's reading order is
  // worked out while the browser is idle, off the path of the press.
  aloud?: boolean
  onDrawn?: (ms: number) => void
  // onContents: the PDF's outline, when it has one.
  onContents?: (entries: PdfEntry[]) => void
  // dark: the pages are read dark, so their photos are kept natural.
  dark?: boolean
  // onAnew: the view is about to begin again (read aloud stops).
  onAnew?: () => void
  // onJump: a link inside the PDF (or a Contents entry) is about to move
  // the view, so the screen keeps the place for Back.
  onJump?: () => void
}

// Drawn is what a page has: its canvas (and the scale it was drawn at),
// its text layer, at a high zoom the detail of the part on screen, and
// once read dark the natural copies of its photos (kept: none found is an
// empty list). noDetail is the scale its detail could not be drawn at.
type Drawn = { canvas?: HTMLCanvasElement; at: number; text?: HTMLElement; links?: HTMLElement | 'none'; detail?: Detail; noDetail?: number; kept?: HTMLCanvasElement[] }
// Detail is a canvas over part of a page, drawn at full sharpness: the
// part (fractions of the page) and the scale it was drawn at.
type Detail = { canvas: HTMLCanvasElement; at: number; x0: number; y0: number; x1: number; y1: number }
// Part is a part of a page, as fractions of it.
type Part = { x0: number; y0: number; x1: number; y1: number }
// Job is a page being drawn.
type Job = { cancel: () => void }

const free = (c: HTMLCanvasElement) => {
  // Zero first: WebKit keeps a canvas's memory until it is resized.
  c.width = 0
  c.height = 0
  c.remove()
}

// release frees what a page drew: its canvas, its detail and its
// photos' copies.
const release = (d: Drawn) => {
  if (d.canvas) free(d.canvas)
  if (d.detail) free(d.detail.canvas)
  d.detail = undefined
  d.kept?.forEach(free)
  d.kept = undefined
}

// PdfView is the view, begun again at the same place when one asks for a
// page that could not be shown: pdf.js keeps a page's failure for the
// document's life, so the document is opened anew.
function PdfView(props: Props) {
  const [begun, setBegun] = useState<{ n: number; from?: PdfPosition }>({ n: 0 })
  const { onAnew } = props
  const onReopen = useCallback((from: PdfPosition) => {
    onAnew?.()
    setBegun((b) => ({ n: b.n + 1, from }))
  }, [onAnew])
  return <Pdf key={begun.n} {...props} from={begun.from} onReopen={onReopen} />
}

function Pdf({ opened, marks, zoom, onZoom, onShown, ref, onSelect, onMark, onPosition, onTap, aloud, onDrawn, onContents, onJump, dark = false, from, onReopen }: Props & {
  // from: where to begin, in place of where one was last time.
  from?: PdfPosition
  onReopen: (from: PdfPosition) => void
}) {
  const id = opened.file.id
  const [doc, setDoc] = useState<pdfjs.PDFDocumentProxy | null>(null)
  const [sizes, setSizes] = useState<Size[]>([])
  // The scroller's size: the column's width, and the height a page fits
  // in (Fit page).
  const [box, setBox] = useState({ w: 0, h: 0 })
  const room = box.w
  const boxRef = useRef(box)
  boxRef.current = box
  const [error, setError] = useState<unknown>(null)
  const scroller = useRef<HTMLDivElement>(null)
  const column = useRef<HTMLDivElement>(null)
  const pageEls = useRef<(HTMLDivElement | null)[]>([])
  const drawn = useRef(new Map<number, Drawn>())
  const jobs = useRef(new Map<number, Job>())
  // waiting: pages read aloud needs drawn, and who waits for them.
  const waiting = useRef(new Map<number, (() => void)[]>())
  // failed: pages that could not be drawn, never tried again in this
  // document (each try would fail at once, without end); broken are those
  // of them with nothing to show.
  const failed = useRef(new Set<number>())
  const [broken, setBroken] = useState<ReadonlySet<number>>(new Set())
  const start = (from ?? opened.progress.position ?? {}) as Partial<PdfPosition>
  const title = useRef('')
  const began = useRef(performance.now())
  const save = useProgress(id, !!(opened as { link?: boolean }).link)
  // The layout last applied to the scroller, the scroll position in it,
  // the way one last scrolled, and a point of the pages to keep in place
  // across the next change (a pinch's: the point first under the fingers,
  // and where the fingers are now), in the scroller's own pixels.
  const applied = useRef<{ lay: Layout; zoom: number } | null>(null)
  const pos = useRef({ top: 0, left: 0, down: true })
  const focus = useRef<{ from: Pt; to: Pt } | null>(null)
  // The detail being drawn (one at a time).
  const detailJob = useRef<{ page: number; cancel: () => void } | null>(null)
  const settling = useRef(false)
  const settleTimer = useRef(0)
  const frame = useRef(0)
  const current = useRef(0)
  const darkRef = useRef(dark)
  darkRef.current = dark

  // Open the document (in ranges) and read the first page's size, which
  // every page is given until its own is known.
  useEffect(() => {
    let live = true
    began.current = performance.now()
    const task = pdfjs.getDocument({ url: urls.content(opened.file.path), withCredentials: true, worker: keptWorker(), ...dataOptions })
    task.promise.then(async (d) => {
      const p = await d.getPage(1)
      const vp = p.getViewport({ scale: 1 })
      if (!live) return
      setSizes(Array.from({ length: d.numPages }, () => ({ w: vp.width, h: vp.height })))
      setDoc(d)
      void readOutline(d).then((o) => { if (live && o.length) onContents?.(o) })
      d.getMetadata().then((m) => {
        const t = (m.info as { Title?: string } | undefined)?.Title?.trim()
        // (The server takes no longer one.)
        if (t) title.current = t.slice(0, 500)
      }, () => {})
    }).catch((e: unknown) => { if (live) setError(e) })
    return () => {
      live = false
      void task.destroy()
    }
  }, [opened.file.path])

  // Every page's own size, read while the browser is idle, a batch at a
  // time: most PDFs have one size and nothing moves, but a plate or a
  // rotated page gets its shape before it is reached. Sizes found
  // meanwhile by drawing are kept too (noteSize).
  const known = useRef(new Set<number>())
  const noteSize = useCallback((i: number, w: number, h: number) => {
    known.current.add(i)
    setSizes((s) => {
      if (Math.abs(s[i].w - w) < 0.01 && Math.abs(s[i].h - h) < 0.01) return s
      const next = s.slice()
      next[i] = { w, h }
      return next
    })
  }, [])
  useEffect(() => {
    if (!doc) return
    let live = true
    let stop = () => {}
    const batch = async (from: number) => {
      if (!live || from > doc.numPages) return
      const to = Math.min(doc.numPages, from + 49)
      const found: [number, number, number][] = []
      const asks: Promise<void>[] = []
      for (let n = from; n <= to; n++) {
        if (known.current.has(n - 1)) continue
        asks.push(doc.getPage(n).then((p) => {
          const vp = p.getViewport({ scale: 1 })
          found.push([n - 1, vp.width, vp.height])
        }, () => {}))
      }
      await Promise.all(asks)
      if (!live) return
      for (const [i] of found) known.current.add(i)
      setSizes((s) => {
        let next: Size[] | null = null
        for (const [i, w, h] of found) {
          if (Math.abs(s[i].w - w) < 0.01 && Math.abs(s[i].h - h) < 0.01) continue
          next ??= s.slice()
          next[i] = { w, h }
        }
        return next ?? s
      })
      stop = whenIdle(() => void batch(to + 1))
    }
    stop = whenIdle(() => void batch(1))
    return () => {
      live = false
      stop()
    }
  }, [doc])

  // The scroller's size.
  useLayoutEffect(() => {
    const sc = scroller.current
    if (!sc) return
    const measure = () => setBox((b) => (b.w === sc.clientWidth && b.h === sc.clientHeight ? b : { w: sc.clientWidth, h: sc.clientHeight }))
    const ro = new ResizeObserver(measure)
    ro.observe(sc)
    measure()
    return () => ro.disconnect()
  }, [doc])

  const phone = room > 0 && room <= 720
  const pad = phone ? PHONE_PAD : PAD
  // The two fits come from the first page, as the layout's scale does.
  const fit = useMemo(() => fits(sizes[0], box.w, box.h, pad), [sizes, box, pad])
  const shown = resolveZoom(zoom, fit)
  const lay = useMemo(() => layout(sizes, room, shown, phone ? PHONE_GAP : GAP, pad), [sizes, room, shown, phone, pad])
  const layRef = useRef(lay)
  layRef.current = lay
  const sizesRef = useRef(sizes)
  sizesRef.current = sizes
  const pages = doc?.numPages ?? 0

  // Highlights, grouped by page once (not per page per scroll).
  const byPage = useMemo(() => {
    const m = new Map<number, Mark[]>()
    for (const k of marks) {
      const p = (k.anchor as PdfAnchor).page
      const list = m.get(p)
      if (list) list.push(k)
      else m.set(p, [k])
    }
    return m
  }, [marks])

  // sharp is the scale page i would be drawn at to be sharp: its shown
  // scale times the screen's density.
  const sharp = (i: number) => layRef.current.scale[i] * (window.devicePixelRatio || 1)
  // target is the scale page i is drawn whole at, at this layout: sharp
  // when that is within the cap, else at BASE_PIXELS (its detail is the
  // sharp part).
  const target = (i: number) => baseScale(sizesRef.current[i], layRef.current.scale[i], window.devicePixelRatio || 1)

  // needs says whether page i should be drawn now: it has no text layer,
  // no canvas, or (once a zoom has settled) a canvas at another scale.
  const needs = (i: number) => {
    if (jobs.current.has(i) || failed.current.has(i)) return false
    const d = drawn.current.get(i)
    // Hidden: the words are all a page needs (draw, textOnly).
    if (document.hidden) return !d?.text
    if (!d?.canvas || !d.text) return true
    if (darkRef.current && !d.kept) return true
    return !settling.current && Math.abs(d.at - target(i)) > 1e-3
  }

  // seen is the part of page i on screen, or null when none is.
  const seen = (i: number): Part | null => {
    const l = layRef.current
    const w = l.width[i]
    const h = l.height[i]
    if (!w || !h) return null
    const part = {
      x0: Math.max(0, (pos.current.left - l.left[i]) / w), x1: Math.min(1, (pos.current.left + boxRef.current.w - l.left[i]) / w),
      y0: Math.max(0, (pos.current.top - l.top[i]) / h), y1: Math.min(1, (pos.current.top + boxRef.current.h - l.top[i]) / h),
    }
    return part.x1 > part.x0 && part.y1 > part.y0 ? part : null
  }

  // needsDetail says whether page i, on screen, should have its detail
  // drawn: it is drawn whole below sharpness, and has no detail at this
  // scale covering what is on screen.
  const needsDetail = (i: number) => {
    if (settling.current) return false
    const d = drawn.current.get(i)
    if (!d?.canvas || d.at >= sharp(i) * 0.98 || d.noDetail === sharp(i)) return false
    const v = seen(i)
    if (!v) return false
    const t = d.detail
    return !t || Math.abs(t.at - sharp(i)) > 1e-3 || v.x0 < t.x0 || v.y0 < t.y0 || v.x1 > t.x1 || v.y1 > t.y1
  }

  const dropDetail = (d: Drawn) => {
    if (d.detail) free(d.detail.canvas)
    d.detail = undefined
  }

  // letGo frees the drawn pages farthest from the one being read beyond
  // the number kept (fewer the larger a page is), never one wanted now.
  const letGo = (wanted: Set<number>) => {
    const i = current.current
    const s = sizesRef.current[i]
    if (!s) return
    const at = target(i)
    const keep = keepCount(s.w * at * s.h * at, BUDGET - DETAIL_PIXELS)
    const have = [...drawn.current.keys()].filter((n) => drawn.current.get(n)!.canvas)
    if (have.length <= keep) return
    have.sort((a, b) => Math.abs(b - i) - Math.abs(a - i))
    for (const n of have.slice(0, have.length - keep)) {
      if (wanted.has(n)) continue
      jobs.current.get(n)?.cancel()
      jobs.current.delete(n)
      const d = drawn.current.get(n)!
      release(d)
      d.text?.remove()
      if (d.links instanceof HTMLElement) d.links.remove()
      drawn.current.delete(n)
    }
  }

  // draw draws page i: its canvas at the layout's scale (a new canvas,
  // swapped in when ready, so a zoom never shows a blank page), read dark
  // its photos' copies, then its text layer once.
  const draw = (i: number) => {
    if (!doc) return
    let cancelled = false
    let render: { cancel: () => void } | null = null
    let layer: { cancel: () => void } | null = null
    const job: Job = { cancel: () => { cancelled = true; render?.cancel(); layer?.cancel() } }
    jobs.current.set(i, job)
    void (async () => {
      const page = await doc.getPage(i + 1)
      if (cancelled) return
      const vp1 = page.getViewport({ scale: 1 })
      if (!known.current.has(i)) noteSize(i, vp1.width, vp1.height)
      const layers = pageEls.current[i]?.querySelector('.rpdf-layers') as HTMLElement | null
      if (!layers) return
      const d = drawn.current.get(i) ?? { at: 0 }
      drawn.current.set(i, d)
      const at = baseScale({ w: vp1.width, h: vp1.height }, layRef.current.scale[i], window.devicePixelRatio || 1)
      // Read dark, the photos' places are needed: pdf.js records them in
      // a drawing (and keeps them on the page), so a page first drawn
      // light is drawn once more.
      const dark = darkRef.current
      const places = () => page.imageCoordinates as ArrayLike<number> | null
      // The screen locked or the tab hidden (read aloud goes on): pdf.js
      // draws in animation frames, which do not come then, and nobody
      // would see it, so only the text layer is made; the drawing follows
      // when the page is seen again (needs, and the visibility listener).
      const textOnly = document.hidden
      if (!textOnly && (!d.canvas || Math.abs(d.at - at) > 1e-3 || (dark && !d.kept && !places()))) {
        const canvas = document.createElement('canvas')
        canvas.width = Math.floor(vp1.width * at)
        canvas.height = Math.floor(vp1.height * at)
        const r = page.render({ canvas, viewport: page.getViewport({ scale: at }), recordImages: dark })
        render = r
        try {
          await r.promise
        } catch (e) {
          free(canvas)
          throw e
        }
        if (cancelled || drawn.current.get(i) !== d) return free(canvas)
        if (d.canvas) {
          layers.replaceChild(canvas, d.canvas)
          free(d.canvas)
        } else layers.prepend(canvas)
        // The copies were of the old drawing.
        d.kept?.forEach(free)
        d.kept = undefined
        d.canvas = canvas
        d.at = at
        // Sharp whole again (zoomed out): no detail is needed over it.
        if (at >= sharp(i) * 0.98) dropDetail(d)
      }
      if (!textOnly && darkRef.current && !d.kept && d.canvas) d.kept = keepPictures(d.canvas, places(), layers)
      if (!d.text) {
        const text = document.createElement('div')
        text.className = 'textLayer'
        layers.append(text)
        const tl = new pdfjs.TextLayer({ textContentSource: page.streamTextContent(), container: text, viewport: page.getViewport({ scale: layRef.current.scale[i] }) })
        layer = tl
        try {
          await tl.render()
        } catch (e) {
          text.remove()
          throw e
        }
        if (cancelled || drawn.current.get(i) !== d) return void text.remove()
        d.text = text
        if (aloud) whenIdle(() => { if (text.isConnected) layerText(text) })
        if (i === 0 && onDrawn) onDrawn(performance.now() - began.current)
      }
      // The page's links, once, over its text.
      if (!d.links) {
        // Marked at once, so a second drawing of the page meanwhile adds
        // no second layer; undone if this one is cancelled.
        d.links = 'none'
        const links = await linksOf(page)
        if (cancelled || drawn.current.get(i) !== d) {
          if (d.links === 'none') d.links = undefined
          return
        }
        d.links = links.length ? linkLayer(links, (l) => followRef.current(l)) : 'none'
        if (d.links !== 'none') layers.append(d.links)
      }
      for (const done of waiting.current.get(i) ?? []) done()
      waiting.current.delete(i)
    })().catch(() => {
      // (A cancelled drawing ends here too; that page is fine.)
      if (cancelled) return
      failed.current.add(i)
      if (!drawn.current.get(i)?.canvas) setBroken((b) => new Set(b).add(i))
      // Who waits for its words goes on without them.
      for (const done of waiting.current.get(i) ?? []) done()
      waiting.current.delete(i)
    }).finally(() => {
      if (jobs.current.get(i) === job) jobs.current.delete(i)
      scheduleRef.current()
    })
  }

  // drawDetail draws page i's detail: the part on screen and half a
  // screen around it (less when that would pass DETAIL_PIXELS), at full
  // sharpness, on a canvas laid over the page's, swapped in when ready.
  const drawDetail = (i: number) => {
    const v = seen(i)
    const d = drawn.current.get(i)
    if (!doc || !v || !d?.canvas) return
    let cancelled = false
    let render: { cancel: () => void } | null = null
    const job = { page: i, cancel: () => { cancelled = true; render?.cancel() } }
    detailJob.current = job
    const s = sizesRef.current[i]
    const l = layRef.current
    const want = sharp(i)
    // Half a screen around what is seen, then a quarter, then none.
    let part: Part = v
    for (const k of [0.5, 0.25, 0]) {
      const ex = (k * boxRef.current.w) / l.width[i]
      const ey = (k * boxRef.current.h) / l.height[i]
      part = { x0: Math.max(0, v.x0 - ex), y0: Math.max(0, v.y0 - ey), x1: Math.min(1, v.x1 + ex), y1: Math.min(1, v.y1 + ey) }
      if ((part.x1 - part.x0) * s.w * want * (part.y1 - part.y0) * s.h * want <= DETAIL_PIXELS) break
    }
    // A screen larger than the detail's pixels at this density is drawn
    // a little below sharpness rather than not at all.
    const area = (part.x1 - part.x0) * s.w * (part.y1 - part.y0) * s.h
    const at = Math.min(want, Math.sqrt(DETAIL_PIXELS / Math.max(area, 1)))
    void (async () => {
      const page = await doc.getPage(i + 1)
      if (cancelled) return
      const canvas = document.createElement('canvas')
      canvas.className = 'rpdf-detail'
      const x = Math.floor(part.x0 * s.w * at)
      const y = Math.floor(part.y0 * s.h * at)
      canvas.width = Math.max(1, Math.ceil(part.x1 * s.w * at) - x)
      canvas.height = Math.max(1, Math.ceil(part.y1 * s.h * at) - y)
      const r = page.render({ canvas, viewport: page.getViewport({ scale: at }), transform: [1, 0, 0, 1, -x, -y] })
      render = r
      try {
        await r.promise
      } catch (e) {
        free(canvas)
        throw e
      }
      if (cancelled || drawn.current.get(i) !== d || !d.canvas?.isConnected) return free(canvas)
      // Placed by fractions of the page, so a zoom's stretch keeps it on
      // the page's own drawing.
      const t: Detail = { canvas, at: want, x0: x / (s.w * at), y0: y / (s.h * at), x1: (x + canvas.width) / (s.w * at), y1: (y + canvas.height) / (s.h * at) }
      Object.assign(canvas.style, { left: `${t.x0 * 100}%`, top: `${t.y0 * 100}%`, width: `${(t.x1 - t.x0) * 100}%`, height: `${(t.y1 - t.y0) * 100}%` })
      if (d.detail) d.detail.canvas.replaceWith(canvas)
      else d.canvas.after(canvas)
      if (d.detail) free(d.detail.canvas)
      d.detail = t
    })().catch(() => { if (!cancelled) d.noDetail = want }).finally(() => {
      if (detailJob.current === job) detailJob.current = null
      scheduleRef.current()
    })
  }

  // schedule starts drawing what is wanted, nearest first, and cancels
  // what is no longer wanted; then, with the pages on screen drawn, the
  // detail of the first of them that needs one. Called every frame one
  // scrolls, after each page drawn and when a zoom settles.
  const schedule = () => {
    const sc = scroller.current
    if (!sc || !doc || !layRef.current.top.length) return
    const want = [...waiting.current.keys(), ...near(layRef.current, pos.current.top, sc.clientHeight, 1, pos.current.down)]
    const wanted = new Set(want)
    for (const [n, j] of jobs.current) {
      if (!wanted.has(n)) {
        j.cancel()
        jobs.current.delete(n)
      }
    }
    for (const n of want) {
      // Pages read aloud waits on start at once: in the background the
      // pages being drawn can wait for frames that do not come.
      if (jobs.current.size >= JOBS && !waiting.current.has(n)) break
      if (needs(n)) draw(n)
    }
    letGo(wanted)
    const first = pageAt(layRef.current, pos.current.top)
    const last = pageAt(layRef.current, pos.current.top + sc.clientHeight)
    const dj = detailJob.current
    if (dj && (dj.page < first || dj.page > last || settling.current)) {
      dj.cancel()
      detailJob.current = null
    }
    if (!detailJob.current && !jobs.current.size) {
      for (let n = first; n <= last; n++) {
        if (needsDetail(n)) {
          drawDetail(n)
          break
        }
      }
    }
  }
  const scheduleRef = useRef(schedule)
  scheduleRef.current = schedule

  // report tells the screen where one is and saves it.
  const where = (): PdfPosition => {
    // A pixel in: a scroll position is whole pixels, a page's top may not
    // be, and the page one went to is the page one is on.
    const s = spotAt(layRef.current, 0, pos.current.top + 1)
    return { page: s.page + 1, at: Math.round(s.y * 10000) / 10000 }
  }
  const report = () => {
    if (!pages) return
    const p = where()
    current.current = p.page - 1
    const percent = pdfPercent(pages, p)
    onPosition(percent, `Page ${p.page} of ${pages}`)
    // The zoom chosen is kept with the place (a fit as a fit).
    save(() => ({ position: { ...p, zoom: zoomRef.current }, percent, title: title.current || undefined }))
  }
  const reopenRef = useRef(() => {})
  reopenRef.current = () => onReopen(where())
  const reopen = useCallback(() => reopenRef.current(), [])
  const reportRef = useRef(report)
  reportRef.current = report

  // One frame's work per frame while scrolling.
  const onScroll = () => {
    if (frame.current) return
    frame.current = requestAnimationFrame(() => {
      frame.current = 0
      const sc = scroller.current
      if (!sc) return
      const top = sc.scrollTop
      pos.current = { top, left: sc.scrollLeft, down: top >= pos.current.top }
      reportRef.current()
      scheduleRef.current()
    })
  }
  useEffect(() => () => cancelAnimationFrame(frame.current), [])

  // A new layout keeps one's place: the point of the pages a gesture
  // chose where it chose (a pinch's fingers, a double tap's column), the
  // middle of the screen after any other zoom, the top otherwise, and on
  // the first layout the place one was at last time.
  useLayoutEffect(() => {
    const sc = scroller.current
    if (!sc || !pages || !room) return
    const was = applied.current
    let spot: Spot
    let x: number
    let y: number
    if (!was) {
      spot = { page: Math.min(pages, Math.max(1, start.page ?? 1)) - 1, y: start.at ?? 0, x: 0.5 }
      x = sc.clientWidth / 2
      y = 0
    } else {
      const f = focus.current
      const middle = { x: sc.clientWidth / 2, y: was.zoom !== shown ? sc.clientHeight / 2 : 0 }
      const from = f?.from ?? middle
      const to = f?.to ?? middle
      x = to.x
      y = to.y
      spot = spotAt(was.lay, pos.current.left + from.x, pos.current.top + from.y)
    }
    focus.current = null
    applied.current = { lay, zoom: shown }
    const p = pointOf(lay, spot)
    sc.scrollTop = p.y - y
    sc.scrollLeft = p.x - x
    pos.current = { ...pos.current, top: sc.scrollTop, left: sc.scrollLeft }
    // A gesture's stretch ends in the frame its layout is applied in, so
    // nothing is ever seen at the old size.
    if (column.current) column.current.style.transform = ''
    if (!was) {
      report()
      // A link's words, shown on the page it opened at.
      const words = (opened as { words?: string }).words
      if (words) void showWords(spot.page, words)
    }
    if (was && was.zoom !== shown) {
      // Stretched until the zoom stops, then drawn again; the zoom is
      // kept with the place, even when the place itself did not move.
      report()
      settling.current = true
      detailJob.current?.cancel()
      detailJob.current = null
      clearTimeout(settleTimer.current)
      settleTimer.current = window.setTimeout(() => {
        settling.current = false
        scheduleRef.current()
      }, SETTLE)
    }
    schedule()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [lay, pages])
  useEffect(() => () => clearTimeout(settleTimer.current), [])

  // Seen again (the screen unlocked, the tab back): pages that read aloud
  // had only the words of are drawn now.
  useEffect(() => {
    const seen = () => { if (!document.hidden) scheduleRef.current() }
    document.addEventListener('visibilitychange', seen)
    return () => document.removeEventListener('visibilitychange', seen)
  }, [])

  // The factor shown, told to the screen (its percent and buttons).
  useEffect(() => { onShown?.(shown) }, [shown, onShown])

  // The zoom's gestures (zoom.ts): a pinch, the wheel with Ctrl or Cmd, a
  // trackpad's pinch, a double tap.
  const zoomRef = useRef(zoom)
  zoomRef.current = zoom
  const shownRef = useRef(shown)
  shownRef.current = shown
  const fitRef = useRef(fit)
  fitRef.current = fit
  const onZoomRef = useRef(onZoom)
  onZoomRef.current = onZoom
  useEffect(() => {
    const sc = scroller.current
    if (!sc || !doc || !onZoomRef.current) return
    return attachZoom<Zoom>(sc, () => column.current, {
      shown: () => shownRef.current,
      range: () => [MIN_ZOOM, MAX_ZOOM],
      scroll: () => pos.current,
      factor: (z) => resolveZoom(z, fitRef.current),
      commit: (j) => {
        focus.current = { from: j.from, to: j.to }
        onZoomRef.current?.(j.z)
      },
      tap2: (p) => tapZoom(p),
    })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [doc])

  // tapZoom is a double tap's zoom at p: zoomed in past the window's
  // width, back to Fit width; else to the text column under the finger,
  // its left edge at the screen's (a page of one column: its text
  // block); with no text there, twice as close at the finger.
  const tapZoom = (p: Pt): Jump<Zoom> | null => {
    const now = shownRef.current
    const f = fitRef.current
    if (now > f.width + 0.02) return { z: 'width', from: p, to: p }
    const l = layRef.current
    const at = spotAt(l, pos.current.left + p.x, pos.current.top + p.y)
    const text = drawn.current.get(at.page)?.text
    const pageEl = pageEls.current[at.page]
    const col = text && pageEl ? columnAt(boxesOf(text, pageEl), at.x, at.y) : null
    if (col) {
      const z = clampZoom((now * (boxRef.current.w - 2 * COLUMN_MARGIN)) / Math.max(1, (col[1] - col[0]) * l.width[at.page]))
      if (z > now * 1.15) {
        const from = { x: l.left[at.page] + col[0] * l.width[at.page] - pos.current.left, y: p.y }
        return { z, from, to: { x: COLUMN_MARGIN, y: p.y } }
      }
    }
    const z = clampZoom(Math.max(now * 2, f.width * 2))
    return z > now + 0.01 ? { z, from: p, to: p } : null
  }

  // Freed with the view.
  useEffect(() => () => {
    for (const j of jobs.current.values()) j.cancel()
    detailJob.current?.cancel()
    for (const d of drawn.current.values()) release(d)
  }, [])

  // Read dark from now on: the pages near get their photos' copies (a
  // page drawn light is drawn again for their places). Back to light,
  // nothing is drawn: CSS hides the copies.
  useEffect(() => {
    if (dark) scheduleRef.current()
  }, [dark])

  // A chapter, search result or Back can position the scroller before
  // its scroll event arrives. Keep that position for the next layout
  // immediately, then draw and report on the usual single frame.
  const navigation = useRef(0)
  const jumpToTop = (sc: HTMLDivElement, y: number) => {
    sc.scrollTop = y
    const top = sc.scrollTop
    pos.current = { top, left: sc.scrollLeft, down: top >= pos.current.top }
    onScroll()
  }
  const goTo = (page: number, at = 0) => {
    navigation.current++
    const sc = scroller.current
    if (!sc || !pages) return
    jumpToTop(sc, Math.ceil(pointOf(layRef.current, { page: Math.min(pages, Math.max(1, page)) - 1, y: at, x: 0.5 }).y))
  }

  // goToDest goes to an outline entry's destination: a name (looked up)
  // or an explicit one, [page, /XYZ, left, top, zoom]; with a top, to that
  // height on the page.
  const goToDest = async (dest: unknown) => {
    if (!doc) return
    const request = ++navigation.current
    const d = await explicit(doc, dest)
    if (!d) return
    const { ref, top } = destTarget(d)
    const index = typeof ref === 'number' ? ref : await doc.getPageIndex(ref as never)
    let at = 0
    if (top !== null) {
      // The height on the page as shown (a turned page's top is a side).
      const vp = (await doc.getPage(index + 1)).getViewport({ scale: 1 })
      if (vp.rotation % 180 === 0) at = Math.min(1, Math.max(0, vp.convertToViewportPoint(0, top)[1] / vp.height))
    }
    if (request === navigation.current) goTo(index + 1, at)
  }

  // follow follows a link inside the PDF: to its destination, or by its
  // named action, the place kept first for Back.
  const follow = (l: PdfLink) => {
    const here = where().page
    const to = l.action === 'NextPage' ? here + 1 : l.action === 'PrevPage' ? here - 1 : l.action === 'FirstPage' ? 1 : l.action === 'LastPage' ? pages : 0
    if (!to && l.dest === undefined) return
    onJump?.()
    if (to) goTo(to)
    else void goToDest(l.dest)
  }
  // (The link layers keep one function for their page's life.)
  const followRef = useRef(follow)
  followRef.current = follow

  // showWords marks words on page i (0-based) once its text is drawn.
  const showWords = async (i: number, words: string) => {
    await ensure(i)
    const text = drawn.current.get(i)?.text
    const re = wordsPattern(words)
    if (!text || !re) return
    const map = layerText(text)
    const m = re.exec(map.text)
    if (m) showFound(map.ranges(m.index, m.index + m[0].length))
  }

  // ensure resolves when page i (0-based) has its text layer, drawing it
  // first if need be.
  const ensure = (i: number): Promise<void> => {
    if (drawn.current.get(i)?.text || failed.current.has(i)) return Promise.resolve()
    return new Promise((done) => {
      const list = waiting.current.get(i) ?? []
      list.push(done)
      waiting.current.set(i, list)
      schedule()
    })
  }

  // A selection on one page becomes a possible highlight: its line boxes
  // as fractions of the page.
  useEffect(() => {
    const check = () => {
      const sel = getSelection()
      if (!sel || sel.isCollapsed || !sel.rangeCount) return onSelect(null)
      const r = sel.getRangeAt(0)
      const startEl = (r.startContainer.nodeType === Node.ELEMENT_NODE ? r.startContainer : r.startContainer.parentElement) as Element | null
      const pageEl = startEl?.closest('.rpdf-page') as HTMLElement | null
      if (!pageEl || !scroller.current?.contains(pageEl)) return onSelect(null)
      const quote = sel.toString().replace(/\s+/g, ' ').trim()
      if (!quote) return onSelect(null)
      const box = pageEl.getBoundingClientRect()
      const rects: [number, number, number, number][] = []
      for (const c of r.getClientRects()) {
        if (c.width < 1 || c.height < 1) continue
        const x0 = (c.left - box.left) / box.width
        const y0 = (c.top - box.top) / box.height
        const x1 = (c.right - box.left) / box.width
        const y1 = (c.bottom - box.top) / box.height
        if (x1 < 0 || y1 < 0 || x0 > 1 || y0 > 1) continue
        const clip = (v: number) => Math.round(Math.min(1, Math.max(0, v)) * 10000) / 10000
        // Boxes on one line join.
        const last = rects[rects.length - 1]
        if (last && Math.abs(last[1] - y0) < 0.004 && Math.abs(last[3] - y1) < 0.004 && x0 <= last[2] + 0.01) last[2] = Math.max(last[2], clip(x1))
        else rects.push([clip(x0), clip(y0), clip(x1), clip(y1)])
      }
      if (!rects.length) return onSelect(null)
      onSelect({ anchor: { page: Number(pageEl.dataset.page), rects: rects.slice(0, 500) }, quote, rect: r.getBoundingClientRect(), from: { node: r.startContainer, offset: r.startOffset } })
    }
    let t = 0
    const later = () => {
      clearTimeout(t)
      t = window.setTimeout(check, 250)
    }
    document.addEventListener('selectionchange', later)
    return () => {
      clearTimeout(t)
      document.removeEventListener('selectionchange', later)
    }
  }, [onSelect])

  // A click on a highlight (with nothing selected) opens it; elsewhere it
  // is a tap on the page.
  const click = (e: React.MouseEvent) => {
    if (getSelection()?.isCollapsed === false) return
    const pageEl = (e.target as Element).closest('.rpdf-page') as HTMLElement | null
    if (!pageEl) return
    const n = Number(pageEl.dataset.page)
    const box = pageEl.getBoundingClientRect()
    const x = (e.clientX - box.left) / box.width
    const y = (e.clientY - box.top) / box.height
    const hit = byPage.get(n)?.find((m) => (m.anchor as PdfAnchor).rects.some((r) => x >= r[0] && x <= r[2] && y >= r[1] - 0.003 && y <= r[3] + 0.003))
    if (hit) onMark(hit)
    else onTap?.({ x: e.clientX, y: e.clientY, target: e.target as Element })
  }

  // segments are a page's pieces to read aloud in reading order: from
  // the top, from the first on screen, or from the sentence holding an
  // offset in the page's text.
  const segments = async (n: number, from: 'top' | 'screen' | number, show: (n: number) => Promise<void>): Promise<Segment[]> => {
    await ensure(n - 1)
    const text = drawn.current.get(n - 1)?.text
    if (!text) return []
    const map = layerText(text)
    const pieces = sentences(map.text)
    let first = 0
    if (typeof from === 'number') {
      first = Math.max(0, pieces.findIndex((p) => p.end > from))
    } else if (from === 'screen' && scroller.current) {
      const top = scroller.current.getBoundingClientRect().top + 8
      first = Math.max(0, pieces.findIndex((p) => (map.ranges(p.start, p.end).at(-1)?.getBoundingClientRect().bottom ?? 0) > top))
    }
    return pieces.slice(first).map((p) => ({
      text: p.text.replace(/-\n(?=\p{Ll})/gu, '').replace(/\s+/g, ' '),
      key: `${n}:${p.start}`,
      // (The page may have been let go and drawn again meanwhile.)
      ranges: () => {
        const now = drawn.current.get(n - 1)?.text
        return now?.isConnected ? layerText(now).ranges(p.start, p.end) : []
      },
      show: () => show(n),
    }))
  }

  // startAt is the page and the offset in its text where from is, or
  // null when it is on no drawn page's text.
  const startAt = (from: From): { page: number; offset: number } | null => {
    const at = 'node' in from ? from : caretAt(from.x, from.y)
    const el = ('node' in from ? from.node : from.target)
    const pageEl = (el.nodeType === Node.ELEMENT_NODE ? (el as Element) : el.parentElement)?.closest('.rpdf-page') as HTMLElement | null
    const page = Number(pageEl?.dataset.page)
    const text = page ? drawn.current.get(page - 1)?.text : undefined
    if (!text?.isConnected) return null
    const map = layerText(text)
    let offset = at ? map.offsetOf(at.node, at.offset) : -1
    if (offset < 0 && 'x' in from) offset = map.offsetAt(from.x, from.y)
    return offset < 0 ? null : { page, offset }
  }

  // findLocal searches the PDF's pages in order through pdf.js (its
  // worker reads each page's text), for a PDF the index has not read: the
  // places found so far are told every tenth of a second, the first as
  // soon as there is one, then all at the end. At most MAX_LOCAL places.
  const findLocal = async (words: string, signal: AbortSignal, onFound: (found: Found[], done: boolean) => void) => {
    const re = wordsPattern(words)
    if (!doc || !re) return onFound([], true)
    const every = new RegExp(re.source, 'giu')
    const out: Found[] = []
    let told = 0
    for (let n = 1; n <= doc.numPages && out.length < MAX_LOCAL; n++) {
      if (signal.aborted) return
      // (A page that cannot be read is passed over.)
      const content = await doc.getPage(n).then((p) => p.getTextContent()).catch(() => null)
      if (!content) continue
      const text = content.items.map((it) => ('str' in it ? it.str + (it.hasEOL ? '\n' : ' ') : '')).join('')
      for (const m of text.matchAll(every)) {
        const from = Math.max(0, m.index - 60)
        const snippet = text.slice(from, m.index + m[0].length + 60).replace(/\s/g, ' ')
        out.push({ chapter: 0, page: n, offset: m.index, length: m[0].length, text: snippet, marks: [[m.index - from, m.index - from + m[0].length]] })
        if (out.length >= MAX_LOCAL) break
      }
      if (out.length && (!told || performance.now() - told > 100)) {
        told = performance.now()
        onFound(out.slice(), false)
      }
    }
    if (!signal.aborted) onFound(out, true)
  }

  useImperativeHandle(ref, (): ViewHandle => ({
    goToMark: (m) => {
      const a = m.anchor as PdfAnchor
      goTo(a.page, Math.max(0, (a.rects[0]?.[1] ?? 0) - 0.1))
    },
    place: () => {
      if (!pages) return null
      const p = where()
      return { position: p, percent: pdfPercent(pages, p), label: `Page ${p.page}` }
    },
    pdf: () => doc,
    goToPlace: (p) => {
      if ('page' in p) goTo(p.page, p.at)
    },
    goToFound: (f, nth) => {
      if (!f.page) return
      goTo(f.page)
      const request = navigation.current
      void ensure(f.page - 1).then(() => {
        if (request !== navigation.current) return
        const text = drawn.current.get(f.page! - 1)?.text
        const sc = scroller.current
        if (!text || !sc) return
        const map = layerText(text)
        // This result's own words on the page, not the page's first match.
        const at = pickFound(map.text, markedWords(f.text, f.marks), foundAround(f.text, f.marks), nth)
        if (!at) return
        const ranges = map.ranges(at.start, at.end)
        showFound(ranges)
        const box = ranges[0]?.getBoundingClientRect()
        // A little above the words, but never above their page's top.
        if (box) jumpToTop(sc, Math.max(Math.ceil(layRef.current.top[f.page! - 1]), sc.scrollTop + box.top - sc.getBoundingClientRect().top - Math.min(96, sc.clientHeight / 4)))
      })
    },
    goToEntry: (e) => {
      if ('dest' in e) void goToDest(e.dest)
    },
    pagesOf: (dests, signal) => (doc ? pagesOf(doc, dests, signal) : Promise.resolve(dests.map(() => null))),
    readSource: (from?: From): ReadSource | null => {
      const at = from ? startAt(from) : null
      if (from && !at) return null
      let n = at?.page ?? where().page
      let first = true
      // on is the page reading is on: the view goes on with it.
      let on = n
      const show = async (page: number) => {
        if (page === on) return
        on = page
        goTo(page)
        await ensure(page - 1)
      }
      return {
        next: async () => {
          if (!first) {
            n += 1
            if (n > pages) return null
          }
          const out = await segments(n, first ? (at ? at.offset : 'screen') : 'top', show)
          first = false
          return out
        },
      }
    },
    scroller: () => scroller.current,
    findLocal: (words, signal, onFound) => void findLocal(words, signal, onFound),
  }))

  return (
    <div className="reader-scroll rpdf" ref={scroller} onScroll={onScroll}>
      <ErrorText error={error} />
      {!doc && !error && <Loading />}
      {doc && room > 0 && (
        <div className="rpdf-pages" ref={column} style={{ width: lay.span, height: lay.total }} onClick={click}>
          {Array.from({ length: pages }, (_, i) => (
            <Page key={i} n={i + 1} els={pageEls} left={lay.left[i]} top={lay.top[i]} width={lay.width[i]} height={lay.height[i]}
              scale={lay.scale[i]} marks={byPage.get(i + 1)} onRetry={broken.has(i) ? reopen : undefined} />
          ))}
        </div>
      )}
    </div>
  )
}

export default memo(PdfView)

// baseScale is the scale a page of size s, shown at scale shown, is drawn
// whole at: sharp (shown times the density) within the cap, else at
// BASE_PIXELS, under its sharp detail.
function baseScale(s: Size, shown: number, dpr: number): number {
  const full = drawScale(s.w, s.h, shown, dpr)
  return full < shown * dpr - 1e-6 ? drawScale(s.w, s.h, shown, dpr, BASE_PIXELS) : full
}

// boxesOf is a text layer's pieces as boxes in fractions of its page
// (what columnAt reads), from where the browser placed them.
function boxesOf(text: HTMLElement, pageEl: HTMLElement): Box[] {
  const r = pageEl.getBoundingClientRect()
  if (!r.width || !r.height) return []
  const out: Box[] = []
  for (const span of text.querySelectorAll('span')) {
    const b = span.getBoundingClientRect()
    if (b.width < 1 || b.height < 1) continue
    out.push({ x0: (b.left - r.left) / r.width, y0: (b.top - r.top) / r.height, x1: (b.right - r.left) / r.width, y1: (b.bottom - r.top) / r.height })
  }
  return out
}

// Page is one page's box: where drawing goes (filled by the view, never
// by React) and its highlights. Memoised: scrolling renders none of them.
const Page = memo(function Page({ n, els, left, top, width, height, scale, marks, onRetry }: {
  n: number; els: React.RefObject<(HTMLDivElement | null)[]>; left: number; top: number; width: number; height: number; scale: number; marks?: Mark[]
  // onRetry: the page could not be drawn; this tries again.
  onRetry?: () => void
}) {
  return (
    <div className="rpdf-page" data-page={n} ref={(el) => { els.current[n - 1] = el }} aria-label={`Page ${n}`}
      style={{ left, top, width, height, ['--total-scale-factor' as string]: scale }}>
      <div className="rpdf-layers" />
      {onRetry && (
        <div className="rpdf-broken" role="alert">
          <p>Cannot show this page</p>
          <Button type="button" onClick={(e) => { e.stopPropagation(); onRetry() }}>Try again</Button>
        </div>
      )}
      {marks && (
        <div className="rpdf-marks" aria-hidden>
          {marks.flatMap((m) => (m.anchor as PdfAnchor).rects.map((r, j) => (
            <span key={`${m.id}-${j}`} className={`rpdf-mark c-${m.color} s-${m.style || 'highlight'}`} data-mark={m.id}
              style={{ left: `${r[0] * 100}%`, top: `${r[1] * 100}%`, width: `${(r[2] - r[0]) * 100}%`, height: `${(r[3] - r[1]) * 100}%` }} />
          )))}
        </div>
      )}
    </div>
  )
})
