// What a PDF asks of its reader (internal/pdfneeds): the server's
// analysis, the Files badge, and the order Fill & Sign leads through it.
// Kept small and free of React: Files loads it for the badge alone, and
// the workspace before it knows whether the bar is needed at all.
import { api, type Schemas } from '../../api/client'
import type { Badge } from '../../shell/modules'
import type { Item } from '../files/fapi'

export type Needs = Schemas['PDFNeeds']
export type DetectedField = Schemas['DetectedField']
type Rect = [number, number, number, number]

export const needsApi = {
  get: (id: number) => api<Needs>('GET', `/pdf/${id}/needs`),
  batch: (ids: number[]) => api<{ items: Schemas['PDFNeedsItem'][] }>('POST', '/pdf/needs', { ids }),
  toSign: () => api<Schemas['PdfToSignOutputBody']>('GET', '/pdf/to-sign'),
}

// plural writes "1 field" and "2 fields".
export const plural = (n: number, one: string, many = one + 's') => `${n} ${n === 1 ? one : many}`

// summary is the bar's sentence, or '' when there is nothing to do.
export function summary(c: { fill: number; sign: number }): string {
  const parts: string[] = []
  if (c.fill) parts.push(`${plural(c.fill, 'field')} to fill`)
  if (c.sign) parts.push(`${plural(c.sign, 'place')} to sign`)
  return parts.length ? `This document has ${parts.join(' and ')}` : ''
}

// badges answers Files' row marks for a listing's PDFs in one request.
export async function badges(items: Item[]): Promise<Map<number, Badge>> {
  const out = new Map<number, Badge>()
  for (let i = 0; i < items.length; i += 1000) {
    const r = await needsApi.batch(items.slice(i, i + 1000).map((it) => it.id))
    for (const n of r.items ?? []) {
      if (n.sign > 0) out.set(n.id, { label: 'Sign', icon: 'signature', title: plural(n.sign, 'place') + ' to sign' })
      else if (n.fill > 0) out.set(n.id, { label: 'Fill', icon: 'formField', title: plural(n.fill, 'field') + ' to fill' })
    }
  }
  return out
}

// Step is one stop of Fill & Sign: a form field (filled in pdf.js's own
// widget), or a place on the page: an empty signature field of the
// document's (signed in the field: sign_field), or a signature, initials
// or text the person put on the page by hand (drawn onto the page:
// add_image, add_text), each made by the server as one change on Done.
export type Place = 'signature' | 'initials' | 'date' | 'name' | 'text'
export type Step =
  | { kind: 'field'; key: string; page: number; box: Rect; required: boolean; field: DetectedField }
  // field: the document's own signature field this place is (the
  // signature goes into the field itself, which is filling it); absent
  // for a place put on the page by hand.
  | { kind: 'place'; key: string; page: number; box: Rect; required: boolean; place: Place; label: string; field?: string }

// steps orders what the document asks for: required fields first, then
// the rest, each in reading order (page, then top to bottom, then left to
// right). Only the document's own fields and signature fields are steps,
// as Acrobat's Fill & Sign takes them (Maintainer, 2026-12-08): the places
// the analysis suggests on printed lines are never steps here (Prepare
// form's Find fields offers them). A group of radio buttons is one stop;
// filled fields, read-only ones and buttons are none.
export function steps(n: Needs): Step[] {
  const out: Step[] = []
  const radios = new Set<string>()
  for (const f of n.fields ?? []) {
    if (f.filled || f.readOnly || f.type === 'button' || f.type === 'signature') continue
    if (f.type === 'radio') {
      if (radios.has(f.name)) continue
      radios.add(f.name)
    }
    out.push({ kind: 'field', key: 'f:' + f.name, page: f.page, box: f.box as Rect, required: f.required, field: f })
  }
  for (const s of n.signatures ?? []) {
    if (!s.signed && s.page > 0) out.push({ kind: 'place', key: 's:' + s.field, page: s.page, box: s.box as Rect, required: true, place: 'signature', label: 'Signature', field: s.field })
  }
  const reading = (a: Step, b: Step) => a.page - b.page || (Math.abs(a.box[1] - b.box[1]) > 6 ? a.box[1] - b.box[1] : a.box[0] - b.box[0])
  return [...out.filter((s) => s.required).sort(reading), ...out.filter((s) => !s.required).sort(reading)]
}

// handSizes are the boxes, in points, of what is put on a page by hand
// (Fill & Sign's Add): about the size each is written at on a form.
export const handSizes: Record<'signature' | 'initials' | 'text', [number, number]> = {
  signature: [160, 40], initials: [60, 30], text: [160, 18],
}

// handStep is a place put by hand at a point of a page (its middle
// there), kept inside the page.
export function handStep(key: string, place: keyof typeof handSizes, at: { page: number; x: number; y: number }, page: { width: number; height: number }): Step {
  const [w, h] = handSizes[place]
  const x = Math.max(0, Math.min(at.x - w / 2, page.width - w)), y = Math.max(0, Math.min(at.y - h / 2, page.height - h))
  return { kind: 'place', key, page: at.page, box: [x, y, x + w, y + h], required: false, place, label: '' }
}

// today writes today's date as the person's browser writes dates.
export const today = (d = new Date()) => d.toLocaleDateString(undefined, { year: 'numeric', month: '2-digit', day: '2-digit' })

// Assigned is a signing request's field placed from the analysis: signer
// is -1 while nobody is chosen (the sender must assign it), role the
// party the layout named, field the document's own signature field it
// stands at (the request's field takes its place when sent).
export type Assigned = { signer: number; kind: 'signature' | 'initials' | 'date' | 'name' | 'text'; box: { page: number; x: number; y: number; w: number; h: number }; label: string; role: string; field?: string }

// autoFields places a request's fields from the analysis: every place to
// sign, date, initial, name or fill, and every empty signature field.
// A table of signatures (an author list: the analysis's table and row)
// gives its rows to the signers in order, one row each; rows past the
// last signer stay unassigned, so no signer gets a field per row. Of
// the rest, with one signer all are theirs. With several, the layout
// decides only when it is plain: as many named parties ("Tenant",
// "Landlord") or separate signature blocks (in a document with no
// table) as there are signers, given
// to the signers in the order they first appear. Otherwise each is left
// for the sender to assign; nothing is guessed silently.
export function autoFields(n: Needs, signers: number): Assigned[] {
  type Found = Assigned & { block: number; row: number }
  const fields: Found[] = []
  const box = (page: number, [x0, y0, x1, y1]: number[]) => ({ page, x: x0, y: y0, w: Math.max(8, x1 - x0), h: Math.max(8, y1 - y0) })
  // A table's row is keyed by its table, so two tables each start at
  // their first signer.
  for (const s of n.suggestions ?? []) {
    fields.push({ signer: -1, kind: s.kind as Assigned['kind'], box: box(s.page, s.box), label: s.kind === 'text' ? s.label : '', role: s.role ?? '', block: s.block, row: s.table ? s.row ?? 0 : 0 })
  }
  let extra = 1000
  for (const s of n.signatures ?? []) {
    if (s.signed || s.page < 1) continue
    // A signature field named Initials (Prepare form's Initials) is the
    // signer's initials.
    const kind = /^initials\b/i.test(s.field) ? 'initials' : 'signature'
    fields.push({ signer: -1, kind, box: box(s.page, s.box), label: '', role: '', field: s.field, block: extra++, row: s.table ? s.row ?? 0 : 0 })
  }
  // An empty field named Date signed (Prepare form's Date signed) is
  // where the signing date goes.
  for (const f of n.fields ?? []) {
    if (f.filled || f.page < 1 || f.type !== 'text' || !/^date signed\b/i.test(f.name)) continue
    fields.push({ signer: -1, kind: 'date', box: box(f.page, f.box), label: '', role: '', block: extra++, row: 0 })
  }
  const loose = fields.filter((f) => !f.row)
  const roles = [...new Set(loose.map((f) => f.role).filter(Boolean))]
  // Beside a table of signatures, separate signature blocks are not one
  // per signer (an author form's consent and corresponding author's
  // lines), so their count decides nothing there.
  const blocks = loose.length < fields.length ? [] : [...new Set(loose.filter((f) => f.kind === 'signature').map((f) => f.block))]
  return fields.map(({ block, row, ...f }) => {
    if (row) return { ...f, signer: row <= signers ? row - 1 : -1 }
    if (signers === 1) return { ...f, signer: 0 }
    if (roles.length === signers && f.role) return { ...f, signer: roles.indexOf(f.role) }
    if (!roles.length && blocks.length === signers && blocks.includes(block)) return { ...f, signer: blocks.indexOf(block) }
    return f
  })
}
