/**
 * Ready-made times for Send later, Snooze and Remind if no reply, in the
 * viewer's own time zone. Pure functions of "now", so tests can pin them.
 */

export interface WhenChoice { label: string, at: Date }
export type WhenKind = 'send' | 'snooze' | 'remind'

const MORNING = 8
const AFTERNOON = 13

/** A day relative to now, at an hour. */
function dayAt(now: Date, days: number, hour: number): Date {
  const d = new Date(now)
  d.setDate(d.getDate() + days)
  d.setHours(hour, 0, 0, 0)
  return d
}

/** The next given weekday (0 Sunday … 6 Saturday), never today. */
function next(now: Date, weekday: number, hour: number): Date {
  const ahead = (weekday - now.getDay() + 7) % 7 || 7
  return dayAt(now, ahead, hour)
}

export function presets(kind: WhenKind, now: Date): WhenChoice[] {
  const out: WhenChoice[] = []
  if (kind === 'snooze') {
    // "Later today" only when it still lands in the day.
    const later = new Date(now)
    later.setHours(later.getHours() + 3, 0, 0, 0)
    if (later.getDate() === now.getDate() && later.getHours() <= 20) out.push({ label: 'Later today', at: later })
    out.push({ label: 'Tomorrow', at: dayAt(now, 1, MORNING) })
    const day = now.getDay()
    if (day >= 1 && day <= 4) out.push({ label: 'This weekend', at: next(now, 6, MORNING) })
    out.push({ label: 'Next week', at: next(now, 1, MORNING) })
  } else if (kind === 'send') {
    out.push({ label: 'Tomorrow morning', at: dayAt(now, 1, MORNING) })
    out.push({ label: 'Tomorrow afternoon', at: dayAt(now, 1, AFTERNOON) })
    const monday = next(now, 1, MORNING)
    if (monday.getTime() - now.getTime() > 2 * 86400_000) out.push({ label: 'Monday morning', at: monday })
  } else {
    out.push({ label: 'Tomorrow', at: dayAt(now, 1, 9) })
    out.push({ label: 'In 2 days', at: dayAt(now, 2, 9) })
    out.push({ label: 'In 3 days', at: dayAt(now, 3, 9) })
    out.push({ label: 'In a week', at: dayAt(now, 7, 9) })
  }
  return out
}

/** "Mon, Dec 1, 08:00": short, in the viewer's locale. */
export function whenText(at: Date | number, now = new Date()): string {
  const d = new Date(at)
  const sameYear = d.getFullYear() === now.getFullYear()
  return d.toLocaleString(undefined, { weekday: 'short', month: 'short', day: 'numeric', ...(sameYear ? {} : { year: 'numeric' }), hour: '2-digit', minute: '2-digit' })
}

/** A Date as the value of an <input type="datetime-local">. */
export function localInput(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`
}
