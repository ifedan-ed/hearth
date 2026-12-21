// A diary (a notebook whose settings file says kind "diary",
// internal/notes/tree.go KindDiary): one page a day, titled with its
// date. The day is the account's (its time zone, Settings > time zone;
// none set: the browser's), written as the browser's language writes a
// full date: "Monday, December 27, 2025", "Monday 27 December 2025".
import { api } from '../../api/client'

export const isDiary = (nb: { kind?: string } | undefined) => nb?.kind === 'diary'

// dayTitle is the title of the page for the day at holds, in zone (empty
// or unknown: the browser's own).
export function dayTitle(at: Date, zone = '', locale?: string): string {
  const style: Intl.DateTimeFormatOptions = { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' }
  try {
    return new Intl.DateTimeFormat(locale, { ...style, timeZone: zone || undefined }).format(at)
  } catch {
    return new Intl.DateTimeFormat(locale, style).format(at)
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
