// The display zone is unknown while the account preference is loading.
// Keep it separate from a poll or booking page's own scheduling zone.
import { format, offsetAt } from '../calendar/tz'

export type DisplayZone = { zone: string | null; fallback?: boolean }

export function zoneLabel(zone: string, fallback?: boolean): string {
  return fallback ? `Your account time zone is unavailable. Using the browser time zone (${zone}).` : `Times shown in ${zone}`
}

export function bookingDay(iso: string, zone: string): string {
  return format(Date.parse(iso), zone, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' })
}

// During a backward clock change two instants share a wall time. Check
// the alternate offset, including in zones that change by half an hour.
function repeated(at: number, zone: string, offset: number): boolean {
  for (const delta of [-86400000, 86400000]) {
    const other = offsetAt(at + delta, zone)
    if (other !== offset && offsetAt(at + offset - other, zone) === other) return true
  }
  return false
}

// Both endpoints of an interval need their offset if the clocks change
// between them or either is ambiguous. Bookings already have day headings.
export function timeSpan(start: string, end: string, zone: string, includeDay = true): string {
  const a = Date.parse(start), b = Date.parse(end)
  const first = offsetAt(a, zone), last = offsetAt(b, zone)
  const offsets = first !== last || repeated(a, zone, first) || repeated(b, zone, last)
  const date = (t: number) => format(t, zone, { weekday: 'short', day: 'numeric', month: 'short', year: 'numeric' })
  const clock = (t: number, offset: number) => {
    const label = format(t, zone, { hour: '2-digit', minute: '2-digit' })
    if (!offsets) return label
    const mins = Math.abs(offset) / 60000
    return `${label} UTC${offset < 0 ? '-' : '+'}${String(Math.floor(mins / 60)).padStart(2, '0')}:${String(mins % 60).padStart(2, '0')}`
  }
  // The offsets already give each local day, including on transition days.
  const overnight = Math.floor((a + first) / 86400000) !== Math.floor((b + last) / 86400000)
  return `${includeDay ? date(a) + ', ' : ''}${clock(a, first)} – ${overnight ? date(b) + ', ' : ''}${clock(b, last)}`
}
