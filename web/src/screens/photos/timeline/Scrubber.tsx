// The scrubber: a strip down the timeline's right edge with the years
// marked where they really are (the layout is exact, so the marks are
// too). Pointing shows the month under the pointer; dragging or a click
// jumps there at once. On a phone it is a handle that appears while the
// timeline scrolls and can be dragged, as phones' galleries have.
import { useEffect, useMemo, useRef, useState, type PointerEvent } from 'react'
import { monthLabel } from '../api'
import { dayAt, type Layout } from './layout'

type Props = {
  layout: Layout
  days: number[]
  top: number
  height: number
  // scroll the timeline to y; active while a drag lasts.
  onScrub: (y: number, active: boolean) => void
}

export function Scrubber({ layout, days, top, height, onScrub }: Props) {
  const track = useRef<HTMLDivElement>(null)
  const [hover, setHover] = useState<{ y: number; label: string } | null>(null)
  const [dragging, setDragging] = useState(false)
  const [awake, setAwake] = useState(false)
  const sleep = useRef<number | undefined>(undefined)
  const total = Math.max(1, layout.height - height)
  const th = track.current?.clientHeight ?? height

  // The handle shows while the timeline moves, then fades.
  useEffect(() => {
    setAwake(true)
    clearTimeout(sleep.current)
    sleep.current = window.setTimeout(() => setAwake(false), 1500)
  }, [top])

  // The years: the first day of each, at its place on the track (made
  // again only when the layout or the track's size changes, not while
  // scrolling).
  const years = useMemo(() => {
    const out: { y: number; label: string }[] = []
    let lastYear = -1
    let lastY = -100
    for (let d = 0; d < days.length; d++) {
      const year = new Date(days[d] * 86400000).getUTCFullYear()
      if (year === lastYear) continue
      lastYear = year
      const y = (Math.min(layout.dayTop[d], total) / total) * th
      if (y - lastY < 18) continue // too close to the one above to read
      out.push({ y, label: String(year) })
      lastY = y
    }
    return out
  }, [layout, days, total, th])

  const at = (clientY: number) => {
    const r = track.current!.getBoundingClientRect()
    // The last few pixels at either end are the very start and end.
    const f = clientY - r.top < 4 ? 0 : r.bottom - clientY < 4 ? 1 : Math.max(0, Math.min(1, (clientY - r.top) / r.height))
    const y = f * total
    return { y, label: monthLabel(days[dayAt(layout, y)] ?? 0), ty: f * r.height }
  }
  const move = (e: PointerEvent) => {
    const p = at(e.clientY)
    setHover({ y: p.ty, label: p.label })
    if (dragging) onScrub(p.y, true)
  }
  const down = (e: PointerEvent) => {
    e.preventDefault()
    track.current!.setPointerCapture(e.pointerId)
    setDragging(true)
    const p = at(e.clientY)
    setHover({ y: p.ty, label: p.label })
    onScrub(p.y, true)
  }
  const up = (e: PointerEvent) => {
    setDragging(false)
    onScrub(at(e.clientY).y, false)
  }
  if (days.length === 0) return null
  const handle = (top / total) * th
  return (
    <div className={`ph-scrubber${dragging ? ' dragging' : ''}${awake || dragging ? ' awake' : ''}`} ref={track}
      onPointerMove={move} onPointerLeave={() => !dragging && setHover(null)} onPointerDown={down} onPointerUp={up} onPointerCancel={up}
      role="scrollbar" aria-orientation="vertical" aria-controls="photos-scroll" aria-valuemin={0} aria-valuemax={100}
      aria-valuenow={Math.round((top / total) * 100)} aria-label="Scrub through the timeline">
      {years.map((y) => <span key={y.label} className="ph-year" style={{ transform: `translateY(${y.y}px)` }}>{y.label}</span>)}
      <span className="ph-handle" style={{ transform: `translateY(${handle}px)` }} />
      {hover && <span className="ph-scrub-label" style={{ transform: `translateY(${hover.y}px)` }}>{hover.label}</span>}
    </div>
  )
}
