// A diary (a notebook whose settings file says kind "diary",
// internal/notes/tree.go KindDiary): one page a day, its file named by
// the date ("2026-12-23.md", internal/notes/diary.go) and shown here as
// the browser's language writes that day. A day is a string
// ("2026-12-23") throughout. Notes' screen loads this much; the rest of a
// diary's dates is days.ts, with its list.

export const isDiary = (nb: { kind?: string } | undefined) => nb?.kind === 'diary'

const utc = (day: string) => new Date(day + 'T00:00:00Z')
export const iso = (at: Date) => at.toISOString().slice(0, 10)

// writeDay writes a day, or a part of it, in the browser's language.
export const writeDay = (day: string, style: Intl.DateTimeFormatOptions, locale?: string) =>
  new Intl.DateTimeFormat(locale, { ...style, timeZone: 'UTC' }).format(utc(day))

// splitDay is the day a diary page's title starts with and the words
// after it; null for a page that is no day's (dayOfName in diary.go).
export function splitDay(title: string): { day: string; rest: string } | null {
  const m = /^(\d{4}-\d\d-\d\d)(?![\p{L}\p{N}])[\s,.:–-]*(.*)$/u.exec(title)
  if (!m || isNaN(+utc(m[1])) || iso(utc(m[1])) !== m[1]) return null
  return { day: m[1], rest: m[2] }
}

// dayLabel is a diary page's title as shown: its date in full ("Monday,
// December 28, 2026"), with any words after it; another page's own title.
export function dayLabel(title: string, locale?: string): string {
  const d = splitDay(title)
  if (!d) return title
  return writeDay(d.day, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' }, locale) + (d.rest && ` · ${d.rest}`)
}
