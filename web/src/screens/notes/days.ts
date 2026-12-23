// A diary's dates beyond a page's own (diary.ts): today, which is the
// account's day (its time zone, Settings > time zone; none set: the
// browser's), and the calendar's months. Loaded with a diary's list.
import { api } from '../../api/client'
import { iso } from './diary'

// dayIn is the day it is at a moment in a zone (empty or unknown: the
// browser's own).
export function dayIn(at: Date, zone = ''): string {
  const parts = (timeZone?: string) => {
    const p = new Intl.DateTimeFormat('en-US', { timeZone, calendar: 'gregory', numberingSystem: 'latn', year: 'numeric', month: '2-digit', day: '2-digit' }).formatToParts(at)
    const of = (type: string) => p.find((x) => x.type === type)?.value ?? ''
    return `${of('year')}-${of('month')}-${of('day')}`
  }
  try {
    return parts(zone || undefined)
  } catch {
    return parts()
  }
}

// accountZone is the account's time zone; empty for the browser's (none
// set, or it could not be read: the day is then the one on this device).
export async function accountZone(): Promise<string> {
  try {
    return (await api<{ timeZone: string }>('GET', '/me/timezone')).timeZone ?? ''
  } catch {
    return ''
  }
}

// monthBeside is the month n months from one ("2026-12", 1: "2027-01").
export function monthBeside(month: string, n: number): string {
  const [y, m] = month.split('-').map(Number)
  return iso(new Date(Date.UTC(y, m - 1 + n, 1))).slice(0, 7)
}

// monthDays are a month's days, and how many places of its first week
// come before the first (weekStart: 0 Sunday, 1 Monday).
export function monthDays(month: string, weekStart: number): { before: number; days: string[] } {
  const [y, m] = month.split('-').map(Number)
  const first = new Date(Date.UTC(y, m - 1, 1))
  const days: string[] = []
  for (let d = first; d.getUTCMonth() === m - 1; d = new Date(+d + 86_400_000)) days.push(iso(d))
  return { before: (first.getUTCDay() - weekStart + 7) % 7, days }
}

// weekStart is the browser language's first day of the week (Monday
// where the browser cannot say).
export function weekStart(locale = navigator.language): number {
  try {
    const l = new Intl.Locale(locale) as unknown as { getWeekInfo?: () => { firstDay: number }; weekInfo?: { firstDay: number } }
    return ((l.getWeekInfo?.() ?? l.weekInfo)?.firstDay ?? 1) % 7
  } catch {
    return 1
  }
}
