// Text into a column's value and back: what a cell typed into, or a block
// pasted from Excel or Google Sheets, becomes before it is sent (the
// server checks it again), and what a copied block of cells holds. Pure,
// so it is tested without a browser (parse.test.ts). Loaded after the grid
// is shown (late.ts).
import type { Column } from './tapi'
import { readNumber, type Names } from './columns'

// parseCell reads one cell's text for a column: undefined when the text
// cannot be that kind of value (the cell is left as it was), null for an
// empty cell. monthFirst: how a date with slashes is read.
export function parseCell(col: Pick<Column, 'kind' | 'settings' | 'key'>, text: string, names?: Names, monthFirst = monthFirstHere): unknown {
  const t = text.trim()
  if (t === '') return null
  const s = col.settings ?? {}
  switch (col.kind) {
    case 'number':
    case 'currency':
    case 'rating': {
      const n = readNumber(t)
      if (n === undefined) return undefined
      if (col.kind === 'rating') return n >= 1 && n <= 5 && Number.isInteger(n) ? n : undefined
      return n
    }
    case 'boolean': {
      const v = t.toLowerCase()
      if (['yes', 'true', '1', 'y', 'x', '✓'].includes(v)) return true
      if (['no', 'false', '0', 'n'].includes(v)) return false
      return undefined
    }
    case 'date':
      return isoDate(t, monthFirst)
    case 'datetime': {
      return isoTime(t, monthFirst)
    }
    case 'choice': {
      const hit = (s.choices ?? []).find((c) => c.toLowerCase() === t.toLowerCase())
      return hit ?? undefined
    }
    case 'multichoice': {
      const parts = t.split(/[,;]\s*/).map((p) => p.trim()).filter(Boolean)
      const out = parts.map((p) => (s.choices ?? []).find((c) => c.toLowerCase() === p.toLowerCase()))
      return out.some((x) => x === undefined) ? undefined : [...new Set(out as string[])]
    }
    case 'person': {
      // A name the table already shows, or an id.
      const ids = t.split(/[,;]\s*/).map((p) => byName(names?.people ?? {}, p) ?? (/^\d+$/.test(p) ? Number(p) : undefined))
      if (ids.some((x) => x === undefined)) return undefined
      return s.multiple ? [...new Set(ids as number[])] : ids.length === 1 ? ids[0] : undefined
    }
    case 'lookup': {
      const id = byName(names?.lookups[col.key] ?? {}, t) ?? (/^\d+$/.test(t) ? Number(t) : undefined)
      return id
    }
    case 'calculated':
      return undefined
  }
  return t
}

function byName(m: Record<string, string>, name: string): number | undefined {
  const n = name.toLowerCase()
  for (const [id, v] of Object.entries(m)) if (v.toLowerCase() === n) return Number(id)
  return undefined
}

// monthFirstIn is whether a language writes the month before the day (the
// browser's own when none is named).
export function monthFirstIn(language?: string): boolean {
  const parts = new Intl.DateTimeFormat(language).formatToParts().map((p) => p.type)
  return parts.indexOf('month') < parts.indexOf('day')
}

// What the browser may read as a date: it takes "Room 12" for one.
const YEAR = /\b\d{4}\b/

// This browser's order, in which the grid shows dates too. Made once: a
// paste reads thousands of cells.
const monthFirstHere = monthFirstIn()

// isoTime reads a date and time: the date as isoDate reads it, then the
// time on this device's clock ("10:00", "9:30 pm"; none is midnight), or
// what the browser can read.
function isoTime(t: string, monthFirst: boolean): string | undefined {
  const m = /^(\d{1,2}[/.]\d{1,2}[/.]\d{2,4}|\d{4}-\d{1,2}-\d{1,2})(?:[\s,T]+(.+))?$/.exec(t)
  const clock = /^(\d{1,2}):(\d{2})(?::(\d{2}))?\s*([ap]m)?$/i.exec(m?.[2] ?? '0:00')
  if (m && clock) {
    const day = isoDate(m[1], monthFirst)
    const half = clock[4]?.toLowerCase()
    const h = half ? (+clock[1] % 12) + (half === 'pm' ? 12 : 0) : +clock[1]
    if (!day || h > 23 || +clock[2] > 59 || +(clock[3] ?? 0) > 59 || (half && (+clock[1] < 1 || +clock[1] > 12))) return undefined
    const [y, mo, d] = day.split('-').map(Number)
    return new Date(y, mo - 1, d, h, +clock[2], +(clock[3] ?? 0)).toISOString()
  }
  // Such a date with a time not understood: the browser would read the date
  // its own way.
  if (m && !m[1].includes('-')) return undefined
  const d = new Date(YEAR.test(t) ? t : NaN)
  return Number.isNaN(d.getTime()) ? undefined : d.toISOString()
}

// isoDate reads a date as people type and spreadsheets copy it: ISO
// (2026-11-28), with slashes in the browser's own order (11/28/2026 in the
// United States, 28/11/2026 in Nigeria and most of the world), where a part
// over 12 is the day whatever the order, with dots day first (28.11.2026),
// or what the browser can read ("Nov 28 2026").
export function isoDate(t: string, monthFirst = monthFirstHere): string | undefined {
  const pad = (n: number) => String(n).padStart(2, '0')
  let m = /^(\d{4})-(\d{1,2})-(\d{1,2})/.exec(t)
  if (m) return valid(+m[1], +m[2], +m[3])
  m = /^(\d{1,2})([/.])(\d{1,2})[/.](\d{2,4})$/.exec(t)
  if (m) {
    const y = m[4].length === 2 ? 2000 + +m[4] : +m[4]
    const a = +m[1], b = +m[3]
    const month = m[2] === '/' && (b > 12 || (monthFirst && a <= 12))
    return month ? valid(y, a, b) : valid(y, b, a)
  }
  const d = new Date(YEAR.test(t) ? t : NaN)
  if (Number.isNaN(d.getTime())) return undefined
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
  function valid(y: number, mo: number, d: number) {
    const x = new Date(Date.UTC(y, mo - 1, d))
    return x.getUTCFullYear() === y && x.getUTCMonth() === mo - 1 && x.getUTCDate() === d ? `${y}-${pad(mo)}-${pad(d)}` : undefined
  }
}

// typedDate reads a date, or date and time, typed into a cell: as a pasted
// one, and its eight digits without a mark between them as well (05012027,
// in the browser's own order), as a date field takes them.
export function typedDate(col: Pick<Column, 'kind' | 'settings' | 'key'>, text: string, monthFirst = monthFirstHere): unknown {
  const t = text.trim()
  const plain = parseCell(col, t, undefined, monthFirst)
  return plain === undefined ? parseCell(col, t.replace(/^(\d\d)(\d\d)(\d{4})\b/, '$1/$2/$3'), undefined, monthFirst) : plain
}

// cellText is a value as a copied cell holds it: plain text a spreadsheet
// reads back (numbers unformatted, names for people and lookups).
export function cellText(col: Pick<Column, 'kind' | 'key'>, v: unknown, names?: Names): string {
  if (v === undefined || v === null) return ''
  switch (col.kind) {
    case 'boolean':
      return v ? 'Yes' : 'No'
    case 'multichoice':
      return Array.isArray(v) ? v.join(', ') : ''
    case 'person':
      return (Array.isArray(v) ? v : [v]).map((id) => names?.people[String(id)] ?? String(id)).join(', ')
    case 'lookup':
      return names?.lookups[col.key]?.[String(v)] ?? String(v)
  }
  return String(v)
}

// parseBlock splits a pasted block (tab-separated rows, as Excel and
// Google Sheets put on the clipboard) into cells; quoted cells may hold
// tabs, new lines and doubled quotes.
export function parseBlock(text: string): string[][] {
  const rows: string[][] = []
  let row: string[] = []
  let cell = ''
  let quoted = false
  const s = text.replace(/\r\n?/g, '\n').replace(/\n$/, '')
  for (let i = 0; i < s.length; i++) {
    const c = s[i]
    if (quoted) {
      if (c === '"' && s[i + 1] === '"') { cell += '"'; i++ }
      else if (c === '"') quoted = false
      else cell += c
    } else if (c === '"' && cell === '') quoted = true
    else if (c === '\t') { row.push(cell); cell = '' }
    else if (c === '\n') { row.push(cell); rows.push(row); row = []; cell = '' }
    else cell += c
  }
  row.push(cell)
  rows.push(row)
  return rows
}

// blockText is cells as a block a spreadsheet pastes: tabs and new lines,
// a cell with either (or a quote) quoted.
export function blockText(cells: string[][]): string {
  const q = (c: string) => (/[\t\n"]/.test(c) ? `"${c.replace(/"/g, '""')}"` : c)
  return cells.map((r) => r.map(q).join('\t')).join('\n')
}
