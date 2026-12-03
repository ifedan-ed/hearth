// What a signing request's text field takes (internal/fieldrules, the
// same rules as Prepare form's): chosen by the sender in Request
// signatures beside the selected field, sent with the request, written
// into the PDF with the field and checked when the signer signs. The
// sender's choices stay in the page until Send, so a change is no edit
// of its own.
import { useEffect, useState } from 'react'
import { Field } from '../../ui/ui'
import { dateFormats, patternOf, ruleKinds, type DateFormat, type RuleKind, type Rules } from '../pdf/rules'

type Props = { rules: Rules | undefined; onChange: (r: Rules | undefined) => void }

// A number typed in a limit, or undefined for none.
const numberOf = (s: string) => (s.trim() === '' || Number.isNaN(Number(s)) ? undefined : Number(s))

export function RequestRules({ rules, onChange }: Props) {
  const r: Rules = rules ?? { kind: 'text', required: true }
  // What is typed in the limits, kept as text until it is left.
  const [min, setMin] = useState(r.min == null ? '' : String(r.min))
  const [max, setMax] = useState(r.max == null ? '' : String(r.max))
  const [pattern, setPattern] = useState(r.pattern ?? '')
  const [hint, setHint] = useState(r.hint ?? '')
  const [chars, setChars] = useState(r.maxChars ? String(r.maxChars) : '')
  useEffect(() => {
    setMin(r.min == null ? '' : String(r.min)); setMax(r.max == null ? '' : String(r.max))
    setPattern(r.pattern ?? ''); setHint(r.hint ?? ''); setChars(r.maxChars ? String(r.maxChars) : '')
  }, [rules])
  // emit sends the rules, or none for plain text without limits.
  const emit = (next: Rules) => {
    const plain = next.kind === 'text' && !next.maxChars
    onChange(plain ? undefined : { ...next, required: true })
  }
  const kind = (k: RuleKind) => emit({ kind: k, required: true, ...(k === 'date' ? { dateFormat: 'dd/mm/yyyy' as DateFormat } : {}), ...(k !== 'number' && k !== 'date' && r.maxChars ? { maxChars: r.maxChars } : {}) })
  const bad = r.kind === 'pattern' && pattern !== '' && !patternOf(pattern)
  return (
    <div className="stack">
      <label className="field"><span>Content</span>
        <select aria-label="Content" value={r.kind} onChange={(e) => kind(e.target.value as RuleKind)}>
          {ruleKinds.map((k) => <option key={k.id} value={k.id}>{k.label}</option>)}
        </select>
      </label>
      {r.kind === 'number' && (
        <div className="field-row">
          <Field label="Minimum" inputMode="decimal" value={min} onChange={(e) => setMin(e.target.value)} onBlur={() => emit({ ...r, min: numberOf(min) })} />
          <Field label="Maximum" inputMode="decimal" value={max} onChange={(e) => setMax(e.target.value)} onBlur={() => emit({ ...r, max: numberOf(max) })} />
        </div>
      )}
      {r.kind === 'date' && (
        <label className="field"><span>Date format</span>
          <select aria-label="Date format" value={r.dateFormat ?? 'dd/mm/yyyy'} onChange={(e) => emit({ ...r, dateFormat: e.target.value as DateFormat })}>
            {dateFormats.map((f) => <option key={f} value={f}>{f}</option>)}
          </select>
        </label>
      )}
      {r.kind === 'pattern' && (
        <>
          <Field label="Pattern" value={pattern} maxLength={300} spellCheck={false} autoCapitalize="off" error={bad ? 'This pattern is not a regular expression' : undefined}
            onChange={(e) => setPattern(e.target.value)} onBlur={() => { if (!bad) emit({ ...r, pattern }) }} />
          <Field label="Hint" value={hint} maxLength={200} onChange={(e) => setHint(e.target.value)} onBlur={() => emit({ ...r, hint: hint.trim() || undefined })} />
        </>
      )}
      {r.kind !== 'number' && r.kind !== 'date' && (
        <Field label="Max characters" inputMode="numeric" value={chars} onChange={(e) => setChars(e.target.value)}
          onBlur={() => emit({ ...r, maxChars: Math.max(0, Math.floor(Number(chars) || 0)) || undefined })} />
      )}
    </div>
  )
}
