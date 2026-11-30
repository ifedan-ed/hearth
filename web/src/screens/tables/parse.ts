// Text into a column's value and back: what a cell typed into, or a block
// pasted from Excel or Google Sheets, becomes before it is sent (the
// server checks it again), and what a copied block of cells holds. Pure,
// so it is tested without a browser (parse.test.ts).
import type { Column } from './tapi'
import type { Names } from './columns'

// parseCell reads one cell's text for a column: undefined when the text
// cannot be that kind of value (the cell is left as it was), null for an
// empty cell.
export function parseCell(col: Pick<Column, 'kind' | 'settings' | 'key'>, text: string, names?: Names): unknown {
  const t = text.trim()
  if (t === '') return null
  const s = col.settings ?? {}
  switch (col.kind) {
    case 'number':
    case 'currency':
    case 'rating': {
      // "1,234.50", "€ 12", "12 %": the digits, a sign and a point.
      if (!/\d/.test(t)) return undefined
      const n = Number(t.replace(/[\s,]/g, '').replace(/^[^\d.+-]+|[^\d.]+$/g, ''))
      if (!Number.isFinite(n)) return undefined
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
      return isoDate(t)
    case 'datetime': {
      const d = new Date(t)
      return Number.isNaN(d.getTime()) ? undefined : d.toISOString()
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

// isoDate reads a date as people type and spreadsheets copy it: ISO
// (2026-11-28), day first with slashes or dots (28/11/2026, 28.11.2026,
// as in Nigeria and most of the world), or what the browser can read
// ("Nov 28 2026").
export function isoDate(t: string): string | undefined {
  const pad = (n: number) => String(n).padStart(2, '0')
  let m = /^(\d{4})-(\d{1,2})-(\d{1,2})/.exec(t)
  if (m) return valid(+m[1], +m[2], +m[3])
  m = /^(\d{1,2})[/.](\d{1,2})[/.](\d{2,4})$/.exec(t)
  if (m) {
    const y = m[3].length === 2 ? 2000 + +m[3] : +m[3]
    return valid(y, +m[2], +m[1])
  }
  const d = new Date(t)
  if (Number.isNaN(d.getTime())) return undefined
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
  function valid(y: number, mo: number, d: number) {
    const x = new Date(Date.UTC(y, mo - 1, d))
    return x.getUTCFullYear() === y && x.getUTCMonth() === mo - 1 && x.getUTCDate() === d ? `${y}-${pad(mo)}-${pad(d)}` : undefined
  }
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
