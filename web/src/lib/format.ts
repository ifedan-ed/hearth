// How times and devices are written on screens.
const rtf = new Intl.RelativeTimeFormat(undefined, { numeric: 'auto' })
const dtf = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export function ago(iso: string | undefined | null, now = Date.now()): string {
  if (!iso) return 'Never'
  const s = Math.round((new Date(iso).getTime() - now) / 1000)
  const abs = Math.abs(s)
  if (abs < 45) return 'Just now'
  if (abs < 3600) return rtf.format(Math.round(s / 60), 'minute')
  if (abs < 86400) return rtf.format(Math.round(s / 3600), 'hour')
  if (abs < 86400 * 7) return rtf.format(Math.round(s / 86400), 'day')
  return dtf.format(new Date(iso))
}

export function when(iso: string): string {
  return dtf.format(new Date(iso))
}

// A link's end is kept as the end of its day in UTC, and the server may
// write it with its own offset (2026-12-03T00:59:59+01:00 for the 2nd), so
// its day is read in UTC everywhere: endDay for a date field, endDate in
// words.
export const endDay = (iso?: string) => (iso ? new Date(iso).toISOString().slice(0, 10) : '')
export const endDate = (iso: string) => new Date(iso).toLocaleDateString(undefined, { timeZone: 'UTC' })

// device names a browser from its User-Agent: "Firefox on Linux".
export function device(ua: string): string {
  if (!ua) return 'Unknown device'
  const browser = /Edg\//.test(ua) ? 'Edge' : /Firefox\//.test(ua) ? 'Firefox' : /Chrome\//.test(ua) ? 'Chrome'
    : /Safari\//.test(ua) ? 'Safari' : 'Browser'
  const os = /iPhone|iPad/.test(ua) ? 'iOS' : /Android/.test(ua) ? 'Android' : /Mac OS X/.test(ua) ? 'macOS'
    : /Windows/.test(ua) ? 'Windows' : /Linux/.test(ua) ? 'Linux' : ''
  return os ? `${browser} on ${os}` : browser
}

export function initials(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean)
  return ([...parts[0] ?? '?'][0] + (parts.length > 1 ? [...parts[parts.length - 1]][0] : '')).toUpperCase()
}
