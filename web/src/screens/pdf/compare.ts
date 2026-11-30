// What the Compare view shows of the engine's comparison (doc_compare):
// how much of the two documents is the same, the changes by page, and
// the regions worth outlining. Kept apart from the view so it is tested
// on its own (compare.test.ts).

// A change's side: its first and last page, its text, and its lines'
// boxes with the page of each (rect_pages; a change can cross a page
// break). Engines before rect_pages give no page per box.
export type Side = { page: number; last_page?: number; rects: number[][]; rect_pages?: number[]; text: string }
export type Change = { kind: 'replaced' | 'inserted' | 'deleted'; old: Side; new: Side }
export type Result = {
  changes: Change[]
  identical: boolean
  inserted: number
  deleted: number
  replaced: number
  new_words?: number
  old_words?: number
  // Words changed over every change, also those past the listed limit.
  changed_new_words?: number
  changed_old_words?: number
  truncated?: boolean
  visual?: { page: number; rect: number[] }[]
}

// Below this share of words in common, two documents are "mostly
// different": a journal paper against a textbook. Drawing every word of
// both as changed then shows nothing but marks, so the view says so in
// one line instead (Maintainer, 2026-11-26).
export const MOSTLY_DIFFERENT = 0.4

const wordCount = (s: string) => (s.match(/\S+/g) ?? []).length

// common is the share (0 to 1) of the longer document's words that the
// comparison found unchanged: the words of the newer one less those in
// its changes, over the larger word count. Null when the engine did not
// count words, and when either side has none: a scan has no text layer,
// so against its own recognised copy every word is "new", and the share
// said 0% of a document that looks the same (the view then compares the
// pages as drawn).
export function common(r: Result): number | null {
  const n = r.new_words
  const o = r.old_words
  if (n === undefined || o === undefined || n === 0 || o === 0) return null
  const most = Math.max(n, o)
  const changedNew = r.changed_new_words ?? r.changes.reduce((sum, c) => sum + wordCount(c.new.text), 0)
  return Math.max(0, n - changedNew) / most
}

// pageOf is the page a change is shown on first: the newer document's,
// or the older one's for text that was removed.
export const pageOf = (c: Change) => c.new.page || c.old.page

// pagesOf is every page a change touches, from its first to its last.
export function pagesOf(c: Change): number[] {
  const side = c.new.page ? c.new : c.old
  const last = Math.max(side.page, side.last_page ?? side.page)
  return Array.from({ length: last - side.page + 1 }, (_, k) => side.page + k)
}

// boxesOn is a side's boxes that lie on page p: by their own pages, or,
// from an engine that gives none, all of them when the side is on one
// page and none when it crosses a page break (they could not be placed).
export function boxesOn(s: Side, p: number): number[][] {
  if (s.rect_pages) return s.rects.filter((_, k) => s.rect_pages![k] === p)
  return s.page === p && (s.last_page ?? s.page) === p ? s.rects : []
}

// byPage groups the changes by the pages they touch, pages in order, each
// change keeping its index in the whole list (a change across a page
// break is listed under each of its pages).
export function byPage(changes: Change[]): { page: number; items: { c: Change; i: number }[] }[] {
  const groups = new Map<number, { c: Change; i: number }[]>()
  changes.forEach((c, i) => {
    for (const p of pagesOf(c)) groups.set(p, [...(groups.get(p) ?? []), { c, i }])
  })
  return [...groups.entries()].sort((a, b) => a[0] - b[0]).map(([page, items]) => ({ page, items }))
}

// lookRegions are the regions that look different on a page, without
// those covering most of it: a region that size outlines the whole page
// and says nothing the text changes do not.
export function lookRegions(r: Result, page: number, size: [number, number]): number[][] {
  const area = size[0] * size[1]
  return (r.visual ?? [])
    .filter((v) => v.page === page)
    .map((v) => v.rect)
    .filter((q) => area <= 0 || Math.abs((q[2] - q[0]) * (q[3] - q[1])) < area * 0.5)
}

// clip shortens a change's text for the list.
export const clip = (s: string, n = 160) => (s.length > n ? s.slice(0, n - 1).trimEnd() + '…' : s)
