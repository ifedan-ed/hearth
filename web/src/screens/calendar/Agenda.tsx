// The agenda: the coming weeks as a list, a heading for each day that has
// events. Every row has one height, so only the rows on screen are drawn
// (a busy calendar's month is hundreds of rows).
import { useMemo, useRef } from 'react'
import { Empty } from '../../ui/ui'
import { useWindow } from '../files/virtual'
import type { Ctx } from './Calendar'
import { textOn, type Occ } from './capi'
import { stateClass } from './TimeGrid'
import { addDays, dayOf, formatDay, time, wallAt } from './tz'

const ROW = 56

type Row = { kind: 'day'; day: string } | { kind: 'ev'; occ: Occ; day: string }

export function Agenda({ ctx, first, count, events }: { ctx: Ctx; first: string; count: number; events: Occ[] }) {
  const rows = useMemo(() => {
    const byDay = new Map<string, Occ[]>()
    const last = addDays(first, count)
    for (const o of events) {
      // An event spanning days is listed on each of them.
      let d = o.allDay && o.day ? o.day : dayOf(wallAt(Date.parse(o.start), ctx.tz))
      const end = o.allDay && o.endDay ? o.endDay : addDays(dayOf(wallAt(Math.max(Date.parse(o.start), Date.parse(o.end) - 1), ctx.tz)), 1)
      if (d < first) d = first
      for (; d < end && d < last; d = addDays(d, 1)) {
        if (!byDay.has(d)) byDay.set(d, [])
        byDay.get(d)!.push(o)
      }
    }
    const out: Row[] = []
    for (const d of [...byDay.keys()].sort()) {
      out.push({ kind: 'day', day: d })
      const list = byDay.get(d)!.sort((a, b) => Number(!a.allDay) - Number(!b.allDay) || a.start.localeCompare(b.start))
      for (const o of list) out.push({ kind: 'ev', occ: o, day: d })
    }
    return out
  }, [events, first, count, ctx.tz])
  const list = useRef<HTMLDivElement>(null)
  const win = useWindow(list, rows.length, ROW)

  if (!rows.length) return <Empty icon="clock" text="Nothing planned in the coming weeks" />
  return (
    <div ref={list} className="ag" role="list" aria-label="Agenda" style={{ paddingTop: win.padTop, paddingBottom: win.padBottom }}>
      {rows.slice(win.start, win.end).map((r) => {
        if (r.kind === 'day') {
          return (
            <div key={'d' + r.day} role="listitem" className={`ag-day${r.day === ctx.today ? ' today' : ''}`}>
              <strong>{formatDay(r.day, { weekday: 'long' })}</strong>
              <span className="muted">{formatDay(r.day, { day: 'numeric', month: 'long', year: 'numeric' })}</span>
            </div>
          )
        }
        const o = r.occ
        const bg = ctx.colorOf(o)
        const s = Date.parse(o.start), e = Date.parse(o.end)
        const startsHere = o.allDay ? o.day === r.day : dayOf(wallAt(s, ctx.tz)) === r.day
        const endsHere = o.allDay ? o.endDay === addDays(r.day, 1) : dayOf(wallAt(e - 1, ctx.tz)) === r.day
        const when = o.allDay ? 'All day' : startsHere && endsHere ? `${time(s, ctx.tz)} – ${time(e, ctx.tz)}`
          : startsHere ? `From ${time(s, ctx.tz)}` : endsHere ? `Until ${time(e, ctx.tz)}` : 'All day'
        return (
          <div key={`${o.calendarId}/${o.uri}/${o.recurrenceId ?? ''}/${r.day}`} role="listitem" className="ag-row">
            <button className={`ag-ev ${stateClass(o)}`} onClick={() => ctx.open(o)} aria-label={`${o.title}, ${when}`}>
              <span className="ag-when">{when}</span>
              <span className="ag-dot" style={{ background: bg, color: textOn(bg) }} aria-hidden />
              <span className="ag-text">
                <span className="ev-title">{o.title}</span>
                {o.location && <span className="muted ag-place">{o.location}</span>}
              </span>
              {o.myPartStat === 'NEEDS-ACTION' && <span className="badge badge-accent">Invitation</span>}
            </button>
          </div>
        )
      })}
    </div>
  )
}
