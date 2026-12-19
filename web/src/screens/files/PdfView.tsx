// PDF viewing with pdf.js (lib/pdfjs.ts sets it and its worker up), in
// its own chunk. Pages are drawn as they scroll into view, at the
// screen's pixel density but never past the canvas cap (lib/pdfpixels.ts),
// and let go again when they are far away, so a long PDF scrolled through
// to the end holds a few pages' pixels, not every page's. A page that
// leaves before it is drawn is called off.
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { drawScale } from '../../lib/pdfpixels'
import { dataOptions, keptWorker, pdfjs } from '../../lib/pdfjs'
import { Loading } from '../../ui/ui'
import './document.css'

// NEAR is how far beyond the screen a page is drawn; FAR how far away a
// drawn page is let go (the band between keeps a page that just left from
// being drawn again at once).
const NEAR = '400px'
const FAR = '2400px'

type Drawing = { done: boolean; cancel: () => void }

// url: a PDF this origin serves; data: one already in memory (an
// end-to-end file opened on the device, screens/elink), given to pdf.js
// as a copy, since its worker takes the bytes it is handed.
export default function PdfView({ url, data, failure, zoom }: { url?: string; data?: Uint8Array; failure?: string; zoom?: number }) {
  const box = useRef<HTMLDivElement>(null)
  // Each selection owns its load, including its failure and its canvases.
  // Two local attachments can have the same name and number of pages.
  const source = useMemo(() => ({ url, data }), [url, data])
  const [result, setResult] = useState<{ source: typeof source; doc: pdfjs.PDFDocumentProxy | null }>()
  const doc = result?.source === source ? result.doc : undefined

  useEffect(() => {
    let gone = false
    setResult(undefined)
    const { data, url } = source
    const task = pdfjs.getDocument({ ...(data ? { data: data.slice() } : { url, withCredentials: true }), worker: keptWorker(), ...dataOptions })
    task.promise.then((d) => {
      if (!gone) setResult({ source, doc: d.numPages ? d : null })
    }, () => { if (!gone) setResult({ source, doc: null }) })
    return () => {
      gone = true
      void task.destroy()
    }
  }, [source])

  // Scale the offscreen placeholders as well as the visible pages. Keep
  // the reader in the same part of a long document when they zoom.
  useLayoutEffect(() => {
    const root = box.current
    if (!root || !doc || !zoom) return
    const relative = root.scrollTop / Math.max(1, root.scrollHeight)
    root.style.setProperty('--page-zoom', String(zoom))
    if (relative) root.scrollTop = relative * root.scrollHeight
  }, [doc, zoom])

  useEffect(() => {
    const root = box.current
    if (!root || !doc) return
    let active = true
    const failed = () => { if (active) setResult({ source, doc: null }) }
    const drawn = new Map<number, Drawing>()
    const letGo = (c: HTMLCanvasElement) => {
      const n = Number(c.dataset.page)
      drawn.get(n)?.cancel()
      drawn.delete(n)
      // Its size stays (set as CSS when drawn), its pixels go; WebKit
      // frees a canvas's memory only when it is resized. One called off
      // before its size was known keeps its stand-in size.
      if (!c.style.aspectRatio) return
      c.width = 0
      c.height = 0
    }
    const near = new IntersectionObserver((entries) => {
      if (!active) return
      for (const e of entries) {
        const c = e.target as HTMLCanvasElement
        const n = Number(c.dataset.page)
        const d = drawn.get(n)
        if (!e.isIntersecting) {
          // Flown past before it was drawn: called off.
          if (d && !d.done) letGo(c)
          continue
        }
        if (d) continue
        drawn.set(n, draw(doc, n, c, root.clientWidth - 24, failed, zoom))
      }
    }, { root, rootMargin: NEAR })
    const far = new IntersectionObserver((entries) => {
      for (const e of entries) if (!e.isIntersecting && drawn.has(Number((e.target as HTMLElement).dataset.page))) letGo(e.target as HTMLCanvasElement)
    }, { root, rootMargin: FAR })
    // Rotation and resizing can change a fitted page's pixel density.
    // Repaint only the pages still in the drawing band, using the same
    // PDF worker and loaded source.
    let width = root.clientWidth
    const resize = zoom && typeof ResizeObserver !== 'undefined' ? new ResizeObserver(() => {
      if (!active || width === root.clientWidth) return
      width = root.clientWidth
      for (const c of canvases) {
        if (!drawn.has(Number(c.dataset.page))) continue
        letGo(c)
        near.unobserve(c)
        near.observe(c)
      }
    }) : undefined
    const canvases = root.querySelectorAll('canvas')
    resize?.observe(root)
    canvases.forEach((c) => {
      near.observe(c)
      far.observe(c)
    })
    return () => {
      active = false
      resize?.disconnect()
      near.disconnect()
      far.disconnect()
      canvases.forEach(letGo)
    }
  }, [doc, source, zoom])

  if (doc === null) return <p role="status">{failure ?? 'Cannot show this PDF'}</p>
  if (!doc) return <Loading />
  return (
    <div ref={box} className="viewer-pdf" aria-label="PDF">
      {Array.from({ length: doc.numPages }, (_, i) => <canvas key={i} data-page={i + 1} width={612} height={792} aria-label={`Page ${i + 1}`} />)}
    </div>
  )
}

// draw draws page n on its canvas, at most at the cap, and says when it
// is done and how to call it off.
function draw(d: pdfjs.PDFDocumentProxy, n: number, canvas: HTMLCanvasElement, width: number, failed: () => void, zoom?: number): Drawing {
  let task: { cancel: () => void } | null = null
  const out: Drawing = { done: false, cancel: () => { stopped = true; task?.cancel() } }
  let stopped = false
  void (async () => {
    const page = await d.getPage(n)
    if (stopped) return
    const base = page.getViewport({ scale: 1 })
    const shown = zoom
      ? Math.max(1, canvas.clientWidth) / base.width
      : Math.min(2, Math.max(0.5, Math.min(width, 1000) / base.width))
    const at = drawScale(base.width, base.height, shown, window.devicePixelRatio || 1)
    const vp = page.getViewport({ scale: at })
    // Its shape from the page, so it keeps it while let go (no pixels).
    if (!zoom) canvas.style.width = `${base.width * shown}px`
    canvas.style.aspectRatio = `${base.width} / ${base.height}`
    canvas.width = Math.floor(vp.width)
    canvas.height = Math.floor(vp.height)
    const r = page.render({ canvas, viewport: vp })
    task = r
    await r.promise
    out.done = true
  })().catch(() => { if (!stopped) failed() })
  return out
}
