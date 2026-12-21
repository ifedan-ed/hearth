// Dates and time zones for the calendar, on the browser's own zone data
// (Intl) so no zone library has to load. Days are plain "YYYY-MM-DD"
// strings and day arithmetic happens in UTC, so summer time never moves a
// day; instants are milliseconds since 1970.

export type Wall = { y: number; m: number; d: number; h: number; mi: number; s: number }

const fmts = new Map<string, Intl.DateTimeFormat>()

// fmt is a cached formatter giving a zone's wall-clock parts.
function fmt(tz: string): Intl.DateTimeFormat {
  let f = fmts.get(tz)
  if (!f) {
    f = new Intl.DateTimeFormat('en-US', {
      timeZone: tz, hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric', second: 'numeric',
    })
    fmts.set(tz, f)
  }
  return f
}

// browserZone is the zone this browser is in.
export function browserZone(): string {
  return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
}

// validZone says whether the browser knows a zone name.
export function validZone(tz: string): boolean {
  try {
    fmt(tz)
    return true
  } catch {
    return false
  }
}

// wallAt is the wall-clock time of an instant in a zone.
export function wallAt(t: number, tz: string): Wall {
  const w: Wall = { y: 0, m: 0, d: 0, h: 0, mi: 0, s: 0 }
  for (const p of fmt(tz).formatToParts(new Date(t))) {
    switch (p.type) {
      case 'year': w.y = +p.value; break
      case 'month': w.m = +p.value; break
      case 'day': w.d = +p.value; break
      case 'hour': w.h = +p.value; break
      case 'minute': w.mi = +p.value; break
      case 'second': w.s = +p.value; break
    }
  }
  return w
}

// offsetAt is the zone's offset from UTC at an instant, in milliseconds.
export function offsetAt(t: number, tz: string): number {
  const w = wallAt(t, tz)
  return Date.UTC(w.y, w.m - 1, w.d, w.h, w.mi, w.s) - Math.floor(t / 1000) * 1000
}

// instantOf is the instant a wall-clock time in a zone names. In the hour
// skipped by summer time it gives the time after the gap; in the repeated
// hour, the first.
export function instantOf(w: Wall, tz: string): number {
  const guess = Date.UTC(w.y, w.m - 1, w.d, w.h, w.mi, w.s)
  // The guess treats the wall clock as UTC. Sample a full day either
  // side so both offsets are found even beyond UTC+12.
  const before = guess - offsetAt(guess - 86_400_000, tz)
  const after = guess - offsetAt(guess + 86_400_000, tz)
  const fits = [before, after].filter((t) => {
    const x = wallAt(t, tz)
    return x.h === w.h && x.mi === w.mi && x.d === w.d
  })
  if (fits.length) return Math.min(...fits)
  // In a gap: read with the offset before it, which lands after the gap.
  return before
}

// Day strings.
const pad = (n: number, l = 2) => String(n).padStart(l, '0')
export function dayOf(w: Pick<Wall, 'y' | 'm' | 'd'>): string {
  return `${pad(w.y, 4)}-${pad(w.m)}-${pad(w.d)}`
}
export function parseDay(s: string): { y: number; m: number; d: number } {
  return { y: +s.slice(0, 4), m: +s.slice(5, 7), d: +s.slice(8, 10) }
}
export function addDays(day: string, n: number): string {
  const { y, m, d } = parseDay(day)
  const t = new Date(Date.UTC(y, m - 1, d + n))
  return dayOf({ y: t.getUTCFullYear(), m: t.getUTCMonth() + 1, d: t.getUTCDate() })
}
export function addMonths(day: string, n: number): string {
  const { y, m, d } = parseDay(day)
  const last = new Date(Date.UTC(y, m - 1 + n + 1, 0)).getUTCDate()
  const t = new Date(Date.UTC(y, m - 1 + n, Math.min(d, last)))
  return dayOf({ y: t.getUTCFullYear(), m: t.getUTCMonth() + 1, d: t.getUTCDate() })
}
// weekday: 0 Sunday … 6 Saturday.
export function weekday(day: string): number {
  const { y, m, d } = parseDay(day)
  return new Date(Date.UTC(y, m - 1, d)).getUTCDay()
}
export function daysBetween(a: string, b: string): number {
  const pa = parseDay(a), pb = parseDay(b)
  return Math.round((Date.UTC(pb.y, pb.m - 1, pb.d) - Date.UTC(pa.y, pa.m - 1, pa.d)) / 86400000)
}
// startOfWeek is the first day of the week a day is in (weekStart: 1 is
// Monday, 0 Sunday).
export function startOfWeek(day: string, weekStart: number): string {
  return addDays(day, -((weekday(day) - weekStart + 7) % 7))
}
export function startOfMonth(day: string): string {
  return day.slice(0, 8) + '01'
}

// dayStart is the instant a day begins in a zone.
export function dayStart(day: string, tz: string): number {
  const { y, m, d } = parseDay(day)
  return instantOf({ y, m, d, h: 0, mi: 0, s: 0 }, tz)
}

// today is the current day in a zone.
export function today(tz: string, now = Date.now()): string {
  return dayOf(wallAt(now, tz))
}

// weekStartFor is the locale's first day of the week (Monday where the
// browser cannot say).
export function weekStartFor(locale = navigator.language): number {
  try {
    const info = (new Intl.Locale(locale) as unknown as { getWeekInfo?: () => { firstDay: number }; weekInfo?: { firstDay: number } })
    const wi = info.getWeekInfo?.() ?? info.weekInfo
    if (wi) return wi.firstDay % 7
  } catch { /* older browsers */ }
  return 1
}

// The model's wall-time strings ("2026-12-01T09:30:00").
export function wallString(w: Wall): string {
  return `${dayOf(w)}T${pad(w.h)}:${pad(w.mi)}:${pad(w.s)}`
}
export function parseWall(s: string): Wall {
  return { y: +s.slice(0, 4), m: +s.slice(5, 7), d: +s.slice(8, 10), h: +s.slice(11, 13) || 0, mi: +s.slice(14, 16) || 0, s: +s.slice(17, 19) || 0 }
}

// zoneOrDisplay is the zone an event's wall times are read in: its own,
// UTC, or (floating) the one being displayed.
export function zoneOrDisplay(zone: string | undefined, display: string): string {
  if (!zone) return display
  if (zone === 'UTC') return 'UTC'
  return validZone(zone) ? zone : display
}

// Formatting in the display zone, cached per options.
const named = new Map<string, Intl.DateTimeFormat>()
export function format(t: number, tz: string, opts: Intl.DateTimeFormatOptions): string {
  const key = tz + JSON.stringify(opts)
  let f = named.get(key)
  if (!f) {
    f = new Intl.DateTimeFormat(undefined, { ...opts, timeZone: tz })
    named.set(key, f)
  }
  return f.format(new Date(t))
}

// formatDay writes a day ("Mon 23 Nov") without zone trouble.
export function formatDay(day: string, opts: Intl.DateTimeFormatOptions): string {
  const { y, m, d } = parseDay(day)
  return format(Date.UTC(y, m - 1, d, 12), 'UTC', opts)
}

// time writes an instant's time of day in the display zone ("09:30").
export function time(t: number, tz: string): string {
  return format(t, tz, { hour: 'numeric', minute: '2-digit' })
}

// hourLabel writes the label of an hour line in the day and week grids:
// "10 AM" where the clock has twelve hours, "10:00" where it has 24. The
// minutes are left out of the twelve-hour form (as most calendars
// do) so the label fits the narrow time column on a phone;
// "10:00 AM" was cut off there.
export function hourLabel(h: number, locale?: string): string {
  const twelve = new Intl.DateTimeFormat(locale, { hour: 'numeric' }).resolvedOptions().hour12 ?? false
  const at = new Date(Date.UTC(2026, 0, 5, h))
  return new Intl.DateTimeFormat(locale, twelve ? { hour: 'numeric', timeZone: 'UTC' } : { hour: '2-digit', minute: '2-digit', hourCycle: 'h23', timeZone: 'UTC' }).format(at)
}

// zones lists every zone the browser knows, for pickers.
export function allZones(): string[] {
  const f = (Intl as unknown as { supportedValuesOf?: (k: string) => string[] }).supportedValuesOf
  const list = f ? f('timeZone') : []
  return list.includes('UTC') ? list : ['UTC', ...list]
}
