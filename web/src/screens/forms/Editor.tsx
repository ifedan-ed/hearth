// The Questions tab: the form edited as it will look, one column of
// cards (the title, then each section and its questions), as Google Forms
// and Microsoft Forms. A question opens for editing where it stands (no
// dialogs); the rest show as they will read. Changes are saved by
// themselves a moment after typing stops, over the version read, and on
// leaving the tab, with the status in the form's bar; the server checks
// the whole form and makes its questions' columns in the answers' table.
import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { Icon } from '../../ui/icons'
import { RowMenu } from '../../ui/rowmenu'
import { Button, ErrorText, IconButton, Switch } from '../../ui/ui'
import { fapi, kindIcon, kindName, kinds, newId, newQuestion, opsOf, otherChoice, retype, scorable, type Body, type Condition, type Kind, type Question, type Rule, type Section } from './fapi'
import { Attention } from './Attention'
import type { FormProps } from './Forms'

// A quiz's answer key and the header picture: in the parts' chunk
// (parts.ts), so the editor most forms use stays small.
const QuizKey = lazy(() => import('./parts').then((m) => ({ default: m.QuizKey })))
const HeaderPicture = lazy(() => import('./parts').then((m) => ({ default: m.HeaderPicture })))

type Draft = { title: string; description: string; body: Body }

// The pause after the last change before it is saved.
const savePause = 800

export function Editor({ form, onSaved, onStatus }: FormProps) {
  const [draft, setDraft] = useState<Draft>({ title: form.title, description: form.description, body: form.body })
  const [open, setOpen] = useState<string | null>(null)
  // Add question's menu of kinds: where it opens and for which section.
  const [adding, setAdding] = useState<{ si: number; at: { x: number; y: number } } | null>(null)
  const [error, setError] = useState<unknown>(null)
  // What is saved and what waits, kept outside React's state so a save
  // that ends reads the latest draft and version.
  const version = useRef(form.version)
  const pending = useRef<Draft | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const busy = useRef(false)
  const editable = form.level !== 'read'

  const flush = useCallback(async () => {
    if (timer.current) clearTimeout(timer.current)
    timer.current = null
    if (busy.current || !pending.current) return
    const d = pending.current
    pending.current = null
    busy.current = true
    onStatus('saving')
    try {
      const out = forSave(d)
      const f = await fapi.save(form.id, { version: version.current, title: out.title, description: out.description, body: out.body })
      version.current = f.version
      onSaved(f)
      // The server keeps the columns each question writes: take them back
      // into the draft, unless more changes wait.
      if (!pending.current) setDraft((cur) => ({ ...cur, body: withColumns(cur.body, f.body) }))
      setError(null)
      onStatus(pending.current ? 'saving' : 'saved')
    } catch (e) {
      // The next change sends the whole draft again; a conflict (someone
      // else saved) asks for a reload.
      setError(e instanceof ApiError && e.status === 409 ? new Error('Someone else changed this form. Reload the page to see it.') : e)
      onStatus('failed')
    } finally {
      busy.current = false
    }
    if (pending.current) void flush()
  }, [form.id, onSaved, onStatus])

  // change takes an edit of the draft and saves it after a pause.
  const change = (next: Draft) => {
    const clean = { ...next, body: cleanRules(next.body) }
    setDraft(clean)
    pending.current = clean
    onStatus('saving')
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(() => void flush(), savePause)
  }
  // Leaving the tab or the page saves what waits.
  useEffect(() => () => { void flush() }, [flush])
  useEffect(() => {
    const away = () => { void flush() }
    window.addEventListener('pagehide', away)
    return () => window.removeEventListener('pagehide', away)
  }, [flush])

  const body = draft.body
  const setBody = (b: Body) => change({ ...draft, body: b })
  const setSection = (si: number, s: Section) => setBody({ sections: body.sections.map((x, i) => (i === si ? s : x)) })
  const setQuestion = (si: number, qi: number, q: Question) =>
    setSection(si, { ...body.sections[si], questions: body.sections[si].questions.map((x, i) => (i === qi ? q : x)) })
  const addQuestion = (si: number, at: number, kind: Kind) => {
    const q = newQuestion(kind, '')
    const s = body.sections[si]
    setSection(si, { ...s, questions: [...s.questions.slice(0, at), q, ...s.questions.slice(at)] })
    setOpen(q.id)
  }
  const removeQuestion = (si: number, qi: number) =>
    setSection(si, { ...body.sections[si], questions: body.sections[si].questions.filter((_, i) => i !== qi) })
  const duplicate = (si: number, qi: number) => {
    const q = body.sections[si].questions[qi]
    const copy = { ...structuredClone(q), id: newId('q'), columns: undefined }
    const s = body.sections[si]
    setSection(si, { ...s, questions: [...s.questions.slice(0, qi + 1), copy, ...s.questions.slice(qi + 1)] })
    setOpen(copy.id)
  }
  // move takes a question one place up or down, across sections too.
  const move = (si: number, qi: number, by: -1 | 1) => {
    const flat = body.sections.flatMap((s, i) => s.questions.map((q, j) => ({ q, si: i, qi: j })))
    const at = flat.findIndex((x) => x.si === si && x.qi === qi)
    const s = body.sections.map((x) => ({ ...x, questions: [...x.questions] }))
    const q = s[si].questions[qi]
    if (by < 0 && qi === 0 && si > 0) {
      s[si].questions.splice(0, 1)
      s[si - 1].questions.push(q)
    } else if (by > 0 && qi === s[si].questions.length - 1 && si < s.length - 1) {
      s[si].questions.splice(qi, 1)
      s[si + 1].questions.unshift(q)
    } else if (at + by >= 0 && at + by < flat.length) {
      s[si].questions.splice(qi, 1)
      s[si].questions.splice(qi + by, 0, q)
    }
    setBody({ sections: s })
  }
  const addSection = () => {
    const s: Section = { id: newId('s'), title: '', questions: [newQuestion('single', '')] }
    setBody({ sections: [...body.sections, s] })
    setOpen(s.questions[0].id)
  }
  const removeSection = (si: number) => {
    // Its questions join the section before it, as Google Forms does.
    const s = body.sections.map((x) => ({ ...x, questions: [...x.questions] }))
    s[si - 1].questions.push(...s[si].questions)
    s.splice(si, 1)
    setBody({ sections: s })
  }

  // before: the questions above a place, for its rule.
  const before = (si: number, qi: number) =>
    body.sections.flatMap((s, i) => s.questions.filter((_, j) => i < si || (i === si && j < qi)))

  return (
    <div className="forms-editor">
      {error ? <ErrorText error={error} /> : null}
      <Attention items={form.attention} repair={editable ? () => { pending.current = draft; void flush() } : undefined} />
      <Suspense fallback={null}><HeaderPicture form={form} onSaved={onSaved} editable={editable} /></Suspense>
      <section className="card forms-head-card" data-surface="card" aria-label="Form">
        <label className="sr-only" htmlFor="form-title">Form title</label>
        <input id="form-title" className="forms-title-input" value={draft.title} maxLength={200} readOnly={!editable}
          onChange={(e) => change({ ...draft, title: e.target.value })} placeholder="Form title" />
        <label className="sr-only" htmlFor="form-desc">Description</label>
        <textarea id="form-desc" className="forms-desc-input" value={draft.description} maxLength={5000} rows={2} readOnly={!editable}
          onChange={(e) => change({ ...draft, description: e.target.value })} placeholder="Description" />
      </section>
      {body.sections.map((s, si) => (
        <div key={s.id} className="forms-section">
          {si > 0 && (
            <SectionCard section={s} index={si} count={body.sections.length} earlier={before(si, 0)}
              onChange={(x) => setSection(si, x)} onRemove={() => removeSection(si)} />
          )}
          {s.questions.map((q, qi) => (
            <QuestionCard key={q.id} q={q} quiz={!!form.settings.quiz} open={open === q.id} onOpen={() => setOpen(q.id)} earlier={before(si, qi)}
              onChange={(x) => setQuestion(si, qi, x)} onRemove={() => { removeQuestion(si, qi); setOpen(null) }}
              onDuplicate={() => duplicate(si, qi)} onMove={(by) => move(si, qi, by)}
              first={si === 0 && qi === 0} last={si === body.sections.length - 1 && qi === s.questions.length - 1} />
          ))}
          {editable && (
            <div className="forms-add">
              <Button icon="plus" aria-haspopup="menu" onClick={(e) => {
                const r = e.currentTarget.getBoundingClientRect()
                setAdding({ si, at: { x: r.left, y: r.bottom + 4 } })
              }}>Add question</Button>
              {si === body.sections.length - 1 && <Button icon="section" onClick={addSection}>Add section</Button>}
            </div>
          )}
        </div>
      ))}
      {adding && (
        <RowMenu at={adding.at} close={() => setAdding(null)}
          actions={kinds.map((k) => ({ label: k.name, icon: k.icon, run: () => addQuestion(adding.si, body.sections[adding.si].questions.length, k.id) }))} />
      )}
    </div>
  )
}

// forSave is the draft as the server takes it while someone is still
// typing: an empty title, form or question, is saved as "Untitled"; empty
// and repeated choices and rows are left out (the editor keeps them), a
// ranking keeps two items at least, and an answer key keeps only the
// choices still there.
function forSave(d: Draft): Draft {
  const tidy = (xs: string[] | undefined, first: string) => {
    if (!xs) return xs
    const seen = new Set<string>()
    const out = xs.map((x) => x.trim()).filter((x) => x !== '' && !seen.has(x.toLowerCase()) && !!seen.add(x.toLowerCase()))
    return out.length ? out : [first]
  }
  const body = {
    sections: d.body.sections.map((s) => ({
      ...s, questions: s.questions.map((q) => {
        let choices = tidy(q.choices, q.kind === 'ranking' ? 'Item 1' : 'Option 1')
        if (q.kind === 'ranking' && choices && choices.length < 2) choices = [...choices, choices[0] === 'Item 2' ? 'Item 1' : 'Item 2']
        const named = q.kind === 'single' || q.kind === 'dropdown' || q.kind === 'multiple'
        const correct = named ? q.correct?.filter((c) => choices?.includes(c)) : q.correct?.map((c) => c.trim()).filter(Boolean)
        return { ...q, title: q.title.trim() || 'Untitled question', choices, rows: tidy(q.rows, 'Row 1'), correct: correct?.length ? correct : undefined }
      }),
    })),
  }
  return { title: d.title.trim() || 'Untitled form', description: d.description, body: cleanRules(body) }
}

// withColumns copies the columns the server gave each question into the
// draft's questions of the same id.
function withColumns(draft: Body, saved: Body): Body {
  const cols = new Map<string, number[] | undefined>()
  saved.sections.forEach((s) => s.questions.forEach((q) => cols.set(q.id, q.columns)))
  return { sections: draft.sections.map((s) => ({ ...s, questions: s.questions.map((q) => (cols.has(q.id) ? { ...q, columns: cols.get(q.id) } : q)) })) }
}

// cleanRules drops the conditions a change left wrong: on a question no
// longer before the rule, or a test its kind no longer takes, so a moved
// or retyped question never makes the form refuse to save.
export function cleanRules(body: Body): Body {
  const seen = new Map<string, Question>()
  const fix = (r: Rule | undefined): Rule | undefined => {
    if (!r) return r
    const kept = r.conditions.filter((c) => {
      const q = seen.get(c.question)
      if (!q || !opsOf(q.kind).some((o) => o.op === c.op)) return false
      // A choice compared with must still be one of the question's.
      const named = (c.op === 'is' || c.op === 'not' || c.op === 'contains') && q.kind !== 'grid' && q.choices
      return !named || q.choices!.includes(c.value ?? '') || (!!q.other && c.value === otherChoice)
    })
    return kept.length ? { ...r, conditions: kept } : undefined
  }
  return {
    sections: body.sections.map((s, si) => {
      const showIf = si === 0 ? undefined : fix(s.showIf)
      const questions = s.questions.map((q) => {
        const out = { ...q, showIf: fix(q.showIf) }
        seen.set(q.id, q)
        return out
      })
      return { ...s, showIf, questions }
    }),
  }
}

function SectionCard({ section, index, count, earlier, onChange, onRemove }: {
  section: Section; index: number; count: number; earlier: Question[]; onChange: (s: Section) => void; onRemove: () => void
}) {
  return (
    <section className="card forms-section-card" data-surface="card" aria-label={`Section ${index + 1}`}>
      <div className="forms-card-row">
        <span className="forms-section-mark">Section {index + 1} of {count}</span>
        <span className="grow" />
        <IconButton icon="trash" label={`Remove section ${index + 1}`} onClick={onRemove} />
      </div>
      <label className="sr-only" htmlFor={`${section.id}-title`}>Section title</label>
      <input id={`${section.id}-title`} className="forms-section-title" value={section.title ?? ''} maxLength={200} placeholder="Section title"
        onChange={(e) => onChange({ ...section, title: e.target.value })} />
      <label className="sr-only" htmlFor={`${section.id}-desc`}>Section description</label>
      <textarea id={`${section.id}-desc`} className="forms-desc-input" value={section.description ?? ''} maxLength={2000} rows={1} placeholder="Description"
        onChange={(e) => onChange({ ...section, description: e.target.value })} />
      <RuleEditor rule={section.showIf} earlier={earlier} label="Show this section only if" onChange={(showIf) => onChange({ ...section, showIf })} />
    </section>
  )
}

type CardProps = {
  q: Question; quiz: boolean; open: boolean; first: boolean; last: boolean; earlier: Question[]
  onOpen: () => void; onChange: (q: Question) => void; onRemove: () => void; onDuplicate: () => void; onMove: (by: -1 | 1) => void
}

// QuestionCard is one question: as it will read, or open for editing.
function QuestionCard({ q, quiz, open, first, last, earlier, onOpen, onChange, onRemove, onDuplicate, onMove }: CardProps) {
  const set = (p: Partial<Question>) => onChange({ ...q, ...p })
  if (!open) {
    return (
      <button type="button" className="card forms-q forms-q-closed" data-surface="card" onClick={onOpen} aria-label={`Edit question: ${q.title || 'Untitled question'}`}>
        <span className="forms-q-title">{q.title || <span className="muted">Untitled question</span>}{q.required && <span className="forms-req" aria-label="required"> *</span>}</span>
        <span className="forms-q-meta muted"><Icon name={kindIcon(q.kind)} size={16} />{kindName(q.kind)}{q.showIf ? ' · Shown by a rule' : ''}{quiz && q.correct?.length ? ` · ${q.points ?? 1} ${(q.points ?? 1) === 1 ? 'point' : 'points'}` : ''}</span>
        <Preview q={q} />
      </button>
    )
  }
  const id = q.id
  return (
    <section className="card forms-q forms-q-open" data-surface="card" aria-label={`Question: ${q.title || 'Untitled question'}`}>
      <div className="forms-q-top">
        <div className="field grow">
          <label htmlFor={`${id}-title`}>Question</label>
          <input id={`${id}-title`} value={q.title} maxLength={500} autoFocus onChange={(e) => set({ title: e.target.value })} />
        </div>
        <div className="field forms-kind">
          <label htmlFor={`${id}-kind`}>Kind</label>
          <select id={`${id}-kind`} value={q.kind} onChange={(e) => onChange(retype(q, e.target.value as Kind))}>
            {kinds.map((k) => <option key={k.id} value={k.id}>{k.name}</option>)}
          </select>
        </div>
      </div>
      <div className="field">
        <label htmlFor={`${id}-help`}>Help text</label>
        <input id={`${id}-help`} value={q.help ?? ''} maxLength={2000} onChange={(e) => set({ help: e.target.value })} />
      </div>
      <KindSettings q={q} set={set} />
      {quiz && scorable(q.kind) && <Suspense fallback={null}><QuizKey q={q} set={set} /></Suspense>}
      <RuleEditor rule={q.showIf} earlier={earlier} label="Show this question only if" onChange={(showIf) => set({ showIf })} />
      <div className="forms-q-foot">
        <label className="check-row"><Switch checked={!!q.required} label="Required" onChange={(v) => set({ required: v })} /> Required</label>
        <span className="grow" />
        <IconButton icon="arrowUp" label="Move up" disabled={first} onClick={() => onMove(-1)} />
        <IconButton icon="arrowDown" label="Move down" disabled={last} onClick={() => onMove(1)} />
        <IconButton icon="duplicate" label="Duplicate" onClick={onDuplicate} />
        <IconButton icon="trash" label="Remove question" onClick={onRemove} />
      </div>
    </section>
  )
}

// Preview is a closed question's answer as it will look, drawn without
// fields.
function Preview({ q }: { q: Question }) {
  switch (q.kind) {
    case 'single': case 'multiple': case 'dropdown': case 'ranking': {
      const shown = [...(q.choices ?? []), ...(q.other ? [otherChoice] : [])]
      return <span className="forms-preview">{shown.slice(0, 6).map((c, i) => <span key={c} className="forms-chip">{q.kind === 'ranking' ? `${i + 1}. ${c}` : c}</span>)}{shown.length > 6 && <span className="muted">…</span>}</span>
    }
    case 'scale':
      return <span className="forms-preview muted">{q.min ?? 1} to {q.max ?? 5}</span>
    case 'rating':
      return <span className="forms-preview muted" aria-hidden>★★★★★</span>
    case 'grid':
      return <span className="forms-preview muted">{q.rows?.length ?? 0} rows × {q.choices?.length ?? 0} columns</span>
  }
  return null
}

// KindSettings is what a kind needs: choices, a scale's ends, limits.
function KindSettings({ q, set }: { q: Question; set: (p: Partial<Question>) => void }) {
  const id = q.id
  const num = (v: string) => (v.trim() === '' ? undefined : Number(v))
  const limits = (label: [string, string]) => (
    <div className="forms-pair">
      <div className="field"><label htmlFor={`${id}-min`}>{label[0]}</label>
        <input id={`${id}-min`} inputMode="decimal" value={q.min ?? ''} onChange={(e) => set({ min: num(e.target.value) })} /></div>
      <div className="field"><label htmlFor={`${id}-max`}>{label[1]}</label>
        <input id={`${id}-max`} inputMode="decimal" value={q.max ?? ''} onChange={(e) => set({ max: num(e.target.value) })} /></div>
    </div>
  )
  // Other: a choice of the person's own words, kept beside the answer.
  const other = <label className="check-row"><Switch checked={!!q.other} label="Offer Other" onChange={(v) => set({ other: v || undefined })} /> Offer Other</label>
  switch (q.kind) {
    case 'single':
      return <><ListEditor label="Choices" items={q.choices ?? []} add="Add choice" onChange={(choices) => set({ choices })} />{other}</>
    case 'dropdown':
      return <ListEditor label="Choices" items={q.choices ?? []} add="Add choice" onChange={(choices) => set({ choices })} />
    case 'multiple':
      return <><ListEditor label="Choices" items={q.choices ?? []} add="Add choice" onChange={(choices) => set({ choices })} />{other}{limits(['Least to choose', 'Most to choose'])}</>
    case 'ranking':
      return <ListEditor label="Items" items={q.choices ?? []} add="Add item" least={2} onChange={(choices) => set({ choices })} />
    case 'grid':
      return (
        <>
          <div className="forms-pair forms-grid-lists">
            <ListEditor label="Rows" items={q.rows ?? []} add="Add row" onChange={(rows) => set({ rows })} />
            <ListEditor label="Columns" items={q.choices ?? []} add="Add column" onChange={(choices) => set({ choices })} />
          </div>
          <label className="check-row"><Switch checked={!!q.multiple} label="Several per row" onChange={(v) => set({ multiple: v })} /> Several per row</label>
        </>
      )
    case 'scale':
      return (
        <>
          <div className="forms-pair">
            <div className="field"><label htmlFor={`${id}-lo`}>From</label>
              <select id={`${id}-lo`} value={q.min ?? 1} onChange={(e) => set({ min: Number(e.target.value) })}>{[0, 1].map((n) => <option key={n}>{n}</option>)}</select></div>
            <div className="field"><label htmlFor={`${id}-hi`}>To</label>
              <select id={`${id}-hi`} value={q.max ?? 5} onChange={(e) => set({ max: Number(e.target.value) })}>{[2, 3, 4, 5, 6, 7, 8, 9, 10].map((n) => <option key={n}>{n}</option>)}</select></div>
          </div>
          <div className="forms-pair">
            <div className="field"><label htmlFor={`${id}-low`}>Label at the start</label><input id={`${id}-low`} value={q.lowLabel ?? ''} maxLength={60} onChange={(e) => set({ lowLabel: e.target.value })} /></div>
            <div className="field"><label htmlFor={`${id}-high`}>Label at the end</label><input id={`${id}-high`} value={q.highLabel ?? ''} maxLength={60} onChange={(e) => set({ highLabel: e.target.value })} /></div>
          </div>
        </>
      )
    case 'number':
      return limits(['Least', 'Most'])
    case 'long':
      return limits(['Fewest characters', 'Most characters'])
    case 'short':
      return (
        <>
          {limits(['Fewest characters', 'Most characters'])}
          <div className="forms-pair">
            <div className="field"><label htmlFor={`${id}-pattern`}>Pattern</label>
              <input id={`${id}-pattern`} className="forms-mono" value={q.pattern ?? ''} maxLength={500} placeholder="[A-Z]{2}[0-9]{4}" onChange={(e) => set({ pattern: e.target.value })} /></div>
            <div className="field"><label htmlFor={`${id}-message`}>Message when it does not match</label>
              <input id={`${id}-message`} value={q.message ?? ''} maxLength={200} onChange={(e) => set({ message: e.target.value })} /></div>
          </div>
        </>
      )
    case 'file':
      return (
        <div className="forms-pair">
          <div className="field"><label htmlFor={`${id}-types`}>File types</label>
            <input id={`${id}-types`} value={(q.types ?? []).join(', ')} placeholder="pdf, docx, jpg"
              onChange={(e) => set({ types: e.target.value.split(/[\s,]+/).map((t) => t.replace(/^\./, '').toLowerCase()).filter(Boolean) })} /></div>
          <div className="field"><label htmlFor={`${id}-mb`}>Largest file (MB)</label>
            <input id={`${id}-mb`} inputMode="numeric" value={q.maxMb ?? 10} onChange={(e) => set({ maxMb: Math.max(1, Math.min(50, Number(e.target.value) || 1)) })} /></div>
        </div>
      )
  }
  return null
}

// ListEditor edits a list of names (choices, a grid's rows): Enter adds
// the next one, as Google Forms does.
function ListEditor({ label, items, add, least = 1, onChange }: { label: string; items: string[]; add: string; least?: number; onChange: (items: string[]) => void }) {
  const refs = useRef<(HTMLInputElement | null)[]>([])
  const [focus, setFocus] = useState<number | null>(null)
  useEffect(() => {
    if (focus !== null) refs.current[focus]?.focus()
    setFocus(null)
  }, [focus, items.length])
  const append = (at: number) => {
    const next = [...items.slice(0, at), `${label === 'Choices' ? 'Option' : label.slice(0, -1)} ${items.length + 1}`, ...items.slice(at)]
    onChange(next)
    setFocus(at)
  }
  return (
    <fieldset className="field forms-list-editor">
      <legend>{label}</legend>
      {items.map((it, i) => (
        <div key={i} className="forms-list-row">
          <input ref={(el) => { refs.current[i] = el }} value={it} maxLength={255} aria-label={`${label}: ${i + 1}`}
            onChange={(e) => onChange(items.map((x, j) => (j === i ? e.target.value : x)))}
            onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); append(i + 1) } }} />
          <IconButton icon="x" label={`Remove ${it || 'empty'}`} disabled={items.length <= least} onClick={() => onChange(items.filter((_, j) => j !== i))} />
        </div>
      ))}
      <Button kind="ghost" icon="plus" onClick={() => append(items.length)}>{add}</Button>
    </fieldset>
  )
}

// RuleEditor is "show only if": conditions on earlier questions, all or
// any of them.
function RuleEditor({ rule, earlier, label, onChange }: { rule: Rule | undefined; earlier: Question[]; label: string; onChange: (r: Rule | undefined) => void }) {
  const usable = earlier.filter((q) => q.title.trim() !== '')
  if (!rule) {
    if (usable.length === 0) return null
    return (
      <div className="forms-rule-off">
        <Button kind="ghost" icon="filter" onClick={() => onChange({ match: 'all', conditions: [firstCondition(usable[usable.length - 1])] })}>{label}…</Button>
      </div>
    )
  }
  const setCond = (i: number, c: Condition) => onChange({ ...rule, conditions: rule.conditions.map((x, j) => (j === i ? c : x)) })
  return (
    <fieldset className="field forms-rule">
      <legend>{label}</legend>
      {rule.conditions.length > 1 && (
        <div className="field forms-rule-match">
          <label htmlFor={`${label}-match`}>Match</label>
          <select id={`${label}-match`} value={rule.match} onChange={(e) => onChange({ ...rule, match: e.target.value as Rule['match'] })}>
            <option value="all">All of these</option>
            <option value="any">Any of these</option>
          </select>
        </div>
      )}
      {rule.conditions.map((c, i) => {
        const q = usable.find((x) => x.id === c.question) ?? earlier.find((x) => x.id === c.question)
        const ops = q ? opsOf(q.kind) : []
        const needsValue = c.op !== 'answered' && c.op !== 'empty'
        return (
          <div key={i} className="forms-cond" role="group" aria-label={`Condition ${i + 1}`}>
            <select aria-label="Question" value={c.question} onChange={(e) => {
              const nq = usable.find((x) => x.id === e.target.value)
              if (nq) setCond(i, firstCondition(nq))
            }}>
              {usable.map((x) => <option key={x.id} value={x.id}>{x.title}</option>)}
            </select>
            <select aria-label="Test" value={c.op} onChange={(e) => setCond(i, { ...c, op: e.target.value as Condition['op'] })}>
              {ops.map((o) => <option key={o.op} value={o.op}>{o.name}</option>)}
            </select>
            {needsValue && q && <ValueInput q={q} value={c.value ?? ''} onChange={(value) => setCond(i, { ...c, value })} />}
            <IconButton icon="x" label={`Remove condition ${i + 1}`} onClick={() => {
              const rest = rule.conditions.filter((_, j) => j !== i)
              onChange(rest.length ? { ...rule, conditions: rest } : undefined)
            }} />
          </div>
        )
      })}
      {rule.conditions.length < 10 && (
        <Button kind="ghost" icon="plus" onClick={() => onChange({ ...rule, conditions: [...rule.conditions, firstCondition(usable[usable.length - 1])] })}>Add condition</Button>
      )}
    </fieldset>
  )
}

// firstCondition is a new condition on a question: its first test, with
// its first choice where it has choices.
function firstCondition(q: Question): Condition {
  const op = opsOf(q.kind)[0].op
  const value = op === 'answered' ? undefined : q.choices?.[0] ?? (q.kind === 'scale' || q.kind === 'rating' ? String(q.min ?? 1) : '')
  return { question: q.id, op, value }
}

// ValueInput is the value a condition compares with, as its question
// takes it.
function ValueInput({ q, value, onChange }: { q: Question; value: string; onChange: (v: string) => void }) {
  if ((q.kind === 'single' || q.kind === 'dropdown' || q.kind === 'multiple') && q.choices) {
    return (
      <select aria-label="Value" value={value} onChange={(e) => onChange(e.target.value)}>
        {[...q.choices, ...(q.other ? [otherChoice] : [])].map((c) => <option key={c} value={c}>{c}</option>)}
      </select>
    )
  }
  const type = q.kind === 'date' ? 'date' : q.kind === 'time' ? 'time' : 'text'
  const mode = q.kind === 'number' || q.kind === 'scale' || q.kind === 'rating' ? 'decimal' : undefined
  return <input aria-label="Value" type={type} inputMode={mode} value={value} maxLength={500} onChange={(e) => onChange(e.target.value)} />
}

