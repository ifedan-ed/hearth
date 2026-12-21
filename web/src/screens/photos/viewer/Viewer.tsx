// The viewer (docs/photos.md 4.2): opens over the timeline at once with
// the grid picture already on screen, then sharpens to the preview, and
// to the original when zoomed in. Swipe or the arrow keys move between
// photos, a swipe down or Escape closes, a double tap or the wheel
// zooms, a pinch zooms on a phone, and a zoomed picture pans. Videos play
// in place; a Live Photo plays its moment while pressed. The details
// panel says when (with the zone it was taken in), where the file is,
// and what took it. Edit opens Files' picture editor over it (crop,
// turn, straighten, light and colour), which saves by Replace or as a
// copy; with Immich connected, the picture can be sent there.
import { lazy, Suspense, useCallback, useEffect, useRef, useState, type PointerEvent } from 'react'
import { ApiError } from '../../../api/client'
import { Icon } from '../../../ui/icons'
import { IconButton, ask, toast } from '../../../ui/ui'
import { RowMenu } from '../../../ui/rowmenu'
import { Link } from '../../../lib/router'
import { currentBoot } from '../../../lib/boot'
import { usePhone } from '../../../lib/media'
import { can, download, filesApi, P, urls, type Item } from '../../files/fapi'
import { immichApi } from '../../immich/api'
import { F, photosApi, tierURL, type Details, type Library } from '../api'
import { clock } from '../timeline/Timeline'

type Props = {
  lib: Library
  index: number
  onIndex: (i: number) => void
  onClose: () => void
  // The library changed (an action here): the timeline refreshes.
  onChanged: () => void
}

// Types a browser shows by itself (the original, when zoomed in). HEIC
// only Safari does; elsewhere the preview stays.
const Editor = lazy(() => import('../../files/image/Editor'))

// Pictures the editor saves in their own format or as a copy (not
// videos, not RAW).
const editable = (mime: string) => /^image\/(jpeg|png|webp|avif|heic|heif|tiff|bmp|x-ms-bmp)$/i.test(mime)

const showable = (mime: string) => /^image\/(jpeg|png|gif|webp|avif|bmp)$/.test(mime) || (mime === 'image/heic' && /Safari/.test(navigator.userAgent) && !/Chrome|Android/.test(navigator.userAgent))

export function Viewer({ lib, index, onIndex, onClose, onChanged }: Props) {
  const [item, setItem] = useState(() => lib.at(index))
  const [details, setDetails] = useState<Details | null>(null)
  const [info, setInfo] = useState(() => matchMedia('(min-width: 1100px)').matches && localStorage.getItem('photos.info') === '1')
  const [zoom, setZoom] = useState(1)
  const [pan, setPan] = useState({ x: 0, y: 0 })
  const [sharp, setSharp] = useState(false)
  const [playing, setPlaying] = useState(false)
  const [error, setError] = useState('')
  const [editing, setEditing] = useState<Item | null>(null)
  const pendingEdit = useRef(0)
  const [more, setMore] = useState<{ x: number; y: number } | null>(null)
  const stage = useRef<HTMLDivElement>(null)

  // The photo at this index: its window may need fetching first.
  useEffect(() => {
    let live = true
    setZoom(1)
    setPan({ x: 0, y: 0 })
    setSharp(false)
    setPlaying(false)
    setDetails(null)
    setError('')
    const now = lib.at(index)
    setItem(now)
    const go = (it: typeof now) => {
      if (!it) return
      photosApi.details(it.id).then((d) => live && setDetails(d), (e) => live && setError(e instanceof ApiError ? e.message : 'Could not open the photo'))
    }
    if (now) go(now)
    else lib.load(index).then(() => { if (!live) return; const it = lib.at(index); setItem(it); go(it) }, () => {})
    // The neighbours' previews, ahead.
    for (const j of [index + 1, index - 1]) {
      const n = lib.at(j)
      if (n && !(n.flags & F.video)) new Image().src = tierURL(n.id, 'preview', n.key)
    }
    return () => { live = false; pendingEdit.current++ }
  }, [lib, index])

  const go = useCallback((d: number) => {
    const j = index + d
    if (j >= 0 && j < lib.count) onIndex(j)
  }, [index, lib, onIndex])

  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if ((e.target as HTMLElement)?.closest?.('input,textarea') || editing || more) return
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

  const act = async (action: Parameters<typeof photosApi.act>[1], note: string) => {
    if (!item) return
    if (action === 'delete' && !(await ask('Move this photo to the trash?', 'Delete'))) return
    try {
      await photosApi.act([item.id], action)
      toast(note)
      if (action === 'favourite' || action === 'unfavourite') {
        lib.patch(item.id, action === 'favourite' ? F.favourite : 0, action === 'favourite' ? 0 : F.favourite)
        setItem(lib.at(index))
        setDetails((d) => (d ? { ...d, favourite: action === 'favourite' } : d))
      }
      onChanged()
      if (action !== 'favourite' && action !== 'unfavourite') onClose()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    }
  }

  // mark archives or hides the photo (or undoes it): marks are the
  // person's own and never change the file. The viewer closes on it (the
  // photo leaves this view); Undo puts it back.
  const mark = async (action: 'archive' | 'unarchive' | 'hide' | 'unhide', note: string, undo: 'archive' | 'unarchive' | 'hide' | 'unhide') => {
    if (!item) return
    const id = item.id
    try {
      await photosApi.act([id], action)
      toast(note, { label: 'Undo', run: () => void photosApi.act([id], undo).then(onChanged, () => toast('That did not work')) })
      onChanged()
      onClose()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    }
  }

  const edit = async () => {
    if (!details) return
    // A swipe can open a different photo before the permissions arrive.
    const request = ++pendingEdit.current
    try {
      const file = await filesApi.byId(details.id)
      if (request !== pendingEdit.current) return
      if (file.crypt || file.id !== details.id || !editable(file.mime)) {
        toast('Cannot edit this photo. Reopen it and try again.')
        return
      }
      setEditing(file)
    } catch (e) {
      if (request === pendingEdit.current) toast(e instanceof ApiError ? e.message : 'Cannot open the editor')
    }
  }
  const toImmich = async () => {
    if (!details) return
    try {
      const r = await immichApi.send(details.id)
      toast(r.already ? 'Already in Immich' : 'Sent to Immich')
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Not sent to Immich')
    }
  }
  const immich = !!currentBoot()?.immichSend

  const fav = item ? (item.flags & F.favourite) !== 0 : false
  const video = item ? (item.flags & F.video) !== 0 : false
  const d = details
  const canEdit = !!d && !video && editable(d.mime) && !!currentBoot()?.pictures
  // On a phone the bar holds the date and five buttons; Download goes to More.
  const phone = usePhone()
  const transform = `translate(${pan.x + drag.x}px, ${pan.y + drag.y}px) scale(${zoom})`
  return (
    <div className={`ph-viewer${info ? ' with-info' : ''}`} role="dialog" aria-modal="true" aria-label="Photo">
      <div className="ph-viewer-bar">
        <IconButton icon="back" label="Back" onClick={onClose} />
        <div className="ph-viewer-title">
          {d && <><span>{when(d)}</span><small>{d.name}</small></>}
        </div>
        <div className="ph-viewer-actions">
          <IconButton icon={fav ? 'starFilled' : 'star'} label={fav ? 'Remove from favourites' : 'Add to favourites'}
            onClick={() => act(fav ? 'unfavourite' : 'favourite', fav ? 'Removed from favourites' : 'Added to favourites')} />
          {canEdit && <IconButton icon="editImage" label="Edit" onClick={() => void edit()} />}
          <IconButton icon="info" label="Details" aria-pressed={info} onClick={toggleInfo} />
          {d && !phone && <IconButton icon="download" label="Download" onClick={() => download(urls.content(d.path, true))} />}
          {d?.editable && <IconButton icon="trash" label="Delete" onClick={() => act('delete', 'Moved to the trash')} />}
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
        {index > 0 && <button type="button" className="ph-nav prev" aria-label="Previous" onClick={() => go(-1)}><Icon name="chevronLeft" /></button>}
        {index < lib.count - 1 && <button type="button" className="ph-nav next" aria-label="Next" onClick={() => go(1)}><Icon name="chevron" /></button>}
        {error && <p className="ph-viewer-error">{error}</p>}
        {item && !video && (
          <div className="ph-picture" style={{ transform }}>
            <img className="ph-low" src={tierURL(item.id, 'grid', item.key)} alt="" draggable={false} />
            <img className="ph-high" src={tierURL(item.id, 'preview', item.key)} alt={d?.name ?? ''} draggable={false}
              onLoad={(e) => (e.target as HTMLImageElement).classList.add('in')} />
            {sharp && d && showable(d.mime) && (
              <img className="ph-high ph-orig" src={urls.content(d.path)} alt="" draggable={false}
                onLoad={(e) => (e.target as HTMLImageElement).classList.add('in')} onError={(e) => ((e.target as HTMLImageElement).style.display = 'none')} />
            )}
            {playing && d?.livePath && <video className="ph-live-video" src={urls.content(d.livePath)} autoPlay playsInline onEnded={() => setPlaying(false)} />}
          </div>
        )}
        {item && video && d && (
          <video className="ph-video" src={urls.content(d.path)} poster={tierURL(item.id, 'preview', item.key)} controls playsInline autoPlay />
        )}
        {d?.livePath && (
          <button type="button" className={`ph-live-btn${playing ? ' on' : ''}`} aria-label="Play Live Photo"
            onPointerDown={() => setPlaying(true)} onPointerUp={() => setPlaying(false)} onPointerLeave={() => setPlaying(false)}
            onKeyDown={(e) => { if (e.key === ' ' || e.key === 'Enter') setPlaying(true) }}>
            <Icon name="live" size={18} /> LIVE
          </button>
        )}
      </div>
      {info && d && (
        <aside className="ph-info" aria-label="Details">
          <header>
            <h2>Details</h2>
            <IconButton icon="x" label="Close details" onClick={toggleInfo} />
          </header>
          <dl>
            <Row icon="calendar" label={longWhen(d)} sub={zone(d)} />
            <Row icon={video ? 'video' : 'image'} label={d.name} sub={[size(d.size), d.width && d.height ? `${d.width} × ${d.height}` : '', video ? clock(d.durationMs) : ''].filter(Boolean).join(' · ')}
              link={{ href: '/files' + folderOf(d.path) + '?view=list&select=' + d.id, text: folderOf(d.path) }} />
            {(d.cameraMake || d.cameraModel) && <Row icon="camera" label={[d.cameraMake, d.cameraModel].filter(Boolean).join(' ')} sub={[d.lens, exposure(d.exif)].filter(Boolean).join(' · ')} />}
          </dl>
        </aside>
      )}
      {more && item && <RowMenu at={more} close={() => setMore(null)} actions={[
        (item.flags & F.archived)
          ? { label: 'Unarchive', icon: 'unarchive', run: () => void mark('unarchive', 'Unarchived', 'archive') }
          : { label: 'Archive', icon: 'archive', run: () => void mark('archive', 'Archived', 'unarchive') },
        (item.flags & F.hidden)
          ? { label: 'Unhide', icon: 'eye', run: () => void mark('unhide', 'No longer hidden', 'hide') }
          : { label: 'Hide', icon: 'hidden', run: () => void mark('hide', 'Hidden', 'unhide') },
        { label: 'Edit', icon: 'editImage', hidden: !canEdit, run: () => void edit() },
        { label: 'Download', icon: 'download', hidden: !phone || !d, run: () => d && download(urls.content(d.path, true)) },
        { label: 'Send to Immich', icon: 'upload', hidden: !immich, run: () => void toImmich() },
      ]} />}
      {editing && (
        <Suspense fallback={null}>
          <Editor item={editing} writable={can(editing, P.update)} onClose={() => setEditing(null)}
            onSaved={() => { setEditing(null); onChanged() }} />
        </Suspense>
      )}
    </div>
  )
}

function Row({ icon, label, sub, link }: { icon: Parameters<typeof Icon>[0]['name']; label: string; sub?: string; link?: { href: string; text: string } }) {
  return (
    <div className="ph-info-row">
      <Icon name={icon} size={20} />
      <div>
        <dt>{label}</dt>
        {sub && <dd>{sub}</dd>}
        {link && <dd><Link href={link.href}>{link.text}</Link></dd>}
      </div>
    </div>
  )
}

// The time as it was where the photo was taken (takenLocal), never
// moved into the viewer's own zone.
const local = (d: Details) => new Date(d.takenLocal + 'Z')
function when(d: Details) {
  return local(d).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' })
}
function longWhen(d: Details) {
  return local(d).toLocaleString(undefined, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric', hour: 'numeric', minute: '2-digit', timeZone: 'UTC' })
}
function zone(d: Details) {
  if (d.dateSource === 'file') return 'Date from the file'
  if (d.offset === undefined || d.offset === null) return ''
  const o = d.offset
  const sign = o < 0 ? '−' : '+'
  const a = Math.abs(o)
  return `UTC${sign}${Math.floor(a / 60)}${a % 60 ? ':' + String(a % 60).padStart(2, '0') : ''}`
}
function size(n: number) {
  if (n < 1024 * 1024) return `${Math.max(1, Math.round(n / 1024))} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}
function folderOf(p: string) {
  return p.slice(0, p.lastIndexOf('/')) || '/'
}
function exposure(x: Record<string, unknown> | undefined | null) {
  if (!x) return ''
  const parts = []
  if (x.exposure) parts.push(`${x.exposure} s`)
  if (x.fNumber) parts.push(`ƒ/${x.fNumber}`)
  if (x.iso) parts.push(`ISO ${x.iso}`)
  if (x.focalLength) parts.push(`${x.focalLength} mm`)
  return parts.join(' · ')
}
