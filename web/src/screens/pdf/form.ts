// Prepare form's logic (docs/plans/prepare-form.md), apart from its
// screen: the kinds of field and their usual sizes, where a click or a
// drag puts a field, names that do not clash, and the edits (pdfops
// add_field, field_props, delete_field) that place, move, duplicate and
// align fields. Boxes are [x0, y0, x1, y1] in points from the page's
// top-left corner, as the server takes them.
import type { IconName } from '../../ui/icons'
import type { PDFOp } from './api'
import type { Rules } from './rules'
import type { Box } from './viewer'

// Kind is what the palette offers. Initials and Date signed are a
// signature field and a date field under names other programs (and
// Request signatures) read as such: PDF has no kind of its own for them.
export type Kind = 'text' | 'date' | 'checkbox' | 'radio' | 'combo' | 'signature' | 'initials' | 'datesigned'

export const kinds: { id: Kind; label: string; icon: IconName; type: NonNullable<PDFOp['type']>; size: [number, number]; base: string }[] = [
  { id: 'text', label: 'Text', icon: 'text', type: 'text', size: [180, 22], base: 'Text' },
  { id: 'date', label: 'Date', icon: 'calendar', type: 'date', size: [100, 22], base: 'Date' },
  { id: 'checkbox', label: 'Check box', icon: 'checkSquare', type: 'checkbox', size: [14, 14], base: 'Check box' },
  { id: 'radio', label: 'Radio', icon: 'circle', type: 'radio', size: [14, 14], base: 'Group' },
  { id: 'combo', label: 'Drop-down', icon: 'chevronDown', type: 'combo', size: [140, 22], base: 'Drop-down' },
  { id: 'signature', label: 'Signature', icon: 'signature', type: 'signature', size: [180, 40], base: 'Signature' },
  { id: 'initials', label: 'Initials', icon: 'pencil', type: 'signature', size: [60, 30], base: 'Initials' },
  { id: 'datesigned', label: 'Date signed', icon: 'calendarDay', type: 'date', size: [100, 22], base: 'Date signed' },
]
export const kindOf = (id: Kind) => kinds.find((k) => k.id === id)!

// A drop-down starts with two choices to rename (the engine needs some).
export const startChoices = ['Choice 1', 'Choice 2']

// Widget is one place of a field on a page (a radio group has several).
// at is its number in the engine's list, which counts places without a box.
export type Widget = { page: number; rect: Box; at: number }

// FormField is a field as /pdf/{id}/fields lists it (the engine's
// form_fields), with the places of all its widgets.
export type FormField = {
  name: string
  type: string
  page: number
  rect: Box
  required?: boolean
  // rules: what a text field takes (rules.ts), as read back from the file.
  rules?: Rules
  options?: (string | { value: string; label: string })[]
  export_values?: (string | null)[]
  widgets?: { page: number; rect: Box | null }[]
}

// widgetsOf is every place of a field, in the engine's order.
export function widgetsOf(f: FormField): Widget[] {
  if (f.widgets?.length) return f.widgets.flatMap((w, i) => (w.rect ? [{ page: w.page, rect: w.rect, at: i + 1 }] : []))
  return f.rect?.length === 4 ? [{ page: f.page, rect: f.rect, at: 1 }] : []
}

// numbered names widget i for an edit, where the field has several places.
const numbered = (f: FormField, i: number) => ((f.widgets?.length ?? 0) > 1 ? { widget: widgetsOf(f)[i]?.at ?? i + 1 } : {})

// hiddenValues: a drop-down made elsewhere may hand on another value than
// it shows ("DE" for Germany). The engine writes names only, so changing
// one choice would lose the values of all: such a list is not changed here.
export const hiddenValues = (f: FormField) => f.type !== 'radio' && !!f.options?.some((o) => typeof o !== 'string' && !!o.label && o.label !== o.value)

// choicesOf is a drop-down's choices as names.
export const choicesOf = (f: FormField) => (f.options ?? []).map((o) => (typeof o === 'string' ? o : o.label || o.value))

// placed is a field's box from a click (a point: the kind's size around
// it) or a drag (the box as dragged), kept on the page (w x h points).
export function placed(at: Box, kind: Kind, w: number, h: number): Box {
  if (at[2] - at[0] >= 4 && at[3] - at[1] >= 4) return at
  const [fw, fh] = kindOf(kind).size
  const x = Math.min(Math.max(0, at[0] - fw / 2), Math.max(0, w - fw))
  const y = Math.min(Math.max(0, at[1] - fh / 2), Math.max(0, h - fh))
  return [x, y, x + fw, y + fh]
}

// A second press and Duplicate leave six points around neighbouring
// fields. A click or drag is the person's own choice and skips this.
const spacing = 6
export function freeBox(at: Box, page: number, fields: FormField[], w: number, h: number): Box | null {
  const width = at[2] - at[0], height = at[3] - at[1]
  const lastX = w - width, lastY = h - height
  if (!(width > 0 && height > 0 && lastX >= 0 && lastY >= 0) || !Number.isFinite(w + h)) return null
  const left = Math.max(0, Math.min(at[0], lastX)), top = Math.max(0, Math.min(at[1], lastY))
  const occupied: Box[] = []
  for (const field of fields) {
    for (const widget of widgetsOf(field)) {
      if (widget.page === page) occupied.push(widget.rect)
    }
  }
  occupied.sort((a, b) => a[1] - b[1])

  // Scan the gaps in the preferred column from top to bottom. Stay
  // beside the chosen point if possible, otherwise use the next gap
  // below or the last one above. If the column is full, sweep from
  // the left edge. No gap can open until one of its blockers ends.
  let x = left
  let first = true
  while (x <= lastX) {
    let start = 0, above = -1, next = Infinity
    for (const [l, t, r, b] of occupied) {
      if (l >= x + width + spacing || r + spacing <= x || b + spacing <= start) continue
      const end = t - spacing - height
      if (end >= start) {
        if (end >= top) break
        above = end
      }
      start = b + spacing
      next = Math.min(next, r + spacing)
      if (start > lastY) break
    }
    const y = start <= lastY ? Math.max(top, start) : above
    if (y >= 0) return [x, y, x + width, y + height]
    x = first && left > 0 ? 0 : next
    first = false
  }
  return null
}

// unique is name, or name with the next free number, among taken.
// Periods make a dotted (parent.child) name, so they never stay.
export function unique(name: string, taken: Iterable<string>): string {
  const base = name.replace(/\./g, ' ').replace(/\s+/g, ' ').trim()
  const all = new Set(taken)
  if (base && !all.has(base)) return base
  for (let n = base ? 2 : 1; ; n++) {
    const next = `${base || 'Field'} ${n}`
    if (!all.has(next)) return next
  }
}

// nameFor is a new field's name: its label (what the server read beside
// it), else the kind's word, numbered when taken. Initials and Date
// signed keep their word first, so the kind can be read from the name.
export function nameFor(kind: Kind, label: string, taken: Iterable<string>): string {
  const k = kindOf(kind)
  if (kind === 'initials' || kind === 'datesigned') return unique(label && !label.toLowerCase().startsWith(k.base.toLowerCase()) ? `${k.base} ${label}` : k.base, taken)
  return unique(label || k.base, taken)
}

// addOps are the edit that puts a new field of kind at box. A radio
// joins group with its own value when given one.
export function addOps(kind: Kind, page: number, box: Box, name: string, group?: { name: string; values: (string | null)[] }): PDFOp[] {
  const k = kindOf(kind)
  if (kind === 'radio' && group) {
    return [{ op: 'add_field', page, type: 'radio', rect: box, group: group.name, export: nextValue(group.values) }]
  }
  const op: PDFOp = { op: 'add_field', page, type: k.type, rect: box, name }
  if (kind === 'radio') op.export = 'Choice 1'
  if (kind === 'combo') op.options = startChoices
  return [op]
}

// nextValue is a new radio button's value in a group: Choice n after
// the highest there.
export function nextValue(values: (string | null)[]): string {
  let n = 0
  for (const v of values) {
    const m = /^Choice (\d+)$/.exec(v ?? '')
    if (m) n = Math.max(n, Number(m[1]))
  }
  return `Choice ${Math.max(n, values.length) + 1}`
}

// moveOps are the edit that puts widget i of field f at box: one button of
// a radio group, or one place of a field shown in several. (It was once
// taken out and put back: the chosen button's group lost its answer, and
// a text field shown twice could not be moved.)
export function moveOps(f: FormField, i: number, box: Box): PDFOp[] {
  return [{ op: 'field_props', field: f.name, rect: box, ...numbered(f, i) }]
}

// deleteOps remove widget i of f (a radio button), or the whole field.
export function deleteOps(f: FormField, i: number): PDFOp[] {
  return [{ op: 'delete_field', field: f.name, ...numbered(f, i) }]
}

// kindFromField reads a listed field back as a palette kind.
export function kindFromField(f: FormField): Kind {
  if (f.type === 'signature') return /^initials\b/i.test(f.name) ? 'initials' : 'signature'
  if (f.type === 'combo' || f.type === 'list') return 'combo'
  if (f.type === 'checkbox' || f.type === 'radio') return f.type
  if (/^date signed\b/i.test(f.name)) return 'datesigned'
  return 'text'
}

// Copy the selected widget on its own page, normally below the
// original or beside it at the foot of the page.
export function duplicateOps(f: FormField, i: number, fields: FormField[], pageW: number, pageH: number): { ops: PDFOp[]; name: string } | null {
  const w = widgetsOf(f)[i]
  if (!w) return null
  const kind = kindFromField(f)
  const r = w.rect
  const dx = r[2] - r[0] + spacing, dy = r[3] - r[1] + spacing
  const at: Box = r[3] + dy <= pageH ? [r[0], r[1] + dy, r[2], r[3] + dy]
    : r[2] + dx <= pageW ? [r[0] + dx, r[1], r[2] + dx, r[3]] : r
  const box = freeBox(at, w.page, fields, pageW, pageH)
  if (!box) return null
  if (kind === 'radio') {
    return { ops: addOps('radio', w.page, box, f.name, { name: f.name, values: f.export_values ?? [] }), name: f.name }
  }
  const name = unique(f.name, fields.map((field) => field.name))
  const ops = addOps(kind, w.page, box, name)
  if (kind === 'combo') (ops[0] as PDFOp).options = choicesOf(f).length ? choicesOf(f) : startChoices
  // A copy takes the field's rules (and with them Required); a field with
  // a script of its own keeps that to itself.
  if (f.rules && !f.rules.custom) ops.push({ op: 'field_rules', field: name, rules: { ...f.rules } })
  else if (f.required) ops.push({ op: 'field_props', field: name, required: true })
  return { ops, name }
}

// Align is how several fields are lined up.
export type Align = 'left' | 'top' | 'size'

// alignOps line up fields (their first places) to the first one: the same
// left edge, the same top, or the same size; one edit, one Undo.
export function alignOps(fs: FormField[], how: Align): PDFOp[] {
  if (fs.length < 2) return []
  const first = widgetsOf(fs[0])[0]?.rect
  if (!first) return []
  const ops: PDFOp[] = []
  for (const f of fs.slice(1)) {
    const ws = widgetsOf(f)
    if (!ws.length) continue
    const r = ws[0].rect
    const w = r[2] - r[0], h = r[3] - r[1]
    const box: Box = how === 'left' ? [first[0], r[1], first[0] + w, r[3]]
      : how === 'top' ? [r[0], first[1], r[2], first[1] + h]
        : [r[0], r[1], r[0] + (first[2] - first[0]), r[1] + (first[3] - first[1])]
    if (box.some((v, i) => Math.abs(v - r[i]) > 0.01)) ops.push(...moveOps(f, 0, box))
  }
  return ops
}

// nudged is box moved by (dx, dy) points, kept on the page.
export function nudged(b: Box, dx: number, dy: number, w: number, h: number): Box {
  const x = Math.min(Math.max(0, b[0] + dx), Math.max(0, w - (b[2] - b[0])))
  const y = Math.min(Math.max(0, b[1] + dy), Math.max(0, h - (b[3] - b[1])))
  return [x, y, x + (b[2] - b[0]), y + (b[3] - b[1])]
}

// Proposal is a field Find fields proposed (pdfops PDFFieldProposal).
export type Proposal = { kind: string; page: number; rect: Box; name: string; comb?: number }

// proposalOps add the proposals kept, as one edit, named uniquely.
export function proposalOps(ps: Proposal[], taken: Iterable<string>): PDFOp[] {
  const names = new Set(taken)
  const ops: PDFOp[] = []
  for (const p of ps) {
    const kind: Kind = p.kind === 'checkbox' ? 'checkbox' : p.kind === 'signature' ? 'signature' : p.kind === 'initials' ? 'initials' : p.kind === 'date' ? 'datesigned' : 'text'
    const name = nameFor(kind, p.name, names)
    names.add(name)
    ops.push(...addOps(kind, p.page, p.rect, name))
  }
  return ops
}

// rulesOps are the edit that gives text field f rules r (pdfops
// field_rules: the script, the format, MaxLen and the flag in one step).
// Required goes with the rules, as the field has it, unless r says.
export function rulesOps(f: FormField, r: Rules): PDFOp[] {
  return [{ op: 'field_rules', field: f.name, rules: { ...r, required: r.required ?? !!f.required } }]
}
