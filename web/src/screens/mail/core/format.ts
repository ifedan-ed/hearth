/** Formatting of dates and sizes for the list and reader. */

/** The browser's own locale, so times read as the person is used to. */
const locale = () => undefined

/**
 * Compact list date: time today, weekday this week, "12 Mar" this year,
 * "12 Mar 2023" before.
 */
export function shortDate(iso: string, now: Date = new Date()): string {
  const d = new Date(iso)
  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate())
  if (d >= startOfToday) {
    return d.toLocaleTimeString(locale(), { hour: '2-digit', minute: '2-digit' })
  }
  const sixDaysAgo = new Date(startOfToday.getTime() - 6 * 86400000)
  if (d >= sixDaysAgo) {
    return d.toLocaleDateString(locale(), { weekday: 'short' })
  }
  if (d.getFullYear() === now.getFullYear()) {
    return d.toLocaleDateString(locale(), { day: 'numeric', month: 'short' })
  }
  return d.toLocaleDateString(locale(), { day: 'numeric', month: 'short', year: 'numeric' })
}

export function longDate(iso: string): string {
  return new Date(iso).toLocaleString(locale(), {
    weekday: 'short', day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit',
  })
}

export function fileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  const units = ['KB', 'MB', 'GB', 'TB']
  let value = bytes / 1024
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit++
  }
  return `${value < 10 ? value.toFixed(1) : Math.round(value)} ${units[unit]}`
}

/** Strip "Re:", "Fwd:" chains so replies don't become "Re: Re: Re:". */
export function baseSubject(subject: string | null): string {
  return (subject ?? '').replace(/^(\s*(re|fwd?|aw|wg|sv|vs|tr)\s*(\[\d+\])?\s*:\s*)+/i, '').trim()
}
