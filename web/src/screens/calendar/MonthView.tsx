// The month view: six weeks, each a row of days with events in lanes
// (multi-day ones as one bar). A day shows as many as fit and "+N more"
// for the rest. Events move to another day by dragging; a click on a
// day's empty space makes an all-day event there.
import { useMemo, useRef, useState, type PointerEvent as RPointerEvent } from 'react'
import type { Ctx } from './Calendar'
import type { Occ } from './capi'
import { placeLanes, type Lane } from './layout'
import { fill, stateClass } from './TimeGrid'
import { addDays, dayOf, daysBetween, dayStart, formatDay, parseDay, time, wallAt } from './tz'

type Drag = { occ: Occ; day0: string; x0: number; y0: number; over: string | null; moved: boolean; touch: boolean; armed: boolean }

export function MonthView({ ctx, first, month, events, phone, onDay }: {
  ctx: Ctx; first: string; month: string; events: Occ[]; phone: boolean; onDay: (d: string) => void
}) {
  const maxLanes = phone ? 2 : 3
  const weeks = useMemo(() => Array.from({ length: 6 }, (_, w) => addDays(first, w * 7)), [first])
  const [drag, setDrag] = useState<Drag | null>(null)
  const dragRef = useRef<Drag | null>(null)
  const hold = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const update = (d: Drag | null) => {
    dragRef.current = d
    setDrag(d)
  }

  // Each event as a span of days relative to the first day shown.
  const spans = useMemo(() => events.map((o) => {
    let from: string, to: string
    if (o.allDay && o.day && o.endDay) {
      from = o.day
      to = addDays(o.endDay, -1)
    } else {
      const s = Date.parse(o.start), e = Date.parse(o.end)
      from = dayOf(wallAt(s, ctx.tz))
      to = dayOf(wallAt(Math.max(s, e - 1), ctx.tz))
    }
    return { item: o, from, to }
  }), [events, ctx.tz])

  const dayAt = (x: number, y: number) => {
    // The chip itself is on top; the day cell is beneath it.
    const el = document.elementsFromPoint(x, y).find((n) => (n as HTMLElement).dataset?.day) as HTMLElement | undefined
    return el?.dataset.day ?? null
  }

  const down = (e: RPointerEvent, o: Occ, day: string) => {
    if (e.button !== 0 || !ctx.writable(o)) return
    const touch = e.pointerType === 'touch'
    ;(e.currentTarget as HTMLElement).setPointerCapture?.(e.pointerId)
    const at = dayAt(e.clientX, e.clientY) ?? day
    update({ occ: o, day0: at, x0: e.clientX, y0: e.clientY, over: at, moved: false, touch, armed: !touch })
    clearTimeout(hold.current)
    if (touch) hold.current = setTimeout(() => { const d = dragRef.current; if (d) update({ ...d, armed: true }) }, 350)
  }
  const move = (e: RPointerEvent) => {
    const d = dragRef.current
    if (!d) return
    const dist = Math.hypot(e.clientX - d.x0, e.clientY - d.y0)
    if (!d.armed) {
      if (dist > 8) { clearTimeout(hold.current); update(null) }
      return
    }
    if (!d.moved && dist < 4) return
    update({ ...d, moved: true, over: dayAt(e.clientX, e.clientY) })
  }
  const up = () => {
    clearTimeout(hold.current)
    const d = dragRef.current
    update(null)
    if (!d) return
    if (!d.moved) {
      if (!(d.touch && d.armed)) ctx.open(d.occ)
      return
    }
    if (d.over && d.over !== d.day0) ctx.move(d.occ, { days: daysBetween(d.day0, d.over), minutes: 0, resize: false })
  }

  return (
    <div className="mv" onPointerMove={move} onPointerUp={up} onPointerCancel={() => { clearTimeout(hold.current); update(null) }}>
      <div className="mv-head">
        {Array.from({ length: 7 }, (_, i) => <span key={i}>{formatDay(addDays(first, i), { weekday: phone ? 'narrow' : 'short' })}</span>)}
      </div>
      {weeks.map((w) => {
        const inWeek = spans.map((s) => ({ item: s.item, from: daysBetween(w, s.from), to: daysBetween(w, s.to) }))
        const lanes = placeLanes(inWeek, 7)
        const hidden = new Array(7).fill(0)
        for (const l of lanes) if (l.lane >= maxLanes) for (let d = l.from; d <= l.to; d++) hidden[d]++
        return (
          <div key={w} className="mv-week">
            {Array.from({ length: 7 }, (_, i) => {
              const d = addDays(w, i)
              return (
                <div key={d} data-day={d} className={`mv-day${d.slice(0, 7) !== month ? ' other' : ''}${d === ctx.today ? ' today' : ''}${drag?.moved && drag.over === d ? ' drop' : ''}`}
                  style={{ gridColumn: i + 1 }}
                  onClick={(e) => {
                    if (e.target !== e.currentTarget) return
                    ctx.create({ kind: 'new', start: dayStart(d, ctx.tz), end: dayStart(addDays(d, 1), ctx.tz), allDay: true, day: d, endDay: addDays(d, 1) })
                  }}>
                  <button className="mv-num" onClick={() => onDay(d)} aria-label={formatDay(d, { weekday: 'long', day: 'numeric', month: 'long' })}>
                    {parseDay(d).d === 1 && !phone ? formatDay(d, { day: 'numeric', month: 'short' }) : parseDay(d).d}
                  </button>
                  {hidden[i] > 0 && <button className="mv-more" onClick={() => onDay(d)} aria-label={`+${hidden[i]} more`}>+{hidden[i]}<span> more</span></button>}
                </div>
              )
            })}
            {lanes.filter((l) => l.lane < maxLanes).map((l) => <Chip key={`${l.item.calendarId}/${l.item.uri}/${l.item.recurrenceId ?? ''}`} l={l} ctx={ctx} week={w}
              dragging={drag?.occ === l.item && drag.moved} onDown={down} />)}
          </div>
        )
      })}
    </div>
  )
}

function Chip({ l, ctx, week, dragging, onDown }: { l: Lane<Occ>; ctx: Ctx; week: string; dragging: boolean; onDown: (e: RPointerEvent, o: Occ, day: string) => void }) {
  const o = l.item
  const bg = ctx.colorOf(o)
  const multi = l.to > l.from || o.allDay
  const at = o.allDay ? '' : time(Date.parse(o.start), ctx.tz)
  return (
    <button className={`ev mv-ev ${multi ? 'bar' : 'dot'} ${stateClass(o)}${dragging ? ' dragging' : ''}${l.clippedStart ? ' cut-start' : ''}${l.clippedEnd ? ' cut-end' : ''}`}
      style={{ gridColumn: `${l.from + 1} / ${l.to + 2}`, gridRow: l.lane + 2, ...(multi ? fill(l.item, bg) : { '--dot': bg } as React.CSSProperties) }}
      aria-label={`${o.title}${at ? ', ' + at : ', all day'}`}
      onPointerDown={(e) => onDown(e, o, addDays(week, l.from))}
      onClick={(e) => { if (!ctx.writable(o) || e.detail === 0) ctx.open(o) }}>
      {!multi && <span className="ev-time">{at}</span>}
      <span className="ev-title">{o.title}</span>
    </button>
  )
}
