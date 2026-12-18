// PDF viewing with pdf.js (lib/pdfjs.ts sets it and its worker up), in
// its own chunk. Pages are drawn as they scroll into view, at the
// screen's pixel density but never past the canvas cap (lib/pdfpixels.ts),
// and let go again when they are far away, so a long PDF scrolled through
// to the end holds a few pages' pixels, not every page's. A page that
// leaves before it is drawn is called off.
import { useEffect, useRef, useState } from 'react'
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
export default function PdfView({ url, data, failure }: { url?: string; data?: Uint8Array; failure?: string }) {
  const box = useRef<HTMLDivElement>(null)
  const [pages, setPages] = useState(0)
  const [failed, setFailed] = useState(false)
  const doc = useRef<pdfjs.PDFDocumentProxy | null>(null)

  useEffect(() => {
    let gone = false
    const task = pdfjs.getDocument({ ...(data ? { data: data.slice() } : { url, withCredentials: true }), worker: keptWorker(), ...dataOptions })
    task.promise.then((d) => {
      if (gone) return
      doc.current = d
      setPages(d.numPages)
    }, () => !gone && setFailed(true))
    return () => {
      gone = true
      void task.destroy()
    }
  }, [url, data])

  useEffect(() => {
    const root = box.current
    if (!root || !pages) return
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
      for (const e of entries) {
        const c = e.target as HTMLCanvasElement
        const n = Number(c.dataset.page)
        const d = drawn.get(n)
        if (!e.isIntersecting) {
          // Flown past before it was drawn: called off.
          if (d && !d.done) letGo(c)
          continue
        }
        if (d || !doc.current) continue
        drawn.set(n, draw(doc.current, n, c, root.clientWidth - 24))
      }
    }, { root, rootMargin: NEAR })
    const far = new IntersectionObserver((entries) => {
      for (const e of entries) if (!e.isIntersecting && drawn.has(Number((e.target as HTMLElement).dataset.page))) letGo(e.target as HTMLCanvasElement)
    }, { root, rootMargin: FAR })
    root.querySelectorAll('canvas').forEach((c) => {
      near.observe(c)
      far.observe(c)
    })
    return () => {
      near.disconnect()
      far.disconnect()
      for (const d of drawn.values()) d.cancel()
    }
  }, [pages])

  if (failed) return <p role="status">{failure ?? 'Cannot show this PDF'}</p>
  if (!pages) return <Loading />
  return (
    <div ref={box} className="viewer-pdf" aria-label="PDF">
      {Array.from({ length: pages }, (_, i) => <canvas key={i} data-page={i + 1} width={612} height={792} aria-label={`Page ${i + 1}`} />)}
    </div>
  )
}

// draw draws page n on its canvas, at most at the cap, and says when it
// is done and how to call it off.
function draw(d: pdfjs.PDFDocumentProxy, n: number, canvas: HTMLCanvasElement, width: number): Drawing {
  let task: { cancel: () => void } | null = null
  const out: Drawing = { done: false, cancel: () => { stopped = true; task?.cancel() } }
  let stopped = false
  void (async () => {
    const page = await d.getPage(n)
    if (stopped) return
    const base = page.getViewport({ scale: 1 })
    const shown = Math.min(2, Math.max(0.5, Math.min(width, 1000) / base.width))
    const at = drawScale(base.width, base.height, shown, window.devicePixelRatio || 1)
    const vp = page.getViewport({ scale: at })
    // Its shape from the page, so it keeps it while let go (no pixels).
    canvas.style.width = `${base.width * shown}px`
    canvas.style.aspectRatio = `${base.width} / ${base.height}`
    canvas.width = Math.floor(vp.width)
    canvas.height = Math.floor(vp.height)
    const r = page.render({ canvas, viewport: vp })
    task = r
    await r.promise
    out.done = true
  })().catch(() => {})
  return out
}
