// The workspace's form filler keeps to the fields' rules (docs/plans/
// pdf-forms-rules.md). pdf.js draws a form's fields as inputs in its
// annotation layer (named by the field's full name) and keeps their
// values in its annotation storage; this module, given the rules the
// server read back from the file (rules.ts), watches those inputs:
//
// - typing that cannot become an allowed value goes no further (letters
//   in a number, a word past a word limit);
// - a field left with a wrong value is marked (aria-invalid, a red edge)
//   and its message shown in the strip under the toolbar, never over the
//   page; mending it takes the mark away;
// - before Save, every field is checked from pdf.js's storage (pages not
//   drawn yet too): wrong values stop the save, empty required fields are
//   reported for a question.
//
// One listener of each kind on the pages' scroller (delegated), none per
// field; nothing runs for a PDF without rules.
import type { Doc } from './viewer'
import { accepts, check, type Rules } from './rules'

// RuleSet is the rules by field name; only fields with something to
// check are in it.
export type RuleSet = Map<string, Rules>

// ruleSet keeps the listed fields whose rules check anything.
export function ruleSet(fields: { name: string; rules?: Rules; required?: boolean }[]): RuleSet {
  const out: RuleSet = new Map()
  for (const f of fields) {
    const r = f.rules
    if (!r) continue
    if (r.required || (!r.custom && (r.kind !== 'text' || r.maxChars || r.maxWords))) out.set(f.name, r)
  }
  return out
}

// A field's input in pdf.js's annotation layer.
type Input = HTMLInputElement | HTMLTextAreaElement
const inputOf = (t: EventTarget | null): Input | null =>
  t instanceof HTMLElement && t.closest('.annotationLayer') && (t instanceof HTMLInputElement || t instanceof HTMLTextAreaElement) && t.name ? t : null

// mark shows or clears a field's fault on its inputs (a field may be
// drawn in more than one place).
export function mark(root: ParentNode, name: string, message: string) {
  for (const el of root.querySelectorAll<Input>(`.annotationLayer [name="${CSS.escape(name)}"]`)) {
    el.classList.toggle('pdf-invalid', !!message)
    if (message) el.setAttribute('aria-invalid', 'true')
    else el.removeAttribute('aria-invalid')
  }
}

// watch attaches the filler's checks under root (the pages' scroller):
// say(name, message) shows a field's message ('' clears it). It returns
// the way to detach them.
export function watch(root: HTMLElement, rules: RuleSet, say: (name: string, message: string) => void): () => void {
  const before = (e: Event) => {
    const el = inputOf(e.target)
    const r = el && rules.get(el.name)
    const ie = e as InputEvent
    // (Never inside an input method's composition, which cannot be refused.)
    if (!el || !r || ie.isComposing || ie.inputType === 'insertCompositionText' || !ie.inputType?.startsWith('insert')) return
    const start = el.selectionStart ?? el.value.length, end = el.selectionEnd ?? el.value.length
    const next = el.value.slice(0, start) + (ie.data ?? '') + el.value.slice(end)
    if (ie.data != null && !accepts(r, next)) e.preventDefault()
  }
  const left = (e: Event) => {
    const el = inputOf(e.target)
    const r = el && rules.get(el.name)
    if (!el || !r) return
    const m = check(r, el.value)
    mark(root, el.name, m)
    say(el.name, m)
  }
  // A marked field is cleared as soon as its value is right again.
  const typed = (e: Event) => {
    const el = inputOf(e.target)
    if (!el || el.getAttribute('aria-invalid') !== 'true') return
    if (!check(rules.get(el.name), el.value)) { mark(root, el.name, ''); say(el.name, '') }
  }
  root.addEventListener('beforeinput', before, true)
  root.addEventListener('focusout', left, true)
  root.addEventListener('input', typed, true)
  return () => {
    root.removeEventListener('beforeinput', before, true)
    root.removeEventListener('focusout', left, true)
    root.removeEventListener('input', typed, true)
  }
}

// holdFields keeps the form's fields as they are while held says so: the
// file is being saved, or its new version is on its way to the screen and
// will take these inputs' place. What was typed or ticked in that time
// was in neither, and went without a word. What is drawn, highlighted or
// written on the pages with pdf.js's tools waits the same way. It returns
// the way to stop.
export function holdFields(root: HTMLElement, held: () => boolean): () => void {
  const stop = (e: Event) => {
    if (!held() || !(e.target instanceof Element) || !e.target.closest('.annotationLayer :is(input, textarea, select), .annotationEditorLayer, .textLayer.highlighting')) return
    // (Leaving a field with Tab, and copying from one, change nothing.)
    if (e instanceof KeyboardEvent && (e.key === 'Tab' || e.ctrlKey || e.metaKey)) return
    e.preventDefault()
    e.stopPropagation()
  }
  const kinds = ['beforeinput', 'click', 'pointerdown', 'mousedown', 'keydown'] as const
  for (const k of kinds) root.addEventListener(k, stop, true)
  return () => { for (const k of kinds) root.removeEventListener(k, stop, true) }
}

// Fault is a field that stops a save, with its message and where it is.
export type Fault = { name: string; message: string; page: number }

// Review is the form as it stands before a save: wrong values, and
// required fields left empty.
export type Review = { wrong: Fault[]; missing: Fault[] }

// A field as pdf.js's getFieldObjects lists it.
type FieldObject = { id: string; value?: unknown; page?: number }

// review checks every field with rules: its input where its page is
// drawn (what is typed now), else pdf.js's storage (what was typed before
// the page was put away, or the file's value), on every page.
export async function review(doc: Doc, rules: RuleSet, root: ParentNode | null): Promise<Review> {
  const out: Review = { wrong: [], missing: [] }
  if (!rules.size) return out
  // A Map in pdf.js's types, a plain object in some versions: either.
  const listed = (await doc.getFieldObjects()) as Map<string, FieldObject[]> | Record<string, FieldObject[]> | null
  const objectsOf = (name: string) => (listed instanceof Map ? listed.get(name) : listed?.[name])
  for (const [name, r] of rules) {
    const o = objectsOf(name)?.[0]
    if (!o) continue
    const drawn = root?.querySelector<Input>(`.annotationLayer [name="${CSS.escape(name)}"]`)
    const stored = doc.annotationStorage.getValue(o.id, { value: o.value }) as { value?: unknown }
    const raw = drawn ? drawn.value : stored.value
    const value = typeof raw === 'string' ? raw : raw == null ? '' : String(raw)
    const page = (o.page ?? 0) + 1
    const m = check(r, value)
    if (m) out.wrong.push({ name, message: m, page })
    else if (r.required && value.trim() === '') out.missing.push({ name, message: 'Required', page })
  }
  const byPlace = (a: Fault, b: Fault) => a.page - b.page
  out.wrong.sort(byPlace)
  out.missing.sort(byPlace)
  return out
}
