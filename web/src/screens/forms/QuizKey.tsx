// A quiz question's answer key in the editor (the server's Question
// Correct and Points, internal/forms quiz.go): the right choices of a
// choice question, the texts taken as right for a short answer, the one
// right number, and what a right answer is worth. Shown only when the form
// is a quiz; in the parts' chunk (parts.ts).
import { Field } from '../../ui/ui'
import type { Question } from './fapi'

export default function QuizKey({ q, set }: { q: Question; set: (p: Partial<Question>) => void }) {
  const correct = q.correct ?? []
  const toggle = (c: string, on: boolean) => set({ correct: on ? [...correct, c] : correct.filter((x) => x !== c) })
  let key
  switch (q.kind) {
    case 'single': case 'dropdown': case 'multiple':
      key = (
        <div className="forms-key-choices">
          {(q.choices ?? []).filter((c) => c.trim() !== '').map((c) => (
            <label key={c} className="check-row forms-key-choice">
              <input type="checkbox" checked={correct.includes(c)} onChange={(e) => toggle(c, e.target.checked)} /> {c}
            </label>
          ))}
        </div>
      )
      break
    case 'short':
      key = (
        <div className="field">
          <label htmlFor={`${q.id}-right`}>Right answers, one a line</label>
          <textarea id={`${q.id}-right`} rows={2} value={correct.join('\n')} onChange={(e) => set({ correct: e.target.value.split('\n') })} />
        </div>
      )
      break
    case 'number':
      key = <Field label="Right answer" inputMode="decimal" value={correct[0] ?? ''} onChange={(e) => set({ correct: e.target.value.trim() ? [e.target.value.trim()] : [] })} />
      break
    default:
      return null
  }
  return (
    <fieldset className="forms-key">
      <legend>{q.kind === 'multiple' ? 'Answer key: every right choice' : 'Answer key'}</legend>
      {key}
      <Field label="Points" type="number" inputMode="numeric" min={1} max={1000} className="forms-points" value={q.points ?? 1}
        onChange={(e) => set({ points: Math.max(1, Math.min(1000, Math.trunc(Number(e.target.value) || 1))) })} />
    </fieldset>
  )
}
