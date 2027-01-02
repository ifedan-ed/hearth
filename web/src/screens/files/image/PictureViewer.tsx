// The picture viewer: fitted to the window, wheel and pinch zoom, pan,
// double tap to zoom, swipe (or the arrow keys) through the folder's
// pictures, swipe down to close, turn for viewing. Large pictures arrive
// in tiers (sources.ts): a copy first, the sharp one only when zoomed in.
// Edit opens the editor (its code loads then, not before); an SVG opens
// in its code view. Everything here is light: the editor, the code view
// and their styles are chunks of their own.
import { focusViewerClose } from '../viewerFocus'
import { lazy, Suspense, useCallback, useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type Ref } from 'react'
import { currentBoot } from '../../../lib/boot'
import { useBackCloses } from '../../../lib/viewport'
import { IconButton } from '../../../ui/ui'
import type { OpenWithProps } from '../../../shell/modules'
import { can, download, P, urls, type Item } from '../fapi'
import { ItemAction } from '../ItemAction'
import { isSvg } from './api'
import { isPicture } from './kinds'
import { thumbUrl, tiers } from './sources'
import { clamp, FIT, fitted, needsSharper, pinch, swipe, toggle, zoomAt, type Size, type View } from './zoom'
import './image.css'

const Editor = lazy(() => import('./Editor'))
const SvgCode = lazy(() => import('./SvgCode'))

export function PictureViewer({ item, items, onOpen, onClose, onDetails }: OpenWithProps) {
  const ring = useMemo(() => items.filter(isPicture), [items])
  const at = ring.findIndex((i) => i.id === item.id)
  const prev = at > 0 ? ring[at - 1] : null
  const next = at >= 0 && at < ring.length - 1 ? ring[at + 1] : null
  const [mode, setMode] = useState<'view' | 'edit' | 'code'>('view')
  const [turn, setTurn] = useState(0)
  const [zoomed, setZoomed] = useState(false)
  const stage = useRef<StageHandle>(null)
  const pictures = !!currentBoot()?.pictures
  useBackCloses(true, onClose, true)
  useEffect(() => { setTurn(0); setMode('view') }, [item.id])
  useEffect(() => {
    if (mode !== 'view') return
    const k = (e: KeyboardEvent) => {
      // A dialog over the viewer (Send to a chat) keeps its keys.
      if (document.querySelector('dialog[open]')) return
      if (e.key === 'Escape') onClose()
      else if (e.key === 'ArrowLeft' && prev) onOpen(prev)
      else if (e.key === 'ArrowRight' && next) onOpen(next)
      else if (e.key === '+' || e.key === '=') stage.current?.zoom(1.5)
      else if (e.key === '-') stage.current?.zoom(1 / 1.5)
      else if (e.key === '0') stage.current?.fit()
    }
    addEventListener('keydown', k)
    return () => removeEventListener('keydown', k)
  }, [prev, next, onOpen, onClose, mode])
  useEffect(() => {
    document.body.style.overflow = 'hidden'
    return () => { document.body.style.overflow = '' }
  }, [])
  // The neighbours' first copies, so a swipe shows them at once.
  useEffect(() => {
    for (const n of [next, prev]) if (n) new Image().src = tiers(n, pictures)[0].url
  }, [next, prev, pictures])

  const editable = pictures && !isSvg(item) && item.mime !== 'image/gif' && !item.crypt
  return (
    <div className="viewer pic-viewer" role="dialog" aria-modal="true" aria-label={item.name}>
      <div className="viewer-bar">
        <IconButton icon="x" label="Close" ref={focusViewerClose} onClick={onClose} />
        <span className="vname">{item.name}</span>
        {ring.length > 1 && <span className="pic-count">{at + 1} / {ring.length}</span>}
        <IconButton icon={zoomed ? 'zoomOut' : 'zoomIn'} label={zoomed ? 'Fit' : 'Zoom in'} onClick={() => (zoomed ? stage.current?.fit() : stage.current?.zoom(2.5))} />
        <IconButton icon="rotate" label="Turn" onClick={() => setTurn((t) => (t + 1) % 4)} />
        {editable && <IconButton icon="editImage" label="Edit" onClick={() => setMode('edit')} />}
        {pictures && isSvg(item) && <IconButton icon="code" label="Code" onClick={() => setMode('code')} />}
        <ItemAction id="talk-send" item={item} />
        <IconButton icon="info" label="Details" onClick={() => onDetails(item)} />
        <IconButton icon="download" label="Download" onClick={() => download(urls.content(item.path, true))} />
      </div>
      <Stage ref={stage} key={item.id} item={item} pictures={pictures} turn={turn} onZoomed={setZoomed}
        onSwipe={(s) => (s === 'next' ? next && onOpen(next) : s === 'prev' ? prev && onOpen(prev) : onClose())} />
      {prev && <button className="viewer-nav prev" aria-label="Previous" onClick={() => onOpen(prev)}><Chevron /></button>}
      {next && <button className="viewer-nav next" aria-label="Next" onClick={() => onOpen(next)}><Chevron /></button>}
      {mode === 'edit' && (
        <Suspense fallback={null}>
          <Editor item={item} writable={can(item, P.update)} onClose={() => setMode('view')} onSaved={(it: Item) => { setMode('view'); onOpen(it) }} />
        </Suspense>
      )}
      {mode === 'code' && (
        <Suspense fallback={null}>
          <SvgCode item={item} writable={can(item, P.update)} onClose={() => setMode('view')} onSaved={(it: Item) => { setMode('view'); onOpen(it) }} />
        </Suspense>
      )}
    </div>
  )
}

function Chevron() {
  return <svg width="24" height="24" viewBox="0 0 24 24" aria-hidden><path fill="currentColor" d="M8.59 16.58 13.17 12 8.59 7.41 10 6l6 6-6 6z" /></svg>
}

type StageHandle = { zoom: (k: number) => void; fit: () => void }

// Stage draws one picture and owns its gestures. The transform is written
// straight to the element on each frame (no React render per move), and
// React hears only when a gesture ends.
function Stage({ item, pictures, turn, onZoomed, onSwipe, ref }: {
  item: Item; pictures: boolean; turn: number; onZoomed: (z: boolean) => void; onSwipe: (s: 'next' | 'prev' | 'close') => void; ref: Ref<StageHandle>
}) {
  const box = useRef<HTMLDivElement>(null)
  const img = useRef<HTMLImageElement>(null)
  const list = useMemo(() => tiers(item, pictures), [item, pictures])
  const [tier, setTier] = useState(0)
  // The folder's thumbnail first (already loaded), where the server makes
  // them; else nothing until the picture itself is decoded.
  const [src, setSrc] = useState(pictures ? thumbUrl(item) : '')
  const [ready, setReady] = useState(false)
  // failed: no copy could be decoded, so the file itself; then nothing.
  const [failed, setFailed] = useState<'' | 'copies' | 'all'>('')
  const view = useRef<View>(FIT)
  const pic = useRef<Size>({ w: 1, h: 1 })
  const drag = useRef<{ x: number; y: number }>({ x: 0, y: 0 })
  const frame = useRef(0)

  // The first real copy replaces the thumbnail once it is decoded, so
  // nothing flashes; a failure (no copy for this file) shows the original.
  useEffect(() => {
    let live = true
    const load = (i: number) => {
      const im = new Image()
      im.src = list[i].url
      im.decode().then(() => {
        if (!live) return
        pic.current = { w: im.naturalWidth, h: im.naturalHeight }
        setSrc(list[i].url)
        setTier(i)
        setReady(true)
        performance.mark('hearth-picture-shown')
      }, () => {
        if (!live) return
        if (i + 1 < list.length) load(i + 1)
        else setFailed('copies')
      })
    }
    load(0)
    return () => { live = false }
  }, [list])

  const stageSize = (): Size => {
    const r = box.current!.getBoundingClientRect()
    return turn % 2 ? { w: r.height, h: r.width } : { w: r.width, h: r.height }
  }
  // draw sizes and places the picture now; apply does it on the next
  // frame, so a gesture's many moves cost one layout per frame.
  const draw = useCallback(() => {
    const el = img.current
    if (!el) return
    const v = view.current
    const d = drag.current
    // Drawn at its fitted size, centred; zoom and pan are a transform.
    const f = fitted(pic.current, stageSize())
    el.style.width = `${f.w}px`
    el.style.height = `${f.h}px`
    el.style.transform = `translate(-50%, -50%) translate(${v.x + d.x}px, ${v.y + d.y}px) rotate(${turn * 90}deg) scale(${v.scale})`
  }, [turn])
  const apply = useCallback(() => {
    cancelAnimationFrame(frame.current)
    frame.current = requestAnimationFrame(draw)
  }, [draw])
  const set = useCallback((v: View) => {
    view.current = clamp(v, pic.current, stageSize())
    apply()
    onZoomed(view.current.scale > 1.01)
    // Zoomed past this copy's pixels: the next, sharper one.
    if (ready && tier + 1 < list.length && needsSharper(view.current, pic.current, stageSize(), pic.current, devicePixelRatio)) {
      const im = new Image()
      im.src = list[tier + 1].url
      im.decode().then(() => {
        const old = pic.current
        pic.current = { w: im.naturalWidth, h: im.naturalHeight }
        // The same picture, more pixels: keep what is on screen still.
        view.current = clamp({ ...view.current, scale: view.current.scale * (fitted(old, stageSize()).w / fitted(pic.current, stageSize()).w) }, pic.current, stageSize())
        setSrc(list[tier + 1].url)
        setTier(tier + 1)
        apply()
      }, () => {})
    }
  }, [apply, list, onZoomed, tier, ready]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { set(FIT) }, [turn]) // eslint-disable-line react-hooks/exhaustive-deps
  // A new copy is sized before it is painted, whether or not the browser
  // fires load for an image it already had: in the commit that swaps it
  // in, not a frame later. A frame later the 2048 copy was first drawn at
  // the thumbnail's 256 px (WebKit's frames came about 300 ms apart on
  // a busy test runner). The stage's new size waits for a frame.
  useLayoutEffect(() => {
    cancelAnimationFrame(frame.current)
    draw()
    const ro = new ResizeObserver(() => apply())
    ro.observe(box.current!)
    return () => ro.disconnect()
  }, [src, draw, apply])

  // Handles for the bar's buttons and the keyboard.
  useImperativeHandle(ref, () => ({
    zoom: (k) => set(zoomAt(view.current, view.current.scale * k, 0, 0)),
    fit: () => set(FIT),
  }), [set])

  // Pointer gestures: one finger pans (zoomed) or swipes (fitted), two
  // pinch; two taps close together zoom in or out.
  const pointers = useRef(new Map<number, [number, number]>())
  const gesture = useRef<{ start: View; a0?: [number, number]; b0?: [number, number]; t: number; x0: number; y0: number } | null>(null)
  const lastTap = useRef<{ t: number; x: number; y: number } | null>(null)
  const local = (e: { clientX: number; clientY: number }): [number, number] => {
    const r = box.current!.getBoundingClientRect()
    return [e.clientX - r.left - r.width / 2, e.clientY - r.top - r.height / 2]
  }
  const down = (e: React.PointerEvent) => {
    box.current!.setPointerCapture(e.pointerId)
    pointers.current.set(e.pointerId, local(e))
    const pts = [...pointers.current.values()]
    gesture.current = { start: view.current, t: performance.now(), x0: pts[0][0], y0: pts[0][1], a0: pts[0], b0: pts[1] }
  }
  const move = (e: React.PointerEvent) => {
    if (!pointers.current.has(e.pointerId) || !gesture.current) return
    pointers.current.set(e.pointerId, local(e))
    const g = gesture.current
    const pts = [...pointers.current.values()]
    if (pts.length >= 2 && g.a0 && g.b0) {
      view.current = clamp(pinch(g.start, g.a0, g.b0, pts[0], pts[1]), pic.current, stageSize())
      apply()
    } else if (pts.length === 1) {
      const [x, y] = pts[0]
      if (g.start.scale > 1.01) {
        view.current = clamp({ ...g.start, x: g.start.x + x - g.x0, y: g.start.y + y - g.y0 }, pic.current, stageSize())
      } else {
        // Fitted: the picture follows the finger, to be let go of.
        drag.current = Math.abs(x - g.x0) > Math.abs(y - g.y0) ? { x: x - g.x0, y: 0 } : { x: 0, y: Math.max(0, y - g.y0) }
      }
      apply()
    }
  }
  const up = (e: React.PointerEvent) => {
    const p = pointers.current.get(e.pointerId)
    pointers.current.delete(e.pointerId)
    const g = gesture.current
    if (!g || !p) return
    if (pointers.current.size > 0) {
      // One finger of a pinch lifted: the other carries on as a pan.
      const rest = [...pointers.current.values()][0]
      gesture.current = { start: view.current, t: performance.now(), x0: rest[0], y0: rest[1] }
      return
    }
    gesture.current = null
    const dx = p[0] - g.x0
    const dy = p[1] - g.y0
    const ms = performance.now() - g.t
    drag.current = { x: 0, y: 0 }
    if (g.start.scale <= 1.01 && !g.b0) {
      const s = swipe(dx, dy, ms)
      if (s) {
        onSwipe(s)
        return
      }
    }
    if (Math.hypot(dx, dy) < 10 && ms < 300) {
      const now = performance.now()
      const t = lastTap.current
      if (t && now - t.t < 320 && Math.hypot(p[0] - t.x, p[1] - t.y) < 30) {
        lastTap.current = null
        set(toggle(view.current, pic.current, stageSize(), p[0], p[1]))
        return
      }
      lastTap.current = { t: now, x: p[0], y: p[1] }
    }
    set(view.current)
  }
  const wheel = (e: React.WheelEvent) => {
    const [x, y] = local(e)
    set(zoomAt(view.current, view.current.scale * Math.exp(-e.deltaY * (e.ctrlKey ? 0.01 : 0.002)), x, y))
  }
  // Wheel zoom needs a listener that may prevent the page's own zoom.
  useEffect(() => {
    const el = box.current!
    const stop = (e: WheelEvent) => e.preventDefault()
    el.addEventListener('wheel', stop, { passive: false })
    return () => el.removeEventListener('wheel', stop)
  }, [])

  return (
    <div ref={box} className="viewer-stage pic-stage" onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={up} onWheel={wheel}
      data-ready={ready ? 'true' : undefined} data-tier={tier}>
      {failed === 'all' ? <p role="status">This picture cannot be shown</p> : failed
        ? <img src={urls.content(item.path)} alt={item.name} className="pic" draggable={false} onError={() => setFailed('all')} />
        : src && <img ref={img} src={src} alt={item.name} className={`pic${ready ? '' : ' pic-thumb'}`} draggable={false}
            onLoad={(e) => {
              // The thumbnail's size, only until a real copy is decoded:
              // from then on the decoded size (set where the copy is
              // swapped in) is the truth. Safari fires the thumbnail's load
              // late, after the 2048 copy has replaced it, while the element
              // still reports the thumbnail's 256 pixels; taking that drew a
              // 12 MP photo at 256 px in the middle of the screen.
              if (pic.current.w <= 1) pic.current = { w: e.currentTarget.naturalWidth, h: e.currentTarget.naturalHeight }
              apply()
            }} />}
    </div>
  )
}
