// A question open for editing in the editor's column: its title, kind and
// help, what its kind needs (choices, a scale's ends, limits), a quiz's
// answer key, its rule, and Required, Move, Duplicate and Remove at its
// foot. In the parts' chunk (parts.ts), loaded beside the editor.
import { useEffect, useRef, useState } from 'react'
import { IconButton, Button, Switch, toast } from '../../ui/ui'
import { kinds, newQuestion, type Kind, type Question } from './fapi'
import QuizKey from './QuizKey'
import { RuleEditor } from './Rules'
import { readNumber, readWhole, Typed } from './Typed'

/** The kinds an answer key fits (the server's scorable). */
const scorable = (k: Kind) => k === 'single' || k === 'dropdown' || k === 'multiple' || k === 'short' || k === 'number'

// retype changes a question's kind, keeping its title, help, rule and
// whatever the new kind can use (its choices between the choice kinds).
// A grid has a column for each row, which are no other question's.
function retype(q: Question, kind: Kind): Question {
  const fresh = newQuestion(kind, q.title)
  const choiceKinds: Kind[] = ['single', 'multiple', 'dropdown', 'grid', 'ranking']
  const keeps = choiceKinds.includes(kind) && q.choices?.length && (kind !== 'ranking' || q.choices.length >= 2)
  return {
    ...fresh, id: q.id, help: q.help, required: q.required, showIf: q.showIf, columns: q.kind === 'grid' || kind === 'grid' ? undefined : q.columns,
    choices: keeps ? q.choices : fresh.choices,
    other: (kind === 'single' || kind === 'multiple') && q.other ? true : undefined,
  }
}

export type OpenProps = {
  q: Question; quiz: boolean; first: boolean; last: boolean; earlier: Question[]
  /** typed: the choice being typed over, whose rules and key follow it. */
  onChange: (q: Question, typed?: number) => void
  onRemove: () => void; onDuplicate: () => void; onMove: (by: -1 | 1) => void
}

export default function OpenQuestion({ q, quiz, first, last, earlier, onChange, onRemove, onDuplicate, onMove }: OpenProps) {
  const set = (p: Partial<Question>, typed?: number) => onChange({ ...q, ...p }, typed)
  const id = q.id
  return (
    <section id={`${id}-card`} className="card forms-q forms-q-open" data-surface="card" aria-label={`Question: ${q.title || 'Untitled question'}`}>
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
      {quiz && scorable(q.kind) && <QuizKey q={q} set={set} />}
      <RuleEditor rule={q.showIf} earlier={earlier} label="Show this question only if" onChange={(showIf) => set({ showIf })} />
      <div className="forms-q-foot">
        <label className="check-row"><Switch checked={!!q.required} label="Required" onChange={(v) => set({ required: v })} /> Required</label>
        <span className="grow" />
        <IconButton icon="arrowUp" label="Move up" data-move="-1" disabled={first} onClick={() => onMove(-1)} />
        <IconButton icon="arrowDown" label="Move down" data-move="1" disabled={last} onClick={() => onMove(1)} />
        <IconButton icon="duplicate" label="Duplicate" onClick={onDuplicate} />
        <IconButton icon="trash" label="Remove question" onClick={onRemove} />
      </div>
    </section>
  )
}

// KindSettings is what a kind needs: choices, a scale's ends, limits.
function KindSettings({ q, set }: { q: Question; set: (p: Partial<Question>, typed?: number) => void }) {
  const id = q.id
  // A phone's number keypad has no minus: a number's ends take the whole
  // keyboard, how many characters or choices the keypad.
  const end = (which: 'min' | 'max', label: string) => (
    <div className="field"><label htmlFor={`${id}-${which}`}>{label}</label>
      <Typed id={`${id}-${which}`} inputMode={q.kind === 'number' ? undefined : 'numeric'} value={q[which]} show={(n) => String(n ?? '')} read={readNumber}
        onChange={(n) => set(which === 'min' ? { min: n } : { max: n })} /></div>
  )
  const limits = (label: [string, string]) => <div className="forms-pair">{end('min', label[0])}{end('max', label[1])}</div>
  // A choice typed over says which it was, so its rules follow it.
  const named = (choices: string[], typed?: number) => set({ choices }, typed)
  const choices = <ListEditor label="Choices" one="Option" items={q.choices ?? []} onChange={named} />
  // Other: a choice of the person's own words, kept beside the answer.
  const other = <label className="check-row"><Switch checked={!!q.other} label="Offer Other" onChange={(v) => set({ other: v || undefined })} /> Offer Other</label>
  switch (q.kind) {
    case 'single':
      return <>{choices}{other}</>
    case 'dropdown':
      return choices
    case 'multiple':
      return <>{choices}{other}{limits(['Least to choose', 'Most to choose'])}</>
    case 'ranking':
      return <ListEditor label="Items" one="Item" items={q.choices ?? []} least={2} most={20} onChange={named} />
    case 'grid':
      return (
        <>
          <div className="forms-pair forms-grid-lists">
            <ListEditor label="Rows" one="Row" items={q.rows ?? []} most={30} length={100}
              // Each row's answers stay in its own column, wherever it stands.
              onChange={(rows, _, from) => set({ rows, columns: from ? from.map((i) => q.columns?.[i] ?? 0) : q.columns })} />
            <ListEditor label="Columns" one="Column" items={q.choices ?? []} onChange={named} />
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
            <Typed id={`${id}-types`} value={q.types} show={(t) => (t ?? []).join(', ')} placeholder="pdf, docx, jpg" autoCapitalize="none"
              read={(text) => text.split(/[\s,;]+/).map((t) => t.replace(/^\./, '').toLowerCase()).filter(Boolean)} onChange={(types) => set({ types })} /></div>
          <div className="field"><label htmlFor={`${id}-mb`}>Largest file (MB)</label>
            <Typed id={`${id}-mb`} inputMode="numeric" value={q.maxMb ?? 10} show={String} read={readWhole(50)} onChange={(maxMb) => set({ maxMb })} /></div>
        </div>
      )
  }
  return null
}

// A name the editor gave (Option 3), selected when its field is entered:
// typing takes its place.
const given = /^(Option|Item|Row|Column) \d+$/

// ListEditor edits a list of names (choices, a grid's rows): Enter adds
// the next one, Backspace in an empty one takes it out, and a list pasted
// from a document or a sheet becomes one name a line. one is a name in
// one word; most how many the list takes. onChange says which name was
// typed over or, when names came or went, where each stood (-1: new).
function ListEditor({ label, one, items, least = 1, most = 100, length = 255, onChange }: {
  label: string; one: string; items: string[]; least?: number; most?: number; length?: number; onChange: (items: string[], typed?: number, from?: number[]) => void
}) {
  const refs = useRef<(HTMLInputElement | null)[]>([])
  const [focus, setFocus] = useState<number | null>(null)
  useEffect(() => {
    if (focus !== null) refs.current[focus]?.focus()
    setFocus(null)
  }, [focus, items.length])
  const places = items.map((_, i) => i)
  const append = (at: number) => {
    if (items.length >= most) return
    let n = items.length + 1
    while (items.includes(`${one} ${n}`)) n++
    onChange([...items.slice(0, at), `${one} ${n}`, ...items.slice(at)], undefined, [...places.slice(0, at), -1, ...places.slice(at)])
    setFocus(at)
  }
  const remove = (i: number) => onChange(items.filter((_, j) => j !== i), undefined, places.filter((j) => j !== i))
  const paste = (i: number, text: string) => {
    // Bullets and numbers of a copied list are not part of its names.
    const lines = text.split(/\r?\n/).map((x) => x.replace(/^\s*([-*•‣◦]|\d{1,3}[.)])\s+/, '').trim().slice(0, length)).filter(Boolean)
    const keep = items[i].trim() === '' || given.test(items[i]) ? i : i + 1
    const next = [...items.slice(0, keep), ...lines, ...items.slice(i + 1)]
    if (next.length > most) toast(`Only the first ${most} were kept`)
    onChange(next.slice(0, most), undefined, [...places.slice(0, keep), ...lines.map((_, k) => (keep + k === i ? i : -1)), ...places.slice(i + 1)].slice(0, most))
    setFocus(Math.min(keep + lines.length, most) - 1)
  }
  const plain = items.map((x) => x.trim().toLowerCase())
  const repeated = (i: number) => plain[i] !== '' && plain.indexOf(plain[i]) < i
  return (
    <fieldset className="field forms-list-editor">
      <legend>{label}</legend>
      {items.map((it, i) => (
        <div key={i} className="forms-list-row">
          <input ref={(el) => { refs.current[i] = el }} value={it} maxLength={length} aria-label={`${label}: ${i + 1}`} aria-invalid={repeated(i) || undefined}
            enterKeyHint="next"
            onFocus={(e) => { if (given.test(it)) e.target.select() }}
            onChange={(e) => onChange(items.map((x, j) => (j === i ? e.target.value : x)), i)}
            onPaste={(e) => {
              const text = e.clipboardData.getData('text')
              if (!/\S\s*\n\s*\S/.test(text)) return
              e.preventDefault()
              paste(i, text)
            }}
            onKeyDown={(e) => {
              if (e.nativeEvent.isComposing) return
              if (e.key === 'Enter') { e.preventDefault(); append(i + 1) }
              if (e.key === 'Backspace' && it === '' && items.length > least) { e.preventDefault(); remove(i); setFocus(Math.max(0, i - 1)) }
            }} />
          <IconButton icon="x" label={`Remove ${it || 'empty'}`} disabled={items.length <= least} onClick={() => remove(i)} />
        </div>
      ))}
      {items.some((_, i) => repeated(i)) && <p className="field-error" role="alert">The same name twice: only one is kept</p>}
      <Button kind="ghost" icon="plus" disabled={items.length >= most} onClick={() => append(items.length)}>Add {one === 'Option' ? 'choice' : one.toLowerCase()}</Button>
    </fieldset>
  )
}
