// The Typst preview: the document's pages, one canvas each, drawn by the
// worker as pictures (never as SVG or HTML in the page). Only the pages
// near the view are drawn, and redrawn when the document changes or the
// zoom wants more pixels; until then a page keeps its last picture, so
// typing never flashes. Pinch (two fingers), Ctrl+wheel and the buttons
// zoom; the pages are as wide as the panel at 100 %.
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { IconButton } from '../../../ui/ui'
import type { Previewer } from './preview'
import type { Mark, Page } from './protocol'

const MIN_ZOOM = 0.5
const MAX_ZOOM = 5
// The page's gap and the panel's padding, in pixels.
const GAP = 16

export function Preview({ previewer, pages, version, label, onPick, mark }: {
  previewer: Previewer | null; pages: Page[]; version: number; label: string
  // onPick: a click on a page, at a point in points (to jump to the
  // source there).
  onPick?: (page: number, x: number, y: number) => void
  mark?: Mark | null
}) {
  const box = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(0)
  const [zoom, setZoom] = useState(1)
  const zoomBy = (k: number) => setZoom((z) => Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, z * k)))

  // The panel's width sets the page width at 100 %.
  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    const ro = new ResizeObserver(() => setWidth(el.clientWidth))
    ro.observe(el)
    setWidth(el.clientWidth)
    return () => ro.disconnect()
  }, [])

  // Zoom by Ctrl+wheel and pinch (zoom.ts).
  useEffect(() => {
    const el = box.current
    if (!el) return
    let live = true
    let stop: (() => void) | undefined
    void import('./zoom').then((m) => { if (live) stop = m.zoomByHand(el, MIN_ZOOM, MAX_ZOOM, setZoom) })
    return () => {
      live = false
      stop?.()
    }
  }, [])

  // The mark is scrolled into view when it moves.
  useEffect(() => {
    if (mark) void import('./textmap').then((m) => box.current && m.scrollToMark(box.current, mark, pages))
  }, [mark, pages])

  const widest = Math.max(1, ...pages.map((p) => p.w))
  // CSS pixels per point at this zoom.
  const k = (width - 2 * GAP) / widest * zoom

  return (
    <div className="ty-preview" aria-label={label}>
      <div className="ty-zoom" role="group" aria-label="Zoom">
        <IconButton icon="zoomOut" label="Zoom out" disabled={zoom <= MIN_ZOOM} onClick={() => zoomBy(0.8)} />
        <button className="ty-zoom-value" onClick={() => setZoom(1)} aria-label="Fit width">{Math.round(zoom * 100)} %</button>
        <IconButton icon="zoomIn" label="Zoom in" disabled={zoom >= MAX_ZOOM} onClick={() => zoomBy(1.25)} />
      </div>
      <div ref={box} className="ty-pages" data-testid="typst-pages" data-pages={pages.length} data-version={version}>
        {k > 0 && pages.map((p, i) => (
          <div key={i} className="ty-page-box" style={{ width: p.w * k, height: p.h * k }}
            onClick={onPick ? (e) => {
              const r = e.currentTarget.getBoundingClientRect()
              onPick(i, (e.clientX - r.left) / k, (e.clientY - r.top) / k)
            } : undefined}>
            <PageCanvas previewer={previewer} page={i} w={p.w * k} h={p.h * k} scale={k} version={version} root={box} />
            {mark?.page === i && (
              <span className="ty-mark" style={{ left: mark.run.x * k - 2, top: mark.run.y * k - 2, width: mark.run.w * k + 4, height: mark.run.h * k + 4 }} />
            )}
          </div>
        ))}
      </div>
    </div>
  )
}

// PageCanvas draws one page when it is near the view, at the pixels the
// screen needs (its device pixel ratio), again when the document changes.
function PageCanvas({ previewer, page, w, h, scale, version, root }: {
  previewer: Previewer | null; page: number; w: number; h: number; scale: number; version: number; root: React.RefObject<HTMLDivElement | null>
}) {
  const ref = useRef<HTMLCanvasElement>(null)
  const [near, setNear] = useState(false)
  const drawn = useRef('')

  useEffect(() => {
    const el = ref.current
    if (!el) return
    const io = new IntersectionObserver(([e]) => setNear(e.isIntersecting), { root: root.current, rootMargin: '100% 0px' })
    io.observe(el)
    return () => io.disconnect()
  }, [root])

  useEffect(() => {
    if (!near || !previewer) return
    // Pixels per point: the page's CSS scale times the screen's density,
    // rounded so a small zoom change does not redraw.
    const px = Math.round(scale * devicePixelRatio * 4) / 4
    const key = `${version}:${px}`
    if (drawn.current === key) return
    let live = true
    void previewer.draw(page, px).then((bmp) => {
      const el = ref.current
      if (!bmp || !el) return
      if (!live) {
        bmp.close()
        return
      }
      el.width = bmp.width
      el.height = bmp.height
      el.getContext('bitmaprenderer')?.transferFromImageBitmap(bmp)
      drawn.current = key
      el.dataset.drawn = String(version)
    })
    return () => { live = false }
  }, [near, previewer, page, scale, version])

  return <canvas ref={ref} className="ty-page" style={{ width: w, height: h }} aria-label={`Page ${page + 1}`} role="img" />
}
