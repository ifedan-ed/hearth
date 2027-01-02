// The day and week views: a column of hours per day, events placed by
// time (side by side when they overlap), all-day and multi-day events in
// a row above. Events move by dragging, change length by their bottom
// edge, and dragging over empty time makes a new one. On a touch screen a
// press-and-hold picks an event up, so a plain swipe still scrolls.
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type PointerEvent as RPointerEvent } from 'react'
import type { Ctx } from './Calendar'
import { eventColours, type Occ } from './capi'
import { MIN_MINUTES, movedOccurrence, placeDay, placeLanes, snap, type Placed, type Timed } from './layout'
import { addDays, dayOf, daysBetween, dayStart, formatDay, hourLabel, instantOf, parseDay, time, wallAt } from './tz'

type Drag = {
  occ?: Occ
  mode: 'move' | 'resize' | 'create' | 'allday'
  x0: number
  y0: number
  day0: number // column the pointer started in
  min0: number // minute the pointer started at (create)
  days: number
  minutes: number
  moved: boolean
  touch: boolean
  armed: boolean // touch: held long enough to drag
}

const HOLD_MS = 350

export function TimeGrid({ ctx, first, count, events, phone }: { ctx: Ctx; first: string; count: number; events: Occ[]; phone: boolean }) {
  const hour = phone ? 44 : 48
  const days = useMemo(() => Array.from({ length: count }, (_, i) => addDays(first, i)), [first, count])
  const starts = useMemo(() => days.map((d) => dayStart(d, ctx.tz)).concat(dayStart(addDays(first, count), ctx.tz)), [days, first, count, ctx.tz])
  const body = useRef<HTMLDivElement>(null)
  const cols = useRef<HTMLDivElement>(null)
  const allRow = useRef<HTMLDivElement>(null)
  const [drag, setDrag] = useState<Drag | null>(null)
  const dragRef = useRef<Drag | null>(null)
  const hold = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const [now, setNow] = useState(Date.now())

  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 60_000)
    return () => clearInterval(t)
  }, [])

  // Start scrolled to the working day (or the current time when today is
  // shown), before the first paint so nothing jumps.
  useLayoutEffect(() => {
    const el = body.current
    if (!el) return
    const w = wallAt(Date.now(), ctx.tz)
    const h = days.includes(ctx.today) ? Math.max(0, w.h - 1.5) : 7.5
    el.scrollTop = h * hour
    // Only when the days change, not on every event update.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [first, count, hour])

  // While a touch drag runs, the page must not scroll under the finger.
  useEffect(() => {
    const el = body.current
    if (!el) return
    const stop = (e: TouchEvent) => {
      if (dragRef.current?.armed) e.preventDefault()
    }
    el.addEventListener('touchmove', stop, { passive: false })
    return () => el.removeEventListener('touchmove', stop)
  }, [])

  const update = (d: Drag | null) => {
    dragRef.current = d
    setDrag(d)
  }

  // Shown is the events with the one being dragged at its new place.
  const shown = useMemo(() => {
    const d = drag
    if (!d?.occ || !d.moved || (d.mode !== 'move' && d.mode !== 'resize' && d.mode !== 'allday')) return events
    return events.map((o) => o === d.occ
      ? movedOccurrence(o, { days: d.days, minutes: d.minutes, resize: d.mode === 'resize' }, ctx.tz)
      : o)
  }, [events, drag, ctx.tz])

  // Split into the all-day row and each day's timed events.
  const { lanes, perDay, laneCount } = useMemo(() => {
    const spans: { item: Occ; from: number; to: number }[] = []
    const perDay: Timed<Occ>[][] = days.map(() => [])
    for (const o of shown) {
      const s = Date.parse(o.start), e = Date.parse(o.end)
      if (o.allDay && o.day && o.endDay) {
        spans.push({ item: o, from: daysBetween(first, o.day), to: daysBetween(first, o.endDay) - 1 })
        continue
      }
      if (e - s >= 86_400_000) {
        const sd = dayOf(wallAt(s, ctx.tz)), ed = dayOf(wallAt(e - 1, ctx.tz))
        spans.push({ item: o, from: daysBetween(first, sd), to: daysBetween(first, ed) })
        continue
      }
      for (let i = 0; i < days.length; i++) {
        // (One of no length at midnight is in the day it begins.)
        if ((e <= starts[i] && s !== starts[i]) || s >= starts[i + 1]) continue
        const sm = s <= starts[i] ? 0 : minutesOf(s, ctx.tz)
        const em = e >= starts[i + 1] ? 1440 : minutesOf(e, ctx.tz)
        perDay[i].push({ item: o, start: sm, end: Math.max(em, sm) })
      }
    }
    const lanes = placeLanes(spans, days.length)
    return { lanes, perDay: perDay.map((p) => placeDay(p)), laneCount: lanes.reduce((n, l) => Math.max(n, l.lane + 1), 0) }
  }, [shown, days, starts, first, ctx.tz])

  // colAt is the day column under a pointer x.
  const colAt = (x: number, el: HTMLElement | null) => {
    const r = el?.getBoundingClientRect()
    if (!r) return 0
    return Math.max(0, Math.min(count - 1, Math.floor(((x - r.left) / r.width) * count)))
  }
  const minuteAt = (y: number) => {
    const r = cols.current!.getBoundingClientRect()
    return Math.max(0, Math.min(1440, ((y - r.top) / hour) * 60))
  }

  const begin = (e: RPointerEvent, d: Omit<Drag, 'x0' | 'y0' | 'days' | 'minutes' | 'moved' | 'touch' | 'armed'>) => {
    if (e.button !== 0) return
    const touch = e.pointerType === 'touch'
    ;(e.currentTarget as HTMLElement).setPointerCapture?.(e.pointerId)
    update({ ...d, x0: e.clientX, y0: e.clientY, days: 0, minutes: 0, moved: false, touch, armed: !touch })
    clearTimeout(hold.current)
    if (touch && d.mode !== 'create') {
      hold.current = setTimeout(() => {
        const cur = dragRef.current
        if (cur && !cur.moved) {
          update({ ...cur, armed: true })
          navigator.vibrate?.(10)
        }
      }, HOLD_MS)
    }
  }

  const onMove = (e: RPointerEvent) => {
    const d = dragRef.current
    if (!d) return
    const dist = Math.hypot(e.clientX - d.x0, e.clientY - d.y0)
    if (!d.armed) {
      // A touch that moves before the hold is a scroll: let it go.
      if (dist > 8) {
        clearTimeout(hold.current)
        update(null)
      }
      return
    }
    if (!d.moved && dist < 4) return
    const el = d.mode === 'allday' ? allRow.current : cols.current
    const days = colAt(e.clientX, el) - d.day0
    if (d.mode === 'allday') {
      if (d.moved && days === d.days) return
      update({ ...d, moved: true, days })
      return
    }
    if (d.mode === 'create') {
      update({ ...d, moved: true, days: 0, minutes: snap(minuteAt(e.clientY)) })
      return
    }
    const minutes = snap(((e.clientY - d.y0) / hour) * 60)
    if (d.moved && minutes === d.minutes && (d.mode === 'resize' || days === d.days)) return
    update({ ...d, moved: true, days: d.mode === 'resize' ? 0 : days, minutes })
  }

  const onUp = (e: RPointerEvent) => {
    clearTimeout(hold.current)
    const d = dragRef.current
    update(null)
    if (!d) return
    if (d.mode === 'create') {
      const day = days[d.day0]
      let a = d.min0, b = d.moved ? d.minutes : d.min0 + 60
      if (b < a) [a, b] = [b, a]
      if (b - a < 15) b = a + 30
      if (d.touch && d.moved) return
      a = Math.min(a, 1425)
      b = Math.min(b, 1440)
      const at = (m: number) => instantOf({ ...parseDay(day), h: Math.floor(m / 60), mi: m % 60, s: 0 }, ctx.tz)
      const start = at(a), end = b === 1440 ? starts[d.day0 + 1] : at(b)
      // The clock jumps over the selected start. When both readings
      // collapse, retain the length the person selected on the grid.
      ctx.create({ kind: 'new', start, end: end > start ? end : start + (b - a) * 60_000, allDay: false })
      return
    }
    if (!d.occ) return
    if (!d.moved) {
      if (d.touch && d.armed) return // held without moving: nothing
      ctx.open(d.occ)
      return
    }
    void e
    ctx.move(d.occ, { days: d.days, minutes: d.mode === 'allday' ? 0 : d.minutes, resize: d.mode === 'resize' })
  }

  const cancel = () => {
    clearTimeout(hold.current)
    update(null)
  }

  const createAllDay = (i: number) => ctx.create({ kind: 'new', start: starts[i], end: starts[i + 1], allDay: true, day: days[i], endDay: days[i + 1] ?? addDays(days[i], 1) })

  const creating = drag?.mode === 'create' && drag.moved ? drag : null
  const nowMin = minutesOf(now, ctx.tz)
  const todayIdx = days.indexOf(ctx.today)
  const gridCols = { gridTemplateColumns: `repeat(${count}, minmax(0, 1fr))` }

  return (
    <div className={`tg${count === 1 ? ' tg-day' : ''}`} onPointerMove={onMove} onPointerUp={onUp} onPointerCancel={cancel}>
      <div className="tg-head">
        <div className="tg-gutter" />
        <div className="tg-days" style={gridCols}>
          {days.map((d) => (
            <div key={d} className={`tg-dayname${d === ctx.today ? ' today' : ''}`}>
              <span>{formatDay(d, { weekday: phone && count > 1 ? 'narrow' : 'short' })}</span>
              <strong>{parseDay(d).d}</strong>
            </div>
          ))}
        </div>
      </div>
      <div className="tg-allday">
        <div className="tg-gutter muted">All day</div>
        <div ref={allRow} className="tg-allrow" style={{ ...gridCols, minHeight: Math.max(1, laneCount) * 24 + 6 }}>
          {days.map((d, i) => (
            <button key={d} className="tg-allcell" aria-label={`New all-day event on ${formatDay(d, { weekday: 'long', day: 'numeric', month: 'long' })}`}
              style={{ gridColumn: i + 1, gridRow: `1 / span ${Math.max(1, laneCount)}` }} onClick={() => createAllDay(i)} />
          ))}
          {lanes.map((l) => {
            const o = l.item
            const bg = ctx.colorOf(o)
            const label = `${o.title}, ${o.allDay ? 'all day' : time(Date.parse(o.start), ctx.tz)}`
            return (
              <button key={`${o.calendarId}/${o.uri}/${o.recurrenceId ?? ''}`} className={`ev ev-bar ${stateClass(o)}${l.clippedStart ? ' cut-start' : ''}${l.clippedEnd ? ' cut-end' : ''}`}
                style={{ gridColumn: `${l.from + 1} / ${l.to + 2}`, gridRow: l.lane + 1, ...fill(l.item, bg) }} aria-label={label}
                onPointerDown={(e) => ctx.writable(o) ? begin(e, { occ: o, mode: 'allday', day0: colAt(e.clientX, allRow.current), min0: 0 }) : undefined}
                onClick={(e) => { if (!ctx.writable(o) || e.detail === 0) ctx.open(o) }}>
                <span className="ev-title">{o.title}</span>
              </button>
            )
          })}
        </div>
      </div>
      <div ref={body} className="tg-body">
        <div className="tg-hours" style={{ height: 24 * hour }}>
          {Array.from({ length: 24 }, (_, h) => (
            <span key={h} style={{ top: h * hour }}>{h === 0 ? '' : hourLabel(h)}</span>
          ))}
        </div>
        <div ref={cols} className="tg-cols" style={{ ...gridCols, height: 24 * hour, '--hour': `${hour}px` } as React.CSSProperties}>
          {days.map((d, i) => (
            <div key={d} className={`tg-col${d === ctx.today ? ' today' : ''}`} data-day={d}
              onPointerDown={(e) => {
                if (e.target !== e.currentTarget) return
                const m = Math.floor(minuteAt(e.clientY) / 30) * 30
                begin(e, { mode: 'create', day0: i, min0: m })
              }}>
              {perDay[i].map((p) => (
                <Block key={`${p.item.calendarId}/${p.item.uri}/${p.item.recurrenceId ?? ''}/${i}`} p={p} hour={hour} ctx={ctx}
                  dragging={drag?.occ === p.item && drag.moved}
                  onDown={(e, mode) => ctx.writable(p.item) ? begin(e, { occ: p.item, mode, day0: colAt(e.clientX, cols.current), min0: p.start }) : undefined} />
              ))}
              {creating && creating.day0 === i && (
                <div className="ev ev-ghost" style={{
                  top: (Math.min(creating.min0, creating.minutes) / 60) * hour,
                  height: Math.max(15, Math.abs(creating.minutes - creating.min0)) / 60 * hour,
                }} />
              )}
              {i === todayIdx && <div className="tg-now" style={{ top: (nowMin / 60) * hour }} aria-hidden />}
            </div>
          ))}
        </div>
      </div>
    </div>
  )
}

// minutesOf is an instant's minutes since midnight in a zone.
function minutesOf(t: number, tz: string): number {
  const w = wallAt(t, tz)
  return w.h * 60 + w.mi
}

// fill is how an event block is coloured: solid in its calendar's colour
// (darkened if its text would not read, eventColours),
// or, for an invitation not answered yet, outlined in it on the page's own
// background (as Outlook shows them), so it stands apart from accepted ones.
export function fill(o: Occ, bg: string): React.CSSProperties {
  if (o.myPartStat === 'NEEDS-ACTION') return { background: 'var(--surface)', color: 'var(--text)', boxShadow: `inset 0 0 0 1.5px ${bg}, inset 4px 0 0 ${bg}` }
  return eventColours(bg)
}

// stateClass marks how one answered an invitation, and cancelled events.
export function stateClass(o: Occ): string {
  const c: string[] = []
  if (o.status === 'CANCELLED') c.push('cancelled')
  if (o.status === 'TENTATIVE' || o.myPartStat === 'TENTATIVE') c.push('tentative')
  if (o.myPartStat === 'NEEDS-ACTION') c.push('pending')
  if (o.myPartStat === 'DECLINED') c.push('declined')
  return c.join(' ')
}

function Block({ p, hour, ctx, dragging, onDown }: {
  p: Placed<Occ>; hour: number; ctx: Ctx; dragging: boolean; onDown: (e: RPointerEvent, mode: 'move' | 'resize') => void
}) {
  const o = p.item
  const bg = ctx.colorOf(o)
  const mins = Math.max(p.end - p.start, MIN_MINUTES)
  const h = (mins / 60) * hour - 2
  const s = Date.parse(o.start), e = Date.parse(o.end)
  const when = `${time(s, ctx.tz)} – ${time(e, ctx.tz)}`
  const writable = ctx.writable(o)
  return (
    <div role="button" tabIndex={0} className={`ev ev-block ${stateClass(o)}${dragging ? ' dragging' : ''}${h < 34 ? ' short' : ''}`}
      aria-label={`${o.title}, ${when}${o.location ? ', ' + o.location : ''}`}
      style={{ top: (p.start / 60) * hour + 1, height: h, left: `calc(${(p.col / p.cols) * 100}% + 1px)`, width: `calc(${(p.span / p.cols) * 100}% - 3px)`, ...fill(o, bg) }}
      onPointerDown={(ev) => { if (writable) onDown(ev, 'move') }}
      onClick={(ev) => { if (!writable || ev.detail === 0) ctx.open(o) }}
      onKeyDown={(ev) => { if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); ctx.open(o) } }}>
      <span className="ev-title">{o.title}</span>
      {h >= 34 && <span className="ev-time">{when}</span>}
      {h >= 52 && o.location && <span className="ev-place">{o.location}</span>}
      {writable && <span className="ev-resize" aria-hidden onPointerDown={(ev) => { ev.stopPropagation(); onDown(ev, 'resize') }} />}
    </div>
  )
}
