// A PDF's pages for placing and showing signing fields: each page drawn
// by pdf.js when it scrolls near (a 200-page contract opens at once), with
// a layer over it where fields sit. Positions are points from the top-left
// of the page as displayed, which is what the server and the PDF engine
// take, so a box drawn here lands in the same place in the file.
import { useEffect, useRef, useState, type KeyboardEvent, type MouseEvent, type PointerEvent, type ReactNode } from 'react'
import type { PDFDocumentProxy } from 'pdfjs-dist'
import { dataOptions, keptWorker, pdfjs } from '../../lib/pdfjs'
import { Loading } from '../../ui/ui'
import type { Box } from './sapi'

// closing is the last document being let go of: pdf.js shares one worker
// across documents, and opening the next before the last has finished
// closing fails ("the worker is being destroyed"), so an open waits.
let closing: Promise<void> = Promise.resolve()

// rendering is each canvas's drawing in progress, cancelled before the
// canvas is drawn again (pdf.js refuses two at once on one canvas).
const rendering = new WeakMap<HTMLCanvasElement, { cancel: () => void; promise: Promise<void> }>()

// onMove makes a box movable (drag it) and resizable (its corner); it
// gets the new box in points. keep: its corner keeps its shape (a
// signature's picture). onSelect: a tap on it, with where it was (the
// window's pixels), for a menu opened there.
// label names a box that can be selected: it is then a button (its
// name, its tooltip; Enter or Space opens what a tap opens, at its
// middle), so the keyboard and a screen reader reach it too.
export type Placed = { key: string; box: Box; children: ReactNode; className?: string; title?: string; label?: string; onMove?: (b: Box) => void; keep?: boolean; onSelect?: (at: { x: number; y: number }) => void }

// drag follows a pointer from a box (or its corner) and reports the box
// moved or resized, in points (screen pixels over the page's scale).
function drag(e: PointerEvent<HTMLElement>, p: Placed, scale: number, resize: boolean, page: PageSize) {
  if ((e.target as HTMLElement).closest('button') && !resize) return
  e.preventDefault()
  e.stopPropagation()
  const el = e.currentTarget
  // (An event a test makes has no pointer to capture.)
  try { el.setPointerCapture(e.pointerId) } catch { /* no such pointer */ }
  const x0 = e.clientX, y0 = e.clientY
  const b = p.box
  let moved = false
  const move = (m: globalThis.PointerEvent) => {
    const dx = (m.clientX - x0) / scale, dy = (m.clientY - y0) / scale
    if (Math.abs(dx) + Math.abs(dy) > 1) moved = true
    if (!resize) {
      // Moved, kept on its page.
      p.onMove!({ ...b, x: Math.min(Math.max(0, b.x + dx), page.w - b.w), y: Math.min(Math.max(0, b.y + dy), page.h - b.h) })
      return
    }
    let w = Math.max(12, b.w + dx), h = Math.max(8, b.h + dy)
    if (p.keep) {
      // The larger change leads; the other follows the shape.
      const k = Math.max(Math.abs(w / b.w - 1) >= Math.abs(h / b.h - 1) ? w / b.w : h / b.h, 12 / b.w, 8 / b.h)
      w = b.w * k
      h = b.h * k
    }
    p.onMove!({ ...b, w: Math.min(w, page.w - b.x), h: Math.min(h, page.h - b.y) })
  }
  const up = (u: globalThis.PointerEvent) => {
    el.removeEventListener('pointermove', move)
    el.removeEventListener('pointerup', up)
    el.removeEventListener('pointercancel', up)
    if (!moved && u.type === 'pointerup') p.onSelect?.({ x: u.clientX, y: u.clientY })
  }
  el.addEventListener('pointermove', move)
  el.addEventListener('pointerup', up)
  el.addEventListener('pointercancel', up)
}

type PageSize = { w: number; h: number }

// Ghost is what a press will place, shown before it is placed: a faint
// box of its size (in points) that follows the pointer where there is
// one to hover with, and stands in the middle of the first page on a
// touch screen until something is placed. It is the page's own way of saying where a press goes,
// instead of a sentence about it (AGENTS.md, "Screen text"). className
// colours it (the signer it is for).
export type Ghost = { w: number; h: number; children: ReactNode; className?: string }

// canHover: a mouse or a pen, which can point before it presses.
const canHover = () => typeof matchMedia === 'function' && matchMedia('(hover: hover)').matches

export function PdfPages({ url, placed, onPlace, placing, ghost }: {
  url: string
  placed: Placed[]
  // onPlace gets a click's point on a page (points from its top-left).
  onPlace?: (page: number, x: number, y: number, size: PageSize) => void
  placing?: boolean
  ghost?: Ghost
}) {
  // Where the pointer is over a page (points), for the ghost.
  const [hover, setHover] = useState<{ page: number; x: number; y: number } | null>(null)
  const [hovers] = useState(canHover)
  const box = useRef<HTMLDivElement>(null)
  const doc = useRef<PDFDocumentProxy | null>(null)
  const [sizes, setSizes] = useState<PageSize[] | null>(null)
  const [failed, setFailed] = useState(false)
  const [width, setWidth] = useState(800)

  useEffect(() => {
    let gone = false
    let task: ReturnType<typeof pdfjs.getDocument> | null = null
    const opened = closing.then(() => {
      if (gone) return null
      task = pdfjs.getDocument({ url, withCredentials: true, worker: keptWorker(), ...dataOptions })
      return task.promise
    })
    opened.then(async (d) => {
      if (!d) return
      doc.current = d
      // Page sizes first (cheap: no drawing), so the layout is right before
      // any page is drawn.
      const out: PageSize[] = []
      for (let i = 1; i <= d.numPages; i++) {
        const vp = (await d.getPage(i)).getViewport({ scale: 1 })
        out.push({ w: vp.width, h: vp.height })
      }
      if (!gone) setSizes(out)
    }).catch(() => !gone && setFailed(true))
    return () => {
      gone = true
      closing = opened.catch(() => null).then(() => task?.destroy()).catch(() => {})
    }
  }, [url])

  useEffect(() => {
    const el = box.current
    if (!el) return
    const ro = new ResizeObserver(() => setWidth(Math.min(900, el.clientWidth - 16)))
    ro.observe(el)
    return () => ro.disconnect()
  }, [sizes])

  useEffect(() => {
    const root = box.current
    if (!root || !sizes) return
    const drawn = new Map<number, number>()
    const io = new IntersectionObserver((entries) => {
      for (const e of entries) {
        const n = Number((e.target as HTMLElement).dataset.page)
        if (!e.isIntersecting || drawn.get(n) === width || !doc.current) continue
        drawn.set(n, width)
        void draw(doc.current, n, e.target as HTMLCanvasElement, width)
      }
      // Near the window: the box holds all the pages and does not scroll.
    }, { rootMargin: '600px' })
    root.querySelectorAll('canvas').forEach((c) => io.observe(c))
    return () => io.disconnect()
  }, [sizes, width])

  if (failed) return <p className="error">This PDF cannot be shown.</p>
  if (!sizes) return <Loading />
  return (
    <div ref={box} className={'sign-pages' + (placing ? ' placing' : '')} aria-label="Document">
      {sizes.map((s, i) => {
        const scale = width / s.w
        const click = (e: MouseEvent<HTMLDivElement>) => {
          if (!onPlace || e.target !== e.currentTarget) return
          const r = e.currentTarget.getBoundingClientRect()
          onPlace(i + 1, (e.clientX - r.left) / scale, (e.clientY - r.top) / scale, s)
        }
        return (
          <div key={i} className="sign-page" style={{ width: s.w * scale, height: s.h * scale }}>
            <canvas data-page={i + 1} aria-label={`Page ${i + 1}`} />
            {/* data-own-layout: the phone rules (styles.css) leave the boxes
                and their remove buttons the size the page gives them. */}
            <div className="sign-layer" data-own-layout data-testid={`page-${i + 1}`} onClick={click}
              onPointerMove={ghost && hovers ? (e) => {
                if (e.target !== e.currentTarget) { setHover(null); return }
                const r = e.currentTarget.getBoundingClientRect()
                setHover({ page: i + 1, x: (e.clientX - r.left) / scale, y: (e.clientY - r.top) / scale })
              } : undefined}
              onPointerLeave={ghost && hovers ? () => setHover(null) : undefined}>
              {ghost && (() => {
                // Centred on the pointer (or the first page's middle on a
                // touch screen) and kept on the page, as the press will place it.
                // (On a touch screen only until the first press has placed
                // something: after that the boxes on the page say it.)
                const at = hovers ? (hover?.page === i + 1 ? hover : null) : (i === 0 && placed.length === 0 ? { x: s.w / 2, y: s.h / 2 } : null)
                if (!at) return null
                const w = Math.min(ghost.w, s.w), h = Math.min(ghost.h, s.h)
                const x = Math.max(0, Math.min(s.w - w, at.x - w / 2)), y = Math.max(0, Math.min(s.h - h, at.y - h / 2))
                return <div className={'sign-box sign-ghost ' + (ghost.className ?? '')} aria-hidden="true" style={{ left: x * scale, top: y * scale, width: w * scale, height: h * scale }}>{ghost.children}</div>
              })()}
              {placed.filter((p) => p.box.page === i + 1).map((p) => (
                <div key={p.key} className={'sign-box ' + (p.className ?? '') + (p.onMove ? ' movable' : '')} title={p.title ?? p.label}
                  {...(p.label && p.onSelect ? {
                    role: 'button', tabIndex: 0, 'aria-label': p.label,
                    onKeyDown: (e: KeyboardEvent<HTMLDivElement>) => {
                      if ((e.key !== 'Enter' && e.key !== ' ') || e.target !== e.currentTarget) return
                      e.preventDefault()
                      const r = e.currentTarget.getBoundingClientRect()
                      p.onSelect!({ x: r.left + r.width / 2, y: r.top + r.height / 2 })
                    },
                  } : {})}
                  style={{ left: p.box.x * scale, top: p.box.y * scale, width: p.box.w * scale, height: p.box.h * scale }}
                  onPointerDown={p.onMove ? (e) => drag(e, p, scale, false, s) : undefined}>
                  {p.children}
                  {p.onMove && <span className="sign-resize" aria-hidden="true" onPointerDown={(e) => drag(e, p, scale, true, s)} />}
                </div>
              ))}
            </div>
          </div>
        )
      })}
    </div>
  )
}

async function draw(d: PDFDocumentProxy, n: number, canvas: HTMLCanvasElement, width: number) {
  const page = await d.getPage(n)
  const base = page.getViewport({ scale: 1 })
  const dpr = window.devicePixelRatio || 1
  const vp = page.getViewport({ scale: (width / base.width) * dpr })
  const prev = rendering.get(canvas)
  if (prev) {
    prev.cancel()
    await prev.promise.catch(() => {})
  }
  canvas.width = vp.width
  canvas.height = vp.height
  canvas.style.width = '100%'
  canvas.style.height = '100%'
  const task = page.render({ canvas, viewport: vp })
  rendering.set(canvas, task)
  // A drawing cancelled for a newer one is not an error.
  await task.promise.catch(() => {})
}
