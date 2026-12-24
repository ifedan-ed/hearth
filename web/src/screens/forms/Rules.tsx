// "Show this question only if" in the editor, on a question and on a
// section: conditions on the questions before it (the server's Rule,
// internal/forms logic.go).
import { useId } from 'react'
import { Button, IconButton } from '../../ui/ui'
import { opsOf, otherChoice, type Condition, type Question, type Rule } from './fapi'

// RuleEditor is "show only if": conditions on earlier questions, all or
// any of them.
export function RuleEditor({ rule, earlier, label, onChange }: { rule: Rule | undefined; earlier: Question[]; label: string; onChange: (r: Rule | undefined) => void }) {
  const id = useId()
  // A new condition starts with the nearest question that has a title.
  const nearest = earlier.filter((q) => q.title.trim() !== '').pop() ?? earlier[earlier.length - 1]
  if (!rule) {
    if (!nearest) return null
    return (
      <div className="forms-rule-off">
        <Button kind="ghost" icon="filter" onClick={() => onChange({ match: 'all', conditions: [firstCondition(nearest)] })}>{label}…</Button>
      </div>
    )
  }
  const setCond = (i: number, c: Condition) => onChange({ ...rule, conditions: rule.conditions.map((x, j) => (j === i ? c : x)) })
  return (
    <fieldset className="field forms-rule">
      <legend>{label}</legend>
      {rule.conditions.length > 1 && (
        <div className="field forms-rule-match">
          <label htmlFor={id}>Match</label>
          <select id={id} value={rule.match} onChange={(e) => onChange({ ...rule, match: e.target.value as Rule['match'] })}>
            <option value="all">All of these</option>
            <option value="any">Any of these</option>
          </select>
        </div>
      )}
      {rule.conditions.map((c, i) => {
        const q = earlier.find((x) => x.id === c.question)
        const ops = q ? opsOf(q.kind) : []
        const needsValue = c.op !== 'answered' && c.op !== 'empty'
        return (
          <div key={i} className="forms-cond" role="group" aria-label={`Condition ${i + 1}`}>
            <select aria-label="Question" value={c.question} onChange={(e) => {
              const nq = earlier.find((x) => x.id === e.target.value)
              if (nq) setCond(i, firstCondition(nq))
            }}>
              {earlier.map((x) => <option key={x.id} value={x.id}>{x.title || 'Untitled question'}</option>)}
            </select>
            <select aria-label="Test" value={c.op} onChange={(e) => {
              const op = e.target.value as Condition['op']
              // More or less than a number needs one to be saved.
              const number = q && (q.kind === 'number' || q.kind === 'scale' || q.kind === 'rating')
              setCond(i, { ...c, op, value: (op === 'gt' || op === 'lt') && number ? c.value || '0' : c.value })
            }}>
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
        <Button kind="ghost" icon="plus" onClick={() => onChange({ ...rule, conditions: [...rule.conditions, firstCondition(nearest)] })}>Add condition</Button>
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
        {[...q.choices, ...(q.other ? [otherChoice] : [])].map((c, i) => <option key={i} value={c}>{c}</option>)}
      </select>
    )
  }
  const type = q.kind === 'date' ? 'date' : q.kind === 'time' ? 'time' : 'text'
  const mode = q.kind === 'number' || q.kind === 'scale' || q.kind === 'rating' ? 'decimal' : undefined
  return <input aria-label="Value" type={type} inputMode={mode} value={value} maxLength={500} onChange={(e) => onChange(e.target.value)} />
}

