// Repeat rules (RFC 5545 RRULE) as the editor shows them: the common
// choices and a custom form. A rule the form cannot show (BYSETPOS, hourly
// rules and the like) is kept as written and described as "Custom".

import { dayOf, instantOf, parseDay, wallAt } from './tz'

export type Freq = 'DAILY' | 'WEEKLY' | 'MONTHLY' | 'YEARLY'

export type Rule = {
  freq: Freq
  interval: number
  byDay: string[] // MO, TU… (weekly), or 2TU / -1FR (monthly by weekday)
  byMonthDay?: number
  count?: number
  until?: string // a day, YYYY-MM-DD
  // other: parts kept as they were (not shown in the form).
  other?: string[]
}

const FREQS = ['DAILY', 'WEEKLY', 'MONTHLY', 'YEARLY']
export const DAYS = ['MO', 'TU', 'WE', 'TH', 'FR', 'SA', 'SU']
const dayNames: Record<string, string> = { MO: 'Mon', TU: 'Tue', WE: 'Wed', TH: 'Thu', FR: 'Fri', SA: 'Sat', SU: 'Sun' }
const longDay: Record<string, string> = { MO: 'Monday', TU: 'Tuesday', WE: 'Wednesday', TH: 'Thursday', FR: 'Friday', SA: 'Saturday', SU: 'Sunday' }
const nth: Record<string, string> = { '1': 'first', '2': 'second', '3': 'third', '4': 'fourth', '5': 'fifth', '-1': 'last' }

// parseRule reads a rule; null when the form cannot hold it. zone is the
// event's: the last day is the day there of an UNTIL in UTC.
export function parseRule(s: string | undefined, zone = 'UTC'): Rule | null {
  if (!s) return null
  const r: Rule = { freq: 'DAILY', interval: 1, byDay: [], other: [] }
  for (const part of s.replace(/^RRULE:/, '').split(';')) {
    const [k, v = ''] = part.split('=')
    switch (k.toUpperCase()) {
      case 'FREQ':
        if (!FREQS.includes(v)) return null
        r.freq = v as Freq
        break
      case 'INTERVAL': r.interval = Math.max(1, +v || 1); break
      case 'BYDAY': r.byDay = v.split(',').filter(Boolean); break
      case 'BYMONTHDAY':
        // The form has one day; several stay as they were written.
        if (+v) r.byMonthDay = +v
        else r.other!.push(part)
        break
      case 'COUNT': r.count = +v; break
      case 'UNTIL': r.until = untilDay(v, zone); break
      case 'WKST': r.other!.push(part); break
      default: r.other!.push(part)
    }
  }
  return r
}

// untilDay is the day an UNTIL names in a zone.
function untilDay(v: string, zone: string): string {
  const day = `${v.slice(0, 4)}-${v.slice(4, 6)}-${v.slice(6, 8)}`
  if (!/^\d{8}T\d{6}Z$/.test(v)) return day
  const at = Date.UTC(+v.slice(0, 4), +v.slice(4, 6) - 1, +v.slice(6, 8), +v.slice(9, 11), +v.slice(11, 13), +v.slice(13, 15))
  return dayOf(wallAt(at, zone))
}

// untilValue writes the last day as RFC 5545 (3.3.10) wants it: a date
// for all-day events (zone null), else the end of that day in the event's
// zone, in UTC. A floating event ('') has it without a zone, as its start.
function untilValue(day: string, zone: string | null): string {
  if (zone === null) return day.replace(/-/g, '')
  if (!zone) return day.replace(/-/g, '') + 'T235959'
  const end = instantOf({ ...parseDay(day), h: 23, mi: 59, s: 59 }, zone)
  return new Date(end).toISOString().replace(/[-:]|\.\d+/g, '')
}

// ruleString writes a rule for an event in a zone ('' floating, null all day).
export function ruleString(r: Rule, zone: string | null = 'UTC'): string {
  const parts = [`FREQ=${r.freq}`]
  if (r.interval > 1) parts.push(`INTERVAL=${r.interval}`)
  if (r.byDay.length) parts.push(`BYDAY=${r.byDay.join(',')}`)
  if (r.byMonthDay) parts.push(`BYMONTHDAY=${r.byMonthDay}`)
  if (r.count) parts.push(`COUNT=${r.count}`)
  else if (r.until) parts.push(`UNTIL=${untilValue(r.until, zone)}`)
  for (const o of r.other ?? []) if (!/^WKST=/.test(o) || !parts.some((p) => p.startsWith('WKST'))) parts.push(o)
  return parts.join(';')
}

// describeRule says a rule in words ("Weekly on Mon, Wed").
export function describeRule(s: string | undefined, zone?: string): string {
  if (!s) return 'Does not repeat'
  const r = parseRule(s, zone)
  if (!r || (r.other ?? []).some((o) => !/^WKST=/.test(o))) return 'Custom repeat'
  const unit = { DAILY: 'day', WEEKLY: 'week', MONTHLY: 'month', YEARLY: 'year' }[r.freq]
  const adverb = { DAILY: 'Daily', WEEKLY: 'Weekly', MONTHLY: 'Monthly', YEARLY: 'Yearly' }[r.freq]
  let out = r.interval > 1 ? `Every ${r.interval} ${unit}s` : adverb
  if (r.freq === 'WEEKLY' && r.byDay.length) {
    out += r.byDay.join() === 'MO,TU,WE,TH,FR' ? ' on weekdays' : ' on ' + r.byDay.map((d) => dayNames[d] ?? d).join(', ')
  }
  if (r.freq === 'MONTHLY' && r.byDay.length === 1) {
    const m = /^(-?\d)([A-Z]{2})$/.exec(r.byDay[0])
    if (m) out += ` on the ${nth[m[1]] ?? m[1]} ${longDay[m[2]]}`
  }
  if (r.freq === 'MONTHLY' && r.byMonthDay) out += ` on day ${r.byMonthDay}`
  if (r.count) out += `, ${r.count} times`
  else if (r.until) out += `, until ${r.until}`
  return out
}

// nthWeekdayOf is a day's "2TU"-style position in its month.
export function nthWeekdayOf(day: string): { code: string; last: boolean } {
  const d = +day.slice(8, 10)
  const y = +day.slice(0, 4), m = +day.slice(5, 7)
  const wd = new Date(Date.UTC(y, m - 1, d)).getUTCDay()
  const code = DAYS[(wd + 6) % 7]
  const daysIn = new Date(Date.UTC(y, m, 0)).getUTCDate()
  return { code: `${Math.ceil(d / 7)}${code}`, last: d + 7 > daysIn }
}

// presets are the editor's quick choices for an event starting on day.
export function presets(day: string): { label: string; rule: string }[] {
  const y = +day.slice(0, 4), m = +day.slice(5, 7), d = +day.slice(8, 10)
  const wd = DAYS[(new Date(Date.UTC(y, m - 1, d)).getUTCDay() + 6) % 7]
  const n = nthWeekdayOf(day)
  const list = [
    { label: 'Every day', rule: 'FREQ=DAILY' },
    { label: 'Every weekday', rule: 'FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR' },
    { label: `Every week on ${longDay[wd]}`, rule: `FREQ=WEEKLY;BYDAY=${wd}` },
    { label: `Every month on day ${d}`, rule: 'FREQ=MONTHLY' },
    { label: `Every month on the ${nth[n.code.slice(0, -2)]} ${longDay[wd]}`, rule: `FREQ=MONTHLY;BYDAY=${n.code}` },
    { label: 'Every year', rule: 'FREQ=YEARLY' },
  ]
  if (n.last) list.splice(5, 0, { label: `Every month on the last ${longDay[wd]}`, rule: `FREQ=MONTHLY;BYDAY=-1${wd}` })
  return list
}

// presetOn is a quick choice made for an event on one day, for another:
// "every week on Monday" becomes "every week on Tuesday". Any other rule
// stays as it is.
export function presetOn(rule: string, from: string, to: string): string {
  const i = presets(from).findIndex((p) => p.rule === rule)
  const there = presets(to)
  if (i < 0 || there.some((p) => p.rule === rule)) return rule
  // The month's last weekday is a choice only on that day.
  return rule.includes('BYDAY=-1') && !nthWeekdayOf(to).last ? there[4].rule : there[i].rule
}
