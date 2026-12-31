/**
 * Meeting invitations in a message: finding the iCalendar part, and
 * describing times and repeats for people. The calendar work and the
 * REPLY happen on the server (internal/mailapp/invite.go), which writes
 * Hearth Calendar and mails the answer from the account it reached.
 */
import type { Email, EmailBodyPart } from './types'

/** The message's iCalendar part, if it has one. */
export function calendarPart(e: Email): EmailBodyPart | null {
  const parts = [...(e.attachments ?? [])]
  return parts.find((p) => /^(text\/calendar|application\/ics)$/i.test(p.type) || /\.ics$/i.test(p.name ?? '')) ?? null
}

const DAYS: Record<string, string> = { MO: 'Monday', TU: 'Tuesday', WE: 'Wednesday', TH: 'Thursday', FR: 'Friday', SA: 'Saturday', SU: 'Sunday' }
const ORD: Record<string, string> = { '1': 'first', '2': 'second', '3': 'third', '4': 'fourth', '-1': 'last' }

/**
 * An RRULE in words: "Every week on Tuesday, until 26 Feb 2027".
 * Rules too unusual for a short sentence come back as "Repeats".
 */
export function describeRule(rrule: string, format: (d: Date) => string = (d) => d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })): string {
  const parts = Object.fromEntries(rrule.split(';').map((p) => p.split('=') as [string, string]))
  const interval = Number(parts.INTERVAL ?? 1)
  const unit = ({ DAILY: 'day', WEEKLY: 'week', MONTHLY: 'month', YEARLY: 'year' } as Record<string, string>)[parts.FREQ ?? '']
  if (!unit) return 'Repeats'
  let text = interval === 1 ? `Every ${unit}` : `Every ${interval} ${unit}s`
  if (parts.BYDAY) {
    const days = parts.BYDAY.split(',').map((d) => {
      const m = d.match(/^(-?\d)?([A-Z]{2})$/)
      if (!m) return d
      return (m[1] ? `${ORD[m[1]] ?? m[1]} ` : '') + (DAYS[m[2]] ?? m[2])
    })
    if (parts.BYDAY === 'MO,TU,WE,TH,FR') text = interval === 1 ? 'Every weekday' : `${text} on weekdays`
    else text += ` on ${days.length > 1 ? days.slice(0, -1).join(', ') + ' and ' + days[days.length - 1] : days[0]}`
  }
  if (parts.UNTIL) {
    // A UTC time is an instant: the evening of the last day may be the next day in
    // UTC. T235959Z only names the day (many calendars write it so).
    const m = parts.UNTIL.match(/^(\d{4})(\d{2})(\d{2})(?:T(?!235959)(\d{2})(\d{2})(\d{2})Z)?/)
    if (m) text += `, until ${format(m[4] ? new Date(Date.UTC(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], +m[6])) : new Date(+m[1], +m[2] - 1, +m[3], 12))}`
  } else if (parts.COUNT) {
    text += `, ${parts.COUNT} times`
  }
  return text
}

/** "Thu 3 Dec 2026, 10:00 – 11:00", in the viewer's time zone; all-day events without times. */
export function describeWhen(start: string | null, end: string | null, allDay: boolean, locale?: string): string {
  if (!start) return ''
  if (allDay) {
    const s = new Date(`${start}T12:00:00Z`)
    const e = end ? new Date(new Date(`${end}T12:00:00Z`).getTime() - 86400000) : s
    const fmt = (d: Date) => d.toLocaleDateString(locale, { weekday: 'short', day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' })
    return e.getTime() > s.getTime() ? `${fmt(s)} – ${fmt(e)}` : fmt(s)
  }
  const s = new Date(start)
  // A cancellation often carries no end; an end equal to the start says nothing.
  const e = end && new Date(end).getTime() !== s.getTime() ? new Date(end) : null
  const day = (d: Date) => d.toLocaleDateString(locale, { weekday: 'short', day: 'numeric', month: 'short', year: 'numeric' })
  const time = (d: Date) => d.toLocaleTimeString(locale, { hour: '2-digit', minute: '2-digit' })
  if (!e) return `${day(s)}, ${time(s)}`
  return day(s) === day(e) ? `${day(s)}, ${time(s)} – ${time(e)}` : `${day(s)}, ${time(s)} – ${day(e)}, ${time(e)}`
}
