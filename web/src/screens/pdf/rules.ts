// Field rules in the browser (docs/plans/pdf-forms-rules.md): what a
// form's text field takes, as the server reads it back from the file
// (internal/pdfops rules.go). check gives the same message for a value
// as the server's Check and the validate script Hearth writes into the
// PDF: the cases in rules.cases.json hold all three to it. The filler
// (fill.ts) checks fields with it, Prepare form (FieldRules.tsx) sets
// rules with the field_rules edit.

import type { Schemas } from '../../api/client'

// Rules is pdfops.PDFFieldRules, Required always given. custom: the file
// has a format or script Hearth did not write; only Required and Max
// characters are set, the rest is kept.
export type Rules = Omit<Schemas['FieldRules'], 'required'> & { required: boolean }
// RuleKind is a field's content.
export type RuleKind = Rules['kind']
export type DateFormat = NonNullable<Rules['dateFormat']>
// AnyRules: rules as the API lists them (Required may be left out), what
// the checks read.
export type AnyRules = Schemas['FieldRules']

export const ruleKinds: { id: RuleKind; label: string }[] = [
  { id: 'text', label: 'Any text' },
  { id: 'number', label: 'Number' },
  { id: 'date', label: 'Date' },
  { id: 'email', label: 'Email' },
  { id: 'pattern', label: 'Pattern' },
]

// The date formats offered (numeric: every reader's date keystroke reads
// them the same way).
export const dateFormats: DateFormat[] = ['dd/mm/yyyy', 'mm/dd/yyyy', 'yyyy-mm-dd', 'dd.mm.yyyy', 'dd-mm-yyyy']

const msgNumber = 'Enter a number.'
const msgWhole = 'Enter a whole number.'
const msgEmail = 'Enter an email address, such as name@example.com.'
const msgShape = 'Enter a value in the form this field asks for.'
const numberSyntax = /^[+-]?(?:\d+\.?\d*|\.\d+)$/
const emailSyntax = /^[^\s@]+@[^\s@]+\.[^\s@]+$/

const plural = (n: number, noun: string) => (n === 1 ? `1 ${noun}` : `${n} ${noun}s`)
// Spaces as Go's strings.TrimSpace and strings.Fields see them.
const trim = (s: string) => s.replace(/^\s+|\s+$/g, '')
const words = (s: string) => trim(s).split(/\s+/).filter(Boolean).length
const chars = (s: string) => Array.from(s).length

// patternOf is the whole-value expression of a pattern, or null when
// JavaScript cannot read it (the server refuses such a pattern too).
export function patternOf(p: string): RegExp | null {
  try {
    return new RegExp(`^(?:${p})$`)
  } catch {
    return null
  }
}

// parseDate reads v in format f as yyyy-mm-dd, or null: day and month of
// one or two digits, a four-digit year, f's separator, a real day.
export function parseDate(v: string, f: string): string | null {
  const sep = f === 'yyyy-mm-dd' ? '-' : f[2]
  const parts = v.split(sep)
  if (parts.length !== 3) return null
  const [d, m, y] = f === 'mm/dd/yyyy' ? [parts[1], parts[0], parts[2]] : f === 'yyyy-mm-dd' ? [parts[2], parts[1], parts[0]] : parts
  if (!/^\d{1,2}$/.test(d) || !/^\d{1,2}$/.test(m) || !/^\d{4}$/.test(y)) return null
  const dd = Number(d), mm = Number(m), yy = Number(y)
  const t = new Date(Date.UTC(yy, mm - 1, dd))
  if (mm < 1 || mm > 12 || t.getUTCDate() !== dd || t.getUTCMonth() !== mm - 1) return null
  return `${y}-${String(mm).padStart(2, '0')}-${String(dd).padStart(2, '0')}`
}

// showDate writes an ISO date in format f.
export function showDate(iso: string, f: string): string {
  const [y, m, d] = iso.split('-')
  if (f === 'mm/dd/yyyy') return `${m}/${d}/${y}`
  if (f === 'yyyy-mm-dd') return iso
  return `${d}${f[2]}${m}${f[2]}${y}`
}

const numberRange = (r: AnyRules) =>
  r.min != null && r.max != null ? `Enter a number from ${r.min} to ${r.max}.`
    : r.min != null ? `Enter a number of at least ${r.min}.` : `Enter a number of at most ${r.max}.`

const dateRange = (r: AnyRules) => {
  const f = r.dateFormat ?? 'dd/mm/yyyy'
  const e = r.earliest ? showDate(r.earliest, f) : '', l = r.latest ? showDate(r.latest, f) : ''
  return e && l ? `Enter a date from ${e} to ${l}.` : e ? `Enter a date on or after ${e}.` : `Enter a date on or before ${l}.`
}

// check is the message for value against r, or '' when it is allowed.
// An empty value is allowed (Required is checked at Save: missing).
export function check(r: AnyRules | undefined, value: string): string {
  const v = trim(value)
  if (!r || v === '' || r.custom) return ''
  if (r.maxChars && chars(value) > r.maxChars) return `Use at most ${plural(r.maxChars, 'character')}.`
  switch (r.kind) {
    case 'number': {
      if (!numberSyntax.test(v)) return msgNumber
      const frac = v.split('.')[1]
      const decimals = r.decimals ?? 0
      if (frac !== undefined && frac.length > decimals) return decimals === 0 ? msgWhole : `Use at most ${plural(decimals, 'decimal place')}.`
      const n = Number(v)
      if ((r.min != null && n < r.min) || (r.max != null && n > r.max)) return numberRange(r)
      break
    }
    case 'date': {
      const f = r.dateFormat ?? 'dd/mm/yyyy'
      const d = parseDate(v, f)
      if (!d) return `Enter a date as ${f}.`
      if ((r.earliest && d < r.earliest) || (r.latest && d > r.latest)) return dateRange(r)
      break
    }
    case 'email':
      if (!emailSyntax.test(v)) return msgEmail
      break
    case 'pattern': {
      const re = patternOf(r.pattern ?? '')
      if (re && !re.test(value)) return r.hint?.trim() || msgShape
      break
    }
  }
  if (r.maxWords && words(v) > r.maxWords) return `Use at most ${plural(r.maxWords, 'word')}.`
  return ''
}

// accepts says whether typing may turn a field's text into next: a
// number field takes only what can still become a number, a field with
// a word limit stops at it. (The rest is checked as the field is left.)
export function accepts(r: AnyRules | undefined, next: string): boolean {
  if (!r || r.custom) return true
  if (r.kind === 'number' && !/^\s*[+-]?\d*\.?\d*\s*$/.test(next)) return false
  if (r.maxWords && words(next) > r.maxWords) return false
  return true
}

// summary is the rules in a few words, for the fields' list and the
// Rules heading: "Number, 18 to 99", "Email".
export function summary(r: Rules | undefined): string {
  if (!r) return ''
  if (r.custom) return 'Custom script'
  const parts: string[] = []
  if (r.kind !== 'text') parts.push(ruleKinds.find((k) => k.id === r.kind)!.label)
  if (r.kind === 'number' && (r.min != null || r.max != null)) parts.push(r.min != null && r.max != null ? `${r.min} to ${r.max}` : r.min != null ? `${r.min} or more` : `${r.max} or less`)
  if (r.kind === 'date') parts.push(r.dateFormat ?? 'dd/mm/yyyy')
  if (r.maxChars) parts.push(`${r.maxChars} characters`)
  if (r.maxWords) parts.push(`${r.maxWords} words`)
  return parts.join(', ')
}
