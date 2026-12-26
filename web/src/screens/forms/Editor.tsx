// The Questions tab: the form edited as it will look, one column of
// cards (the title, then each section and its questions), as Google Forms
// and Microsoft Forms. A question opens for editing where it stands (no
// dialogs; Question.tsx); the rest show as they will read. Changes are
// saved by themselves (useDraft), and what is taken away comes back with
// the note's Undo.
import { lazy, memo, Suspense, useLayoutEffect, useRef, useState } from 'react'
import { Icon } from '../../ui/icons'
import { RowMenu } from '../../ui/rowmenu'
import { Button, ErrorText, IconButton, toast } from '../../ui/ui'
import { kindIcon, kindName, kinds, newId, newQuestion, otherChoice, type Body, type Kind, type Question, type Section } from './fapi'
import { chosenAs, cleanRules, conditions, namingOf, type Naming } from './draft'
import { useDraft } from './useDraft'
import { Attention } from './Attention'
import type { FormProps } from './Forms'

// An open question, a section's rule and the header picture: in the parts' chunk
// (parts.ts), so the first draw of a form stays small.
const OpenQuestion = lazy(() => import('./parts').then((m) => ({ default: m.OpenQuestion })))
const RuleEditor = lazy(() => import('./parts').then((m) => ({ default: m.RuleEditor })))
const HeaderPicture = lazy(() => import('./parts').then((m) => ({ default: m.HeaderPicture })))

const cardOf = (id: string) => document.getElementById(`${id}-card`)

export function Editor({ form, onSaved, onStatus, flusher }: FormProps) {
  const { draft, latest, change, error, save } = useDraft(form, onSaved, onStatus, flusher)
  const [open, setOpen] = useState<string | null>(null)
  // Add question's menu of kinds: where it opens and for which section.
  const [adding, setAdding] = useState<{ si: number; at: { x: number; y: number } } | null>(null)
  const editable = form.level !== 'read'
  // The choice being typed over, so its rules follow it (draft.ts).
  const naming = useRef<Naming | null>(null)

  // A question opened or moved stays where it was on the screen while the
  // cards round it change (one above closes, two change places), so Move
  // can be pressed again and nothing jumps under the pointer; a new one
  // comes into view whole.
  const hold = useRef<{ id: string; top?: number; by?: number } | null>(null)
  useLayoutEffect(() => {
    const h = hold.current
    const card = h && cardOf(h.id)
    if (!h || !card) return
    hold.current = null
    if (h.by) {
      const [press, other] = [h.by, -h.by].map((by) => card.querySelector<HTMLButtonElement>(`[data-move="${by}"]`))
      ;(press?.disabled ? other : press)?.focus({ preventScroll: true })
    }
    if (h.top === undefined) card.scrollIntoView({ block: 'nearest' })
    else window.scrollBy(0, card.getBoundingClientRect().top - h.top)
  })
  const show = (id: string) => {
    hold.current = { id, top: cardOf(id)?.getBoundingClientRect().top }
    setOpen(id)
  }

  const body = draft.body
  // setBody keeps the form with this body. What was taken away (gone) and
  // rules that no longer fit are said, with Undo: it puts back what this
  // change took and keeps what was typed since.
  const setBody = (b: Body, gone?: string) => {
    naming.current = null
    const before = draft
    const after = { ...draft, body: cleanRules(b) }
    change(after)
    const rules = conditions(after.body) < conditions(b)
    if (gone || rules) {
      toast(gone ? gone + (rules ? ', with the rules that used it' : '') : 'A rule that no longer fits was removed',
        { label: 'Undo', run: () => void import('./parts').then((m) => change(m.merge(after, latest.current, before))) })
    }
  }
  const setSection = (si: number, s: Section, gone?: string) => setBody({ sections: body.sections.map((x, i) => (i === si ? s : x)) }, gone)
  const setQuestion = (si: number, qi: number, q: Question, typed?: number) => {
    const next = { sections: body.sections.map((s, i) => (i === si ? { ...s, questions: s.questions.map((x, j) => (j === qi ? q : x)) } : s)) }
    if (typed === undefined) return setBody(next)
    if (naming.current?.question !== q.id || naming.current.choice !== typed) naming.current = namingOf(body, q.id, typed)
    change({ ...draft, body: cleanRules(chosenAs(next, naming.current)) })
  }
  const insert = (si: number, at: number, q: Question) => {
    const s = body.sections[si]
    setSection(si, { ...s, questions: [...s.questions.slice(0, at), q, ...s.questions.slice(at)] })
    hold.current = { id: q.id }
    setOpen(q.id)
  }
  const removeQuestion = (si: number, qi: number) => {
    setSection(si, { ...body.sections[si], questions: body.sections[si].questions.filter((_, i) => i !== qi) }, 'Question removed')
    setOpen(null)
  }
  // move takes a question one place up or down, across sections too.
  const move = (si: number, qi: number, by: -1 | 1) => {
    const s = body.sections.map((x) => ({ ...x, questions: [...x.questions] }))
    const [q] = s[si].questions.splice(qi, 1)
    if (by < 0 && qi === 0) s[si - 1].questions.push(q)
    else if (by > 0 && qi === s[si].questions.length) s[si + 1].questions.unshift(q)
    else s[si].questions.splice(qi + by, 0, q)
    hold.current = { id: q.id, top: cardOf(q.id)?.getBoundingClientRect().top, by }
    setBody({ sections: s })
  }
  const addSection = () => {
    const s: Section = { id: newId('s'), title: '', questions: [newQuestion('single', '')] }
    setBody({ sections: [...body.sections, s] })
    hold.current = { id: s.questions[0].id }
    setOpen(s.questions[0].id)
  }
  const removeSection = (si: number) => {
    // Its questions join the section before it, as Google Forms does.
    const s = body.sections.map((x) => ({ ...x, questions: [...x.questions] }))
    s[si - 1].questions.push(...s[si].questions)
    s.splice(si, 1)
    setBody({ sections: s }, 'Section removed')
  }

  // before: the questions above a place, for its rule.
  const before = (si: number, qi: number) =>
    body.sections.flatMap((s, i) => s.questions.filter((_, j) => i < si || (i === si && j < qi)))

  return (
    <div className="forms-editor">
      <Attention items={form.attention} repair={editable ? () => { change(draft); void save() } : undefined} />
      <Suspense fallback={<div className="forms-header-room" />}><HeaderPicture form={form} onSaved={onSaved} editable={editable} /></Suspense>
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
          {s.questions.map((q, qi) => {
            const closed = <ClosedQuestion key={q.id} q={q} quiz={!!form.settings.quiz} onOpen={show} />
            return open !== q.id ? closed : (
              <Suspense key={q.id} fallback={closed}>
                <OpenQuestion q={q} quiz={!!form.settings.quiz} earlier={before(si, qi)}
                  onChange={(x, typed) => setQuestion(si, qi, x, typed)} onRemove={() => removeQuestion(si, qi)}
                  onDuplicate={() => insert(si, qi + 1, { ...structuredClone(q), id: newId('q'), columns: undefined })} onMove={(by) => move(si, qi, by)}
                  first={si === 0 && qi === 0} last={si === body.sections.length - 1 && qi === s.questions.length - 1} />
              </Suspense>
            )
          })}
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
      {error ? <div className="forms-refused"><ErrorText error={error} /></div> : null}
      {adding && (
        <RowMenu at={adding.at} close={() => setAdding(null)}
          actions={kinds.map((k) => ({ label: k.name, icon: k.icon, run: () => insert(adding.si, body.sections[adding.si].questions.length, newQuestion(k.id as Kind, '')) }))} />
      )}
    </div>
  )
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
      <Suspense fallback={null}><RuleEditor rule={section.showIf} earlier={earlier} label="Show this section only if" onChange={(showIf) => onChange({ ...section, showIf })} /></Suspense>
    </section>
  )
}

// ClosedQuestion is a question as it will read; a press opens it. Drawn
// again only when the question itself changed: typing in a form of a
// hundred draws one card.
const ClosedQuestion = memo(function ClosedQuestion({ q, quiz, onOpen }: { q: Question; quiz: boolean; onOpen: (id: string) => void }) {
  return (
    <button type="button" id={`${q.id}-card`} className="card forms-q forms-q-closed" data-surface="card" onClick={() => onOpen(q.id)} aria-label={`Edit question: ${q.title || 'Untitled question'}`}>
      <span className="forms-q-title">{q.title || <span className="muted">Untitled question</span>}{q.required && <span className="forms-req" aria-label="required"> *</span>}</span>
      <span className="forms-q-meta muted"><Icon name={kindIcon(q.kind)} size={16} />{kindName(q.kind)}{q.showIf ? ' · Shown by a rule' : ''}{quiz && q.correct?.length ? ` · ${q.points ?? 1} ${(q.points ?? 1) === 1 ? 'point' : 'points'}` : ''}</span>
      <Preview q={q} />
    </button>
  )
}, (a, b) => a.q === b.q && a.quiz === b.quiz)

// Preview is a closed question's answer as it will look, drawn without
// fields.
function Preview({ q }: { q: Question }) {
  switch (q.kind) {
    case 'single': case 'multiple': case 'dropdown': case 'ranking': {
      const shown = [...(q.choices ?? []), ...(q.other ? [otherChoice] : [])]
      return <span className="forms-preview">{shown.slice(0, 6).map((c, i) => <span key={i} className="forms-chip">{q.kind === 'ranking' ? `${i + 1}. ${c}` : c}</span>)}{shown.length > 6 && <span className="muted">…</span>}</span>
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
