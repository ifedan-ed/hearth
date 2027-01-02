// The viewer (docs/photos.md 4.2): opens over the timeline at once with
// the grid picture already on screen, then sharpens to the preview, and
// to the original when zoomed in. Swipe or the arrow keys move between
// photos, a swipe down or Escape closes, a double tap or the wheel
// zooms, a pinch zooms on a phone, and a zoomed picture pans. Videos play
// in place; a Live Photo plays its moment while pressed. The details
// panel says when (with the zone it was taken in), where the file is,
// and what took it.
//
// What can be done with a photo is each side's own: OwnViewer.tsx for
// Hearth's, screens/immich/ImmichViewer.tsx for a person's Immich.
import { useCallback, useEffect, useRef, useState, type PointerEvent, type ReactNode } from 'react'
import { ApiError } from '../../../api/client'
import { Icon } from '../../../ui/icons'
import { IconButton } from '../../../ui/ui'
import { RowMenu, type MenuAction } from '../../../ui/rowmenu'
import { usePhone } from '../../../lib/media'
import { F } from '../api'
import type { Shown, Source } from '../source'
import { lazyScreen } from '../../../shell/modules'

/** What the viewer says of a photo, whichever side it is from. */
export type Facts = {
  name: string; mime: string; takenLocal: string; dateSource?: string; offset?: number; size: number; width: number; height: number; durationMs: number
  cameraMake: string; cameraModel: string; lens: string; exif: Record<string, unknown>
}

/** The photo on screen, for a side's own buttons; d once its details are here. */
export type Seen<D> = { item: Shown; d: D | null; video: boolean; phone: boolean; again: () => void }

type Props<D> = {
  lib: Source
  index: number
  onIndex: (i: number) => void
  onClose: () => void
  details: (id: Shown['id']) => Promise<D>
  // The addresses of the photo's file (its original, a video's stream) and
  // of a Live Photo's video.
  file: (d: D) => string
  live?: (d: D) => string | undefined
  // The details' own parts: a link under the name, more rows after it.
  link?: (d: D) => { href: string; text: string }
  rows?: (d: D) => ReactNode
  // The bar's buttons before and after Details, and More's.
  tools: (seen: Seen<D>) => { first: ReactNode; last: ReactNode; more: MenuAction[] }
  // Something of the side's own is open over it (children): its keys are
  // not the viewer's.
  busy?: boolean
  children?: ReactNode
}

// The details panel, fetched as the viewer opens, beside the details it
// shows: the timeline is drawn without it.
const loadInfo = () => import('./Info')
const Info = lazyScreen(loadInfo)

// Types a browser shows by itself (the original, when zoomed in). HEIC
// only Safari does; elsewhere the preview stays.
const showable = (mime: string) => /^image\/(jpeg|png|gif|webp|avif|bmp)$/.test(mime) || (mime === 'image/heic' && /Safari/.test(navigator.userAgent) && !/Chrome|Android/.test(navigator.userAgent))

export function Viewer<D extends Facts>({ lib, index, onIndex, onClose, details: read, file, live, link, rows, tools, busy, children }: Props<D>) {
  const [item, setItem] = useState(() => lib.at(index))
  const [d, setDetails] = useState<D | null>(null)
  const [info, setInfo] = useState(() => matchMedia('(min-width: 1100px)').matches && localStorage.getItem('photos.info') === '1')
  const [zoom, setZoom] = useState(1)
  const [pan, setPan] = useState({ x: 0, y: 0 })
  const [sharp, setSharp] = useState(false)
  const [playing, setPlaying] = useState(false)
  const [error, setError] = useState('')
  const [more, setMore] = useState<{ x: number; y: number } | null>(null)
  const stage = useRef<HTMLDivElement>(null)

  useEffect(() => { loadInfo().catch(() => {}) }, [])
  const reading = useRef(read)
  reading.current = read
  // The photo at this index: its window may need fetching first.
  useEffect(() => {
    let here = true
    const now = lib.at(index)
    // The same photo in a library read again stays as it is, its zoom and
    // a video playing with it.
    if (!now || now.id !== item?.id || now.key !== item?.key) {
      setZoom(1)
      setPan({ x: 0, y: 0 })
      setSharp(false)
      setPlaying(false)
      setDetails(null)
    }
    setError('')
    setItem(now)
    const go = (it: typeof now) => {
      if (!it) return
      reading.current(it.id).then((d) => here && setDetails(d), (e) => here && setError(e instanceof ApiError ? e.message : 'Could not open the photo'))
    }
    if (now) go(now)
    else lib.load(index).then(() => { if (!here) return; const it = lib.at(index); setItem(it); go(it) }, () => {})
    // The neighbours' previews, ahead.
    for (const j of [index + 1, index - 1]) {
      const n = lib.at(j)
      if (n && !(n.flags & F.video)) new Image().src = lib.src(n, 'preview')
    }
    return () => { here = false }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [lib, index])

  const go = useCallback((d: number) => {
    const j = index + d
    if (j >= 0 && j < lib.count) onIndex(j)
  }, [index, lib, onIndex])

  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if ((e.target as HTMLElement)?.closest?.('input,textarea') || busy || more) return
      if (e.key === 'ArrowRight') go(1)
      else if (e.key === 'ArrowLeft') go(-1)
      else if (e.key === 'Escape') onClose()
      else if (e.key === 'i') toggleInfo()
    }
    addEventListener('keydown', key)
    return () => removeEventListener('keydown', key)
  })

  const toggleInfo = () => setInfo((v) => {
    try { localStorage.setItem('photos.info', v ? '0' : '1') } catch { /* private window */ }
    return !v
  })

  // Gestures: one finger swipes (or pans when zoomed), two pinch.
  const pointers = useRef(new Map<number, { x: number; y: number }>())
  const start = useRef<{ x: number; y: number; t: number; pan: { x: number; y: number }; dist: number; zoom: number } | null>(null)
  const [drag, setDrag] = useState({ x: 0, y: 0 })
  const down = (e: PointerEvent) => {
    if ((e.target as HTMLElement).closest('button,a,video')) return
    stage.current?.setPointerCapture(e.pointerId)
    pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY })
    const ps = [...pointers.current.values()]
    const dist = ps.length === 2 ? Math.hypot(ps[0].x - ps[1].x, ps[0].y - ps[1].y) : 0
    start.current = { x: e.clientX, y: e.clientY, t: performance.now(), pan, dist, zoom }
  }
  const move = (e: PointerEvent) => {
    if (!pointers.current.has(e.pointerId) || !start.current) return
    pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY })
    const ps = [...pointers.current.values()]
    const s = start.current
    if (ps.length === 2 && s.dist > 0) {
      const z = Math.max(1, Math.min(8, (s.zoom * Math.hypot(ps[0].x - ps[1].x, ps[0].y - ps[1].y)) / s.dist))
      setZoom(z)
      if (z > 1.5) setSharp(true)
      return
    }
    const dx = e.clientX - s.x, dy = e.clientY - s.y
    if (zoom > 1) setPan({ x: s.pan.x + dx, y: s.pan.y + dy })
    else setDrag({ x: dx, y: Math.max(0, dy) })
  }
  const up = (e: PointerEvent) => {
    pointers.current.delete(e.pointerId)
    const s = start.current
    if (!s || pointers.current.size > 0) return
    start.current = null
    const dx = e.clientX - s.x, dy = e.clientY - s.y
    setDrag({ x: 0, y: 0 })
    if (zoom > 1) return
    const quick = performance.now() - s.t < 500
    if (Math.abs(dx) > 60 && Math.abs(dx) > Math.abs(dy) && (quick || Math.abs(dx) > innerWidth / 3)) go(dx < 0 ? 1 : -1)
    else if (dy > 90 && dy > Math.abs(dx)) onClose()
  }
  const toggleZoom = () => {
    if (zoom > 1) {
      setZoom(1)
      setPan({ x: 0, y: 0 })
    } else {
      setZoom(2.5)
      setSharp(true)
    }
  }

  const video = item ? (item.flags & F.video) !== 0 : false
  const phone = usePhone()
  const tool = item && tools({ item, d, video, phone, again: () => setItem(lib.at(index)) })
  const moment = d && live?.(d)
  const transform = `translate(${pan.x + drag.x}px, ${pan.y + drag.y}px) scale(${zoom})`
  return (
    <div className={`ph-viewer${info ? ' with-info' : ''}`} role="dialog" aria-modal="true" aria-label="Photo">
      <div className="ph-viewer-bar">
        <IconButton icon="back" label="Back" onClick={onClose} />
        <div className="ph-viewer-title">
          {d && <><span>{when(d)}</span><small>{d.name}</small></>}
        </div>
        <div className="ph-viewer-actions">
          {tool?.first}
          <IconButton icon="info" label="Details" aria-pressed={info} onClick={toggleInfo} />
          {tool?.last}
          {d && <IconButton icon="more" label="More" aria-haspopup="menu"
            onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setMore({ x: r.right - 220, y: r.bottom + 4 }) }} />}
        </div>
      </div>
      <div className="ph-stage" ref={stage} onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={up}
        onDoubleClick={toggleZoom} onWheel={(e) => {
          const z = Math.max(1, Math.min(8, zoom * (e.deltaY < 0 ? 1.15 : 1 / 1.15)))
          setZoom(z)
          if (z === 1) setPan({ x: 0, y: 0 })
          if (z > 1.5) setSharp(true)
        }}>
        {/* (Two quick presses go on twice; they are no double click on the photo.) */}
        {index > 0 && <button type="button" className="ph-nav prev" aria-label="Previous" onClick={() => go(-1)} onDoubleClick={(e) => e.stopPropagation()}><Icon name="chevronLeft" /></button>}
        {index < lib.count - 1 && <button type="button" className="ph-nav next" aria-label="Next" onClick={() => go(1)} onDoubleClick={(e) => e.stopPropagation()}><Icon name="chevron" /></button>}
        {error && <p className="ph-viewer-error">{error}</p>}
        {item && !video && (
          <div className="ph-picture" style={{ transform }}>
            <img className="ph-low" src={lib.src(item, 'grid')} alt="" draggable={false} />
            <img className="ph-high" src={lib.src(item, 'preview')} alt={d?.name ?? ''} draggable={false}
              onLoad={(e) => (e.target as HTMLImageElement).classList.add('in')} />
            {sharp && d && showable(d.mime) && (
              <img className="ph-high ph-orig" src={file(d)} alt="" draggable={false}
                onLoad={(e) => (e.target as HTMLImageElement).classList.add('in')} onError={(e) => ((e.target as HTMLImageElement).style.display = 'none')} />
            )}
            {playing && moment && <video className="ph-live-video" src={moment} autoPlay playsInline onEnded={() => setPlaying(false)} />}
          </div>
        )}
        {item && video && d && (
          <video className="ph-video" src={file(d)} poster={lib.src(item, 'preview')} controls playsInline autoPlay />
        )}
        {moment && (
          <button type="button" className={`ph-live-btn${playing ? ' on' : ''}`} aria-label="Play Live Photo"
            onPointerDown={() => setPlaying(true)} onPointerUp={() => setPlaying(false)} onPointerLeave={() => setPlaying(false)}
            onKeyDown={(e) => { if (e.key === ' ' || e.key === 'Enter') setPlaying(true) }}>
            <Icon name="live" size={18} /> LIVE
          </button>
        )}
      </div>
      {info && d && <Info d={d} video={video} link={link?.(d)} rows={rows?.(d)} onClose={toggleInfo} />}
      {more && tool && <RowMenu at={more} close={() => setMore(null)} actions={tool.more} />}
      {children}
    </div>
  )
}

// The time as it was where the photo was taken (takenLocal), never
// moved into the viewer's own zone.
export const local = (d: Facts) => new Date(d.takenLocal + 'Z')
function when(d: Facts) {
  return local(d).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' })
}
