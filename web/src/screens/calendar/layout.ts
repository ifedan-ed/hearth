// Where events go on screen: side by side when they overlap in a day's
// time grid, and in lanes across a week's days (the all-day row and the
// month view). Pure arithmetic, tested on its own.
import type { Occ } from './capi'
import { addDays, instantOf, parseWall, wallAt } from './tz'

// Dragging moves a label on the displayed clock, even across a day
// with 23 or 25 hours. Preview and drop must agree on both endpoints.
export type Move = { days: number; minutes: number; resize: boolean }
export function movedOccurrence(o: Occ, m: Move, tz: string): Occ {
  const shift = (at: number) => {
    const w = wallAt(at, tz)
    const local = new Date(Date.UTC(w.y, w.m - 1, w.d + m.days, w.h, w.mi + m.minutes, w.s))
    return instantOf(parseWall(local.toISOString()), tz)
  }
  const start = m.resize ? Date.parse(o.start) : shift(Date.parse(o.start))
  const end = shift(Date.parse(o.end))
  const next = { ...o, start: new Date(start).toISOString(), end: new Date(end <= start ? start + 900_000 : end).toISOString() }
  if (o.allDay && o.day && o.endDay) {
    next.day = m.resize ? o.day : addDays(o.day, m.days)
    next.endDay = addDays(o.endDay, m.days)
    if (next.endDay <= next.day) next.endDay = addDays(next.day, 1)
  }
  return next
}

// Timed is an event in one day's grid, in minutes from midnight.
export type Timed<T> = { item: T; start: number; end: number }

// Placed is a timed event with its column: it takes `span` of `cols`
// columns starting at `col`.
export type Placed<T> = Timed<T> & { col: number; cols: number; span: number }

// MIN_MINUTES is the shortest an event is drawn, so a 5-minute event can
// still be read and grabbed.
export const MIN_MINUTES = 20

// placeDay lays out one day's timed events: those overlapping each other
// share the width in columns; each widens to the right while the columns
// beside it are free.
export function placeDay<T>(items: Timed<T>[]): Placed<T>[] {
  const sorted = [...items].sort((a, b) => a.start - b.start || b.end - a.end)
  const out: Placed<T>[] = []
  let cluster: Placed<T>[] = []
  let columns: number[] = [] // the end of the last event in each column
  let clusterEnd = -1
  const close = () => {
    for (const p of cluster) {
      p.cols = columns.length
      // Widen into free columns to the right.
      let span = 1
      for (let c = p.col + 1; c < columns.length; c++) {
        const blocked = cluster.some((q) => q !== p && q.col === c && q.start < vis(p) && vis(q) > p.start)
        if (blocked) break
        span++
      }
      p.span = span
    }
    out.push(...cluster)
    cluster = []
    columns = []
  }
  for (const t of sorted) {
    if (cluster.length && t.start >= clusterEnd) close()
    const p: Placed<T> = { ...t, col: 0, cols: 1, span: 1 }
    let col = columns.findIndex((end) => end <= t.start)
    if (col < 0) {
      col = columns.length
      columns.push(0)
    }
    columns[col] = vis(p)
    p.col = col
    cluster.push(p)
    clusterEnd = Math.max(clusterEnd, vis(p))
  }
  if (cluster.length) close()
  return out
}

// vis is where an event visibly ends (short ones are drawn taller).
function vis(t: { start: number; end: number }): number {
  return Math.max(t.end, t.start + MIN_MINUTES)
}

// Span is an event across days: from day index `from` to `to` (inclusive)
// within a run of `days` days.
export type Span<T> = { item: T; from: number; to: number }

// Lane is a span with its row, and whether it starts before or runs past
// the days shown (drawn with a cut edge).
export type Lane<T> = Span<T> & { lane: number; clippedStart: boolean; clippedEnd: boolean }

// placeLanes stacks spans in rows so none overlap: longer and earlier
// first, as calendar apps do.
export function placeLanes<T>(spans: Span<T>[], days: number): Lane<T>[] {
  const clipped = spans
    .filter((s) => s.to >= 0 && s.from < days)
    .map((s) => ({ ...s, cs: s.from < 0, ce: s.to >= days, from: Math.max(0, s.from), to: Math.min(days - 1, s.to) }))
    .sort((a, b) => a.from - b.from || (b.to - b.from) - (a.to - a.from))
  const lanes: number[][] = [] // per lane, which days are taken
  return clipped.map((s) => {
    let lane = lanes.findIndex((used) => !used.slice(s.from, s.to + 1).some(Boolean))
    if (lane < 0) {
      lane = lanes.length
      lanes.push(new Array(days).fill(0))
    }
    for (let d = s.from; d <= s.to; d++) lanes[lane][d] = 1
    return { item: s.item, from: s.from, to: s.to, lane, clippedStart: s.cs, clippedEnd: s.ce }
  })
}

// snap rounds minutes to a step (15 by default).
export function snap(min: number, step = 15): number {
  return Math.round(min / step) * step
}
