// A text field's rules in Prepare form's properties (docs/plans/
// pdf-forms-rules.md): what it takes (any text, a number, a date, an
// email address, a pattern) and its limits. Closed it reads as a line
// that sums the rules up; open, the settings of the chosen kind. Each
// change is one field_rules edit (one step of Undo), sent when a choice
// is made or a typed value is left, as the field's name is. A field
// with a script of its own (made in another program) keeps it: only Max
// characters is offered there.
import { useEffect, useId, useRef, useState } from 'react'
import { Icon } from '../../ui/icons'
import { Field } from '../../ui/ui'
import type { PDFOp } from './api'
import { rulesOps, type FormField } from './form'
import { dateFormats, patternOf, ruleKinds, summary, type DateFormat, type RuleKind, type Rules } from './rules'

// open, setOpen and drafts are kept by the panel: the properties are
// drawn anew with each version of the file (a remount), and the section
// stays as it was left, with what was typed in it and not yet left
// (drafts, by field name: a limit typed while the kind's save was on its
// way back was lost in WebKit, the version arriving mid-typing).
type Props = { field: FormField; change: (ops: PDFOp[]) => Promise<boolean>; open: boolean; setOpen: (open: boolean) => void; drafts: Map<string, KeptDraft> }

// RuleDraft is the limits as typed, before they are left; a KeptDraft is
// one with the file's values it was typed over (base), so a redraw takes
// the file's value wherever the file changed since (an Undo, say).
export type RuleDraft = ReturnType<typeof texts>
export type KeptDraft = { draft: RuleDraft; base: RuleDraft }

// over is draft d moved from file values was to now: a value the file
// changed is the file's, the others stay as typed.
function over(d: RuleDraft, was: RuleDraft, now: RuleDraft): RuleDraft {
  const out = { ...d }
  for (const k of Object.keys(now) as (keyof RuleDraft)[]) if (now[k] !== was[k]) out[k] = now[k]
  return out
}

// A number typed in a limit, or undefined for none.
const numberOf = (s: string) => (s.trim() === '' || Number.isNaN(Number(s)) ? undefined : Number(s))
const countOf = (s: string) => Math.max(0, Math.floor(Number(s) || 0))

export function FieldRules({ field, change, open, setOpen, drafts }: Props) {
  const dbgId = useRef(Math.random().toString(36).slice(2, 6)).current
  useEffect(() => { console.log('[fr] mount', dbgId, field.name, JSON.stringify(field.rules)); return () => console.log('[fr] unmount', dbgId) }, [])
  const rules: Rules = field.rules ?? { kind: 'text', required: !!field.required }
  // What is typed, before it is left; the file's own when it changes.
  const shown = useRef(texts(rules))
  const [draft, setDraftOnly] = useState<RuleDraft>(() => {
    const kept = drafts.get(field.name)
    return kept ? over(kept.draft, kept.base, shown.current) : shown.current
  })
  // Every draft is kept with the panel too, so a redraw starts from it:
  // at once, as it is typed. (Kept inside React's state update it was
  // lost when the redraw came first: that update never runs for a
  // section already taken down, and a minimum typed just as the kind's
  // version came was dropped, WebKit, pdf-forms.spec 2026-12-11.)
  const now = useRef(draft)
  const setDraft = (next: RuleDraft | ((d: RuleDraft) => RuleDraft)) => {
    const v = typeof next === 'function' ? next(now.current) : next
    console.log('[fr] setDraft', dbgId, JSON.stringify(v))
    now.current = v
    drafts.set(field.name, { draft: v, base: shown.current })
    setDraftOnly(v)
  }
  const [bad, setBad] = useState('')
  const listed = JSON.stringify(rules)
  // A new version of the file takes over only the values it changed: a
  // limit being typed while an earlier change was saving (the kind, the
  // other limit) is kept, not wiped by the version that change made.
  useEffect(() => {
    const next = texts(rules), was = shown.current
    console.log('[fr] listed', dbgId, listed)
    shown.current = next
    setDraft((d) => over(d, was, next))
    setBad('')
  }, [listed])
  const id = useId()

  // A pattern needs its expression before it can be written: the kind is
  // shown chosen until then.
  const [shownKind, setShownKind] = useState<RuleKind>(rules.kind)
  useEffect(() => { setShownKind(rules.kind) }, [rules.kind])

  // send writes next as the field's rules (nothing when unchanged).
  const send = async (next: Rules) => {
    if (same(next, rules)) return
    if (next.kind === 'pattern' && !patternOf(next.pattern ?? '')) { setBad('This pattern is not a regular expression'); return }
    setBad('')
    if (!(await change(rulesOps(field, { ...next, required: !!field.required })))) setDraft(texts(rules))
  }
  // From the typed values: the rules they make.
  const typed = (): Rules => {
    const base: Rules = { kind: shownKind, required: rules.required, custom: rules.custom }
    if (rules.custom) return { ...base, maxChars: countOf(draft.maxChars) }
    switch (shownKind) {
      case 'number': return { ...base, decimals: rules.decimals ?? 0, min: numberOf(draft.min), max: numberOf(draft.max) }
      case 'date': return { ...base, dateFormat: rules.dateFormat ?? 'dd/mm/yyyy', earliest: draft.earliest || undefined, latest: draft.latest || undefined }
      case 'pattern': return { ...base, pattern: draft.pattern, hint: draft.hint.trim() || undefined, maxChars: countOf(draft.maxChars), maxWords: countOf(draft.maxWords) }
      case 'email': return { ...base, maxChars: countOf(draft.maxChars) }
      default: return { ...base, maxChars: countOf(draft.maxChars), maxWords: countOf(draft.maxWords) }
    }
  }
  const leave = () => { console.log('[fr] leave', dbgId, JSON.stringify(draft), shownKind); void send(clean(typed())) }
  const enter = (e: React.KeyboardEvent) => { if (e.key === 'Enter') { e.preventDefault(); leave() } }
  const set = (k: keyof typeof draft) => (e: React.ChangeEvent<HTMLInputElement>) => setDraft((d) => ({ ...d, [k]: e.target.value }))
  // A new kind keeps the limits that still apply.
  const kind = (k: RuleKind) => {
    const next: Rules = { kind: k, required: rules.required }
    if (k === 'text' || k === 'email' || k === 'pattern') next.maxChars = rules.maxChars
    if (k === 'text' || k === 'pattern') next.maxWords = rules.maxWords
    if (k === 'date') next.dateFormat = 'dd/mm/yyyy'
    if (k === 'pattern') { setDraft((d) => ({ ...d, pattern: '' })); setShownKind(k); return }
    setShownKind(k)
    void send(clean(next))
  }
  const k = shownKind
  const line = summary(rules)

  return (
    <div className="pdf-rules">
      <button type="button" className="pdf-acc" aria-expanded={open} aria-controls={id} onClick={() => setOpen(!open)}>
        <span>Rules</span><span className="muted">{line}</span><Icon name={open ? 'chevronUp' : 'chevronDown'} size={16} />
      </button>
      {open && (
        <div id={id} className="stack">
          {rules.custom ? (
            <p className="muted">Custom script (kept)</p>
          ) : (
            <label className="pdf-label">Content
              <select value={k} onChange={(e) => kind(e.target.value as RuleKind)}>
                {ruleKinds.map((r) => <option key={r.id} value={r.id}>{r.label}</option>)}
              </select>
            </label>
          )}
          {!rules.custom && k === 'number' && (
            <>
              <label className="pdf-label">Decimal places
                <select value={rules.decimals ?? 0} onChange={(e) => void send(clean({ ...typed(), decimals: Number(e.target.value) }))}>
                  {[0, 1, 2, 3, 4, 5, 6].map((n) => <option key={n} value={n}>{n}</option>)}
                </select>
              </label>
              <div className="field-row">
                <Field label="Minimum" inputMode="decimal" value={draft.min} onChange={set('min')} onBlur={leave} onKeyDown={enter} />
                <Field label="Maximum" inputMode="decimal" value={draft.max} onChange={set('max')} onBlur={leave} onKeyDown={enter} />
              </div>
            </>
          )}
          {!rules.custom && k === 'date' && (
            <>
              <label className="pdf-label">Date format
                <select value={rules.dateFormat ?? 'dd/mm/yyyy'} onChange={(e) => void send(clean({ ...typed(), dateFormat: e.target.value as DateFormat }))}>
                  {dateFormats.map((f) => <option key={f} value={f}>{f}</option>)}
                </select>
              </label>
              <div className="field-row">
                <Field label="Earliest" type="date" value={draft.earliest} onChange={set('earliest')} onBlur={leave} onKeyDown={enter} />
                <Field label="Latest" type="date" value={draft.latest} onChange={set('latest')} onBlur={leave} onKeyDown={enter} />
              </div>
            </>
          )}
          {!rules.custom && k === 'pattern' && (
            <>
              <Field label="Pattern" value={draft.pattern} maxLength={300} spellCheck={false} autoCapitalize="off" onChange={set('pattern')}
                onBlur={() => { if (draft.pattern.trim()) leave() }} onKeyDown={enter} error={bad || undefined} />
              <Field label="Hint" value={draft.hint} maxLength={200} onChange={set('hint')} onBlur={() => { if (draft.pattern.trim()) leave() }} onKeyDown={enter} />
            </>
          )}
          {(rules.custom || k !== 'number') && k !== 'date' && (
            <div className="field-row">
              <Field label="Max characters" inputMode="numeric" value={draft.maxChars} onChange={set('maxChars')} onBlur={leave} onKeyDown={enter} />
              {!rules.custom && (k === 'text' || k === 'pattern') && (
                <Field label="Max words" inputMode="numeric" value={draft.maxWords} onChange={set('maxWords')} onBlur={leave} onKeyDown={enter} />
              )}
            </div>
          )}
        </div>
      )}
    </div>
  )
}

// texts are rules as the fields show them (empty for none).
function texts(r: Rules) {
  const s = (v: number | undefined) => (v == null || v === 0 ? '' : String(v))
  return {
    min: r.min == null ? '' : String(r.min), max: r.max == null ? '' : String(r.max),
    earliest: r.earliest ?? '', latest: r.latest ?? '', pattern: r.pattern ?? '', hint: r.hint ?? '',
    maxChars: s(r.maxChars), maxWords: s(r.maxWords),
  }
}

// same says two rules are the same but for Required (set apart, beside
// them): their settings compared by name, whatever their order.
function same(a: Rules, b: Rules): boolean {
  const flat = (r: Rules) => JSON.stringify(Object.entries(clean({ ...r, required: false })).sort(([x], [y]) => x.localeCompare(y)))
  return flat(a) === flat(b)
}

// clean drops what is not set, so rules compare as the server lists them.
function clean(r: Rules): Rules {
  const out: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(r)) if (v !== undefined && v !== '' && v !== 0 && v !== false) out[k] = v
  if (r.kind === 'number' && r.min === 0) out.min = 0
  if (r.kind === 'number' && r.max === 0) out.max = 0
  out.kind = r.kind
  out.required = r.required
  return out as Rules
}
