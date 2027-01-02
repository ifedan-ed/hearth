// The timeline (docs/photos.md 4.1, 10): every photo of a view in justified
// rows under day headings, drawn from the spine at once and virtualised:
// only the rows near the screen exist in the page (a few hundred tiles at
// most, whatever the library's size), each tile placed absolutely from the
// layout.
//
// Pictures come in tiers: a tile shows its ThumbHash as soon as its
// window's data is here, then the grid picture. While the person flings or
// drags the scrubber, nothing is fetched (tiles keep their average colour)
// and requests resume when movement slows, so a jump across ten years
// fetches one screen of pictures, not ten years of them.
//
// Selecting is ui/selection's, as in every list: the round check on a
// tile's corner (on hover; on every tile while selecting), press and hold
// on a phone, Ctrl and Shift, the keyboard (the arrows follow the
// justified rows). The keys are the photos' places in the timeline, so a
// range or "all" needs no window loaded.
import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../../ui/icons'
import { SelectMark, type SelectionApi } from '../../../ui/selection'
import { useUsable } from '../../../lib/usable'
import { F, dayLabel } from '../api'
import type { Shown, Source } from '../source'
import { dayAt, layout, rowAt, type Layout } from './layout'
import { Scrubber } from './Scrubber'
import { thumbHashAverage, thumbHashURL, decodeB64 } from './thumbhash'

// Sizes: the plan's target row heights (220 px desktop, 110 px phone).
const PHONE = 600
// On a wide screen the scrubber's strip (48 px) is kept clear of photos;
// on a phone it is a thin handle over them.
// (sections without a heading keep no room for one).
const opts = (width: number, heads: boolean) => width < PHONE
  ? { width, target: 110, gap: 2, heading: heads ? 40 : 0, padding: 0 }
  : { width: width - 44, target: 220, gap: 4, heading: heads ? 48 : 0, padding: 4 }

// How far beyond the screen rows are drawn (screens above and below).
const ABOVE = 1, BELOW = 1.5
// Pixels a millisecond above which a scroll counts as a fling.
const FAST = 2.5
// The most tiles ever in the page (the plan's 350).
export const MAX_TILES = 350

type Props = {
  lib: Source
  // How a section's heading reads (a day, unless told otherwise), and a
  // photo's name where the section's is not enough.
  head?: (day: number) => string
  name?: (it: Shown) => string
  // open the viewer at photo i.
  onOpen: (i: number) => void
  // The library is an older one: its parent reads it again.
  onStale?: () => void
  sel: SelectionApi<number>
  // Tells the parent the layout: scrolling a photo into view (the
  // viewer's, when it closes; the keyboard's) and where an arrow key goes.
  scrollToRef?: { current: ((i: number) => void) | null }
  stepRef?: { current: ((i: number, key: string) => number) | null }
}

export function Timeline({ lib, head = cachedDayLabel, name, onOpen, onStale, sel, scrollToRef, stepRef }: Props) {
  const scroller = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(0)
  const [view, setView] = useState({ top: 0, height: 0 })
  const [fast, setFast] = useState(false)
  // tick re-renders when windows arrive.
  const [, setTick] = useState(0)
  const loaded = useRef(new Set<Shown['id']>())
  const last = useRef<{ t: number; y: number }>({ t: 0, y: 0 })
  const slow = useRef<number | undefined>(undefined)
  const scrubbing = useRef(false)

  useLayoutEffect(() => {
    const el = scroller.current
    if (!el) return
    const measure = () => {
      setWidth(el.clientWidth)
      setView({ top: el.scrollTop, height: el.clientHeight })
    }
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const days = lib.spine.days
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const lay: Layout | null = useMemo(() => width > 0 ? layout(lib.spine.counts, lib.shapes, opts(width, days.length > 0)) : null, [lib, lib.rev, width])
  // Shapes corrected above the screen move what is on it: it is put back
  // before it is drawn.
  const was = useRef(lay)
  // The photos that were drawn with their data before this drawing.
  const had = useRef<ReadonlySet<number>>(new Set())
  useLayoutEffect(() => {
    const el = scroller.current, old = was.current
    was.current = lay
    if (!el || !old || !lay || !lib.keep) return
    // At the timeline's end a shorter layout has already pulled the screen
    // up: where it was is what counts.
    const top = el.scrollTop >= el.scrollHeight - el.clientHeight - 1 ? Math.max(el.scrollTop, last.current.y) : el.scrollTop
    el.scrollTop = lib.keep(old, lay, top, el.clientHeight, had.current)
    last.current.y = el.scrollTop
    setView({ top: el.scrollTop, height: el.clientHeight })
  }, [lay, lib])

  // settle takes the timeline as slow again once nothing has moved a while.
  const settle = useCallback(() => {
    clearTimeout(slow.current)
    slow.current = window.setTimeout(() => setFast(false), 120)
  }, [])

  // Scrolling: where the screen is, and whether it is moving fast.
  const onScroll = useCallback(() => {
    const el = scroller.current
    if (!el) return
    const now = performance.now()
    // Nothing when it was put back by the layout, not moved.
    const moved = Math.abs(el.scrollTop - last.current.y)
    const v = moved / Math.max(1, now - last.current.t)
    last.current = { t: now, y: el.scrollTop }
    if (v > FAST || (scrubbing.current && moved)) setFast(true)
    settle()
    setView({ top: el.scrollTop, height: el.clientHeight })
  }, [settle])

  if (scrollToRef) {
    scrollToRef.current = (i: number) => {
      const el = scroller.current
      if (!el || !lay || i < 0 || i >= lay.y.length) return
      const y = lay.y[i]
      if (y < el.scrollTop || y + lay.h[i] > el.scrollTop + el.clientHeight) el.scrollTop = Math.max(0, y - el.clientHeight / 3)
    }
  }
  if (stepRef) stepRef.current = (i, key) => (lay ? stepIn(lay, i, key) : i)

  // The rows near the screen.
  let first = 0, end = 0
  if (lay && lay.rows > 0) {
    const r0 = rowAt(lay, view.top - ABOVE * view.height)
    const r1 = Math.min(lay.rows - 1, rowAt(lay, view.top + (1 + BELOW) * view.height))
    first = lay.rowStart[r0]
    end = lay.rowStart[r1 + 1]
    if (end - first > MAX_TILES) {
      // A very short row height (a narrow phone with many squares): keep
      // the rows nearest the screen.
      const mid = lay.rowStart[rowAt(lay, view.top)]
      first = Math.max(first, mid - Math.floor(MAX_TILES * 0.3))
      end = Math.min(end, first + MAX_TILES)
    }
  }

  // Fetch the windows the tiles near the screen need, once movement
  // slows; one that did not come, again after a moment.
  const [retry, setRetry] = useState(0)
  useEffect(() => {
    if (fast || end <= first) return
    let live = true
    // One fetch brings many photos: each is waited for once.
    const wants = new Set<Promise<unknown>>()
    for (let i = first; i < end; i++) if (!lib.window(i)) wants.add(lib.load(i))
    let t: number | undefined
    for (const p of wants) p.then((w) => {
      if (!live) return
      if (w) setTick((t) => t + 1)
      else if (w === null) onStale?.()
    }, () => {
      if (live) t ??= window.setTimeout(() => setRetry((n) => n + 1), 3000)
    })
    return () => { live = false; clearTimeout(t) }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [lib, first, end, fast, retry])

  useUsable(lay !== null)

  // Stable for every tile, so a tile whose own props did not change is
  // not drawn again while scrolling (Tile is memoised).
  const markLoaded = useCallback((id: Shown['id']) => { loaded.current.add(id) }, [])
  const { toggle, extendTo, setMany } = sel
  const pick = useCallback((i: number, shift: boolean) => (shift ? extendTo(i) : toggle(i)), [toggle, extendTo])

  const tiles = [], here = new Set<number>()
  if (lay) for (let i = first; i < end; i++) {
    const d = lib.at(i)
    if (d) here.add(i)
    tiles.push(
      <Tile key={i} i={i} x={lay.x[i]} y={lay.y[i]} w={lay.w[i]} h={lay.h[i]} id={d?.id ?? 0} src={d ? lib.src(d, 'grid') : ''} hash={d?.hash ?? ''}
        flags={d?.flags ?? 0} duration={d?.duration ?? 0} label={d ? name?.(d) ?? labelOf(d.flags, days[dayOfIndex(lay, i)]) : 'Photo'}
        near={lay.y[i] < view.top + view.height && lay.y[i] + lay.h[i] > view.top}
        fast={fast && !(d && loaded.current.has(d.id))} selected={sel.keys.has(i)} focused={sel.focus === i}
        onLoaded={markLoaded} onOpen={onOpen} onPick={pick} />,
    )
  }
  useLayoutEffect(() => { had.current = here })
  // Day headings near the screen.
  const heads = []
  if (lay && days.length) {
    const d0 = dayAt(lay, view.top - ABOVE * view.height)
    const d1 = dayAt(lay, view.top + (1 + BELOW) * view.height)
    for (let d = d0; d <= d1; d++) {
      const start = lay.dayStart[d], stop = d + 1 < lay.dayStart.length ? lay.dayStart[d + 1] : lib.count
      const title = head(days[d])
      const all = () => Array.from({ length: stop - start }, (_, k) => start + k)
      const allSel = stop > start && sel.keys.size >= stop - start && all().every((k) => sel.keys.has(k))
      heads.push(
        <div key={'d' + d} className="ph-day" style={{ transform: `translateY(${lay.dayTop[d]}px)` }}>
          <h3>{title}</h3>
          <button type="button" className={`ph-day-check${allSel ? ' on' : ''}`} aria-pressed={allSel}
            aria-label={`${allSel ? 'Unselect' : 'Select'} ${title}`}
            onClick={() => setMany(all(), !allSel)}>
            <Icon name="check" size={16} />
          </button>
        </div>,
      )
    }
  }
  return (
    <div className="ph-timeline">
      <div className="ph-scroll" onScroll={onScroll} data-testid="photos-scroll" role="grid" aria-label="Photos"
        {...sel.listProps} ref={(el) => { scroller.current = el; sel.listProps.ref(el) }}>
        <div className="ph-canvas" style={{ height: lay?.height ?? 0 }}>
          {heads}
          {tiles}
        </div>
      </div>
      {lay && <Scrubber layout={lay} days={days} top={view.top} height={view.height} onScrub={(y, active) => {
        scrubbing.current = active
        if (y === null || !scroller.current) return
        if (active) setFast(true)
        scroller.current.scrollTop = y
        // A place it is at already sends no scroll.
        settle()
      }} />}
    </div>
  )
}

type TileProps = {
  i: number; x: number; y: number; w: number; h: number
  id: Shown['id']; src: string; hash: string; flags: number; duration: number; label: string
  // fast: a fling is on and this tile's picture has not been seen: draw
  // its average colour and fetch nothing.
  fast: boolean; selected: boolean
  // near: on screen now, so its picture is fetched before those around it.
  near: boolean
  // focused: the keyboard's tile (the one in the tab order).
  focused: boolean
  onLoaded: (id: Shown['id']) => void
  onOpen: (i: number) => void
  onPick: (i: number, shift: boolean) => void
}

// A picture still on its way when its tile goes is given up: browsers
// finish them otherwise, and the pictures of the place jumped to wait
// behind those of the place left.
const letGo = (img: HTMLImageElement | null) => () => img?.removeAttribute('src')

// Tile is one photo in the timeline, drawn only when its own props change.
// It is a row of the selection (data-sel-index): a click on it opens the
// photo, and the list's handlers (ui/selection) turn Ctrl, Shift, a hold
// and taps while selecting into selecting.
const Tile = memo(function Tile({ i, x, y, w, h, id, src, hash, flags, duration, label, fast, near, selected, focused, onLoaded, onOpen, onPick }: TileProps) {
  const bg = hash ? (fast ? { backgroundColor: thumbHashAverage(decodeB64Cached(hash)) } : { backgroundImage: `url(${thumbHashURL(hash)})` }) : undefined
  return (
    <div className={`ph-tile${selected ? ' selected' : ''}`} data-index={i} data-sel-index={i} role="row" aria-selected={selected} aria-label={label}
      tabIndex={focused ? 0 : -1} style={{ transform: `translate(${x}px,${y}px)`, width: w, height: h }}>
      <div className="ph-pic" style={bg}>
        {id !== 0 && !fast && (
          <img key={src} ref={letGo} src={src} alt="" decoding="async" fetchPriority={near ? 'high' : 'low'} draggable={false}
            onLoad={(e) => { onLoaded(id); (e.target as HTMLImageElement).classList.add('in') }}
            onError={(e) => { (e.target as HTMLImageElement).style.display = 'none' }} />
        )}
      </div>
      <button type="button" className="ph-open" tabIndex={-1} aria-label={label} onClick={() => onOpen(i)} />
      <SelectMark on={selected} tab={focused} label={label} round className="ph-check" onPick={(shift) => onPick(i, shift)} />
      {id !== 0 && <Marks flags={flags} duration={duration} />}
    </div>
  )
})

// Marks on a tile: a video's length, Live, a RAW beside it, a favourite.
function Marks({ flags, duration }: { flags: number; duration: number }) {
  return (
    <>
      {flags & F.video ? <span className="ph-mark ph-duration"><Icon name="play" size={14} />{duration > 0 && clock(duration)}</span> : null}
      {flags & F.live ? <span className="ph-mark ph-live" title="Live Photo">LIVE</span> : null}
      {flags & F.raw ? <span className="ph-mark ph-raw" title="RAW and JPEG">RAW</span> : null}
      {flags & F.favourite ? <span className="ph-fav"><Icon name="starFilled" size={16} /></span> : null}
    </>
  )
}

export function clock(ms: number): string {
  const s = Math.round(ms / 1000)
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), r = s % 60
  return (h ? `${h}:${String(m).padStart(2, '0')}` : String(m)) + ':' + String(r).padStart(2, '0')
}

function labelOf(flags: number, day: number): string {
  return `${flags & F.video ? 'Video' : 'Photo'}, ${cachedDayLabel(day)}`
}

// Day names are asked for every tile on every frame; formatting a date is
// not free, so each day's name is made once; Today and Yesterday are other
// days after midnight.
const dayNames = new Map<number, string>()
let midnight = 0
function cachedDayLabel(day: number): string {
  if (Date.now() >= midnight) {
    dayNames.clear()
    midnight = new Date().setHours(24, 0, 0, 0)
  }
  let s = dayNames.get(day)
  if (s === undefined) {
    s = dayLabel(day)
    dayNames.set(day, s)
    if (dayNames.size > 5000) dayNames.delete(dayNames.keys().next().value!)
  }
  return s
}

function dayOfIndex(lay: Layout, i: number): number {
  let lo = 0, hi = lay.dayStart.length - 1
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1
    if (lay.dayStart[mid] <= i) lo = mid
    else hi = mid - 1
  }
  return lo
}

// The average colour needs the bytes; decode each hash once.
const bytes = new Map<string, Uint8Array>()
function decodeB64Cached(b64: string): Uint8Array {
  let b = bytes.get(b64)
  if (!b) {
    b = decodeB64(b64)
    bytes.set(b64, b)
    if (bytes.size > 3000) bytes.delete(bytes.keys().next().value!)
  }
  return b
}

// stepIn is where an arrow key goes from photo i in the justified rows:
// left and right are the next and previous photo; up and down the photo
// in the row above or below whose middle is nearest this one's.
export function stepIn(lay: Layout, i: number, key: string): number {
  if (key === 'ArrowLeft') return i - 1
  if (key === 'ArrowRight') return i + 1
  let lo = 0, hi = lay.rows - 1
  while (lo < hi) {
    const m = (lo + hi + 1) >> 1
    if (lay.rowStart[m] <= i) lo = m
    else hi = m - 1
  }
  const r = lo
  const to = key === 'ArrowUp' ? r - 1 : r + 1
  if (to < 0 || to >= lay.rows) return i
  const mid = lay.x[i] + lay.w[i] / 2
  let best = lay.rowStart[to], dist = Infinity
  for (let j = lay.rowStart[to]; j < lay.rowStart[to + 1]; j++) {
    const d = Math.abs(lay.x[j] + lay.w[j] / 2 - mid)
    if (d < dist) { dist = d; best = j }
  }
  return best
}
