// An audiobook's time line: the book is one stretch of seconds from 0 to
// its length, whatever files it is made of. These sums place a moment in
// its track (the file to play and how far into it) and in its chapter,
// and write times as people read them. No DOM here: timeline.test.ts.

export type Track = { file: number; name: string; mime: string; size: number; start: number; duration: number }
export type Chapter = { title: string; start: number; track: number }

// The speeds offered, and the sleep timer's minutes.
export const SPEEDS = [0.5, 0.75, 1, 1.1, 1.25, 1.5, 1.75, 2, 2.25, 2.5, 2.75, 3]
export const SLEEPS = [5, 10, 15, 30, 45, 60]

// The steps of the two skip buttons, in seconds.
export const BACK = 15
export const FORWARD = 30

// trackAt is the track a moment falls in and how far into it. A moment
// at or past the end is the last track's end.
export function trackAt(tracks: Track[], t: number): { index: number; offset: number } {
  let index = 0
  for (let i = 0; i < tracks.length; i++) {
    if (t >= tracks[i].start) index = i
  }
  const tr = tracks[index]
  return { index, offset: tr ? Math.max(0, Math.min(t - tr.start, tr.duration)) : 0 }
}

// chapterAt is the chapter a moment falls in (the last one that has
// started), 0 before the first.
export function chapterAt(chapters: Chapter[], t: number): number {
  let at = 0
  for (let i = 0; i < chapters.length; i++) {
    if (t + 0.001 >= chapters[i].start) at = i
  }
  return at
}

// chapterEnd is where chapter i ends: the next one's start, or the
// book's end.
export function chapterEnd(chapters: Chapter[], i: number, duration: number): number {
  return i + 1 < chapters.length ? chapters[i + 1].start : duration
}

// previousStart is where Previous chapter goes: the start of this
// chapter when one is more than three seconds into it, else the start of
// the one before, as a music player's Previous does.
export function previousStart(chapters: Chapter[], t: number): number {
  const i = chapterAt(chapters, t)
  const here = chapters[i]?.start ?? 0
  return t - here > 3 || i === 0 ? here : chapters[i - 1].start
}

// clampTime keeps a moment inside the book.
export function clampTime(t: number, duration: number): number {
  return Number.isFinite(t) ? Math.max(0, Math.min(t, duration)) : 0
}

// clock writes seconds as a player shows them: 2:03, or 1:02:03 from an
// hour on (and always with hours when the book is that long, so the
// figure keeps its width).
export function clock(seconds: number, hours = false): string {
  const s = Math.max(0, Math.floor(seconds))
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const two = (n: number) => String(n).padStart(2, '0')
  return h > 0 || hours ? `${h}:${two(m)}:${two(s % 60)}` : `${m}:${two(s % 60)}`
}

// long writes a length in words: "3 h 12 min", "45 min", "under a
// minute".
export function long(seconds: number): string {
  const m = Math.round(seconds / 60)
  if (m < 1) return 'under a minute'
  const h = Math.floor(m / 60)
  return h ? (m % 60 ? `${h} h ${m % 60} min` : `${h} h`) : `${m} min`
}

// percentOf is how far through the book a moment is.
export function percentOf(t: number, duration: number): number {
  return duration > 0 ? Math.max(0, Math.min(100, (t / duration) * 100)) : 0
}
