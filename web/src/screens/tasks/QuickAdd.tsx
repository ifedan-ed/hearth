// Quick add, as Todoist's: one line, read as it is typed. The server
// reads it (tapi.parse, internal/quickadd), so what is highlighted is what
// is saved: dates and repeats, #list, /section, @labels and p1-p4 are
// marked in the line, and what they mean shows as chips under it.
// The highlight is a copy of the text behind the field, its words
// transparent and the marks' backgrounds showing through. The copy is in
// the flow and gives the box its height; the field lies over it, so a long
// line wraps onto more lines (a phone shows it from its first word to its
// last) and grows with its text, the marks wrapping the same way. It is a
// textarea for the wrapping only: Enter adds the task, and a newline never
// gets in (a pasted one becomes a space).
import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { Icon } from '../../ui/icons'
import { Button } from '../../ui/ui'
import { dueLabel, priorityName, tapi, type QuickRead } from './tapi'

// A reading is asked for once typing pauses this long.
const pause = 120

export function QuickAdd({ list, placeholder, listName, onAdd, inputRef }: {
  list: number
  placeholder: string
  // listName names a list by its id (for the chip when #list moves the task).
  listName: (id: number) => string
  // onAdd makes the task; the reading is the latest for this text, if any.
  onAdd: (text: string, read: QuickRead | null) => Promise<boolean>
  inputRef?: React.RefObject<HTMLTextAreaElement | null>
}) {
  const [text, setText] = useState('')
  const [read, setRead] = useState<{ list: number; text: string; r: QuickRead } | null>(null)
  // Enter leaves the line free for another task while the write is in
  // flight. Recover failed lines in their own list when the line is free,
  // never over a newer draft. Retrying always takes an explicit Add.
  const [failed, setFailed] = useState<{ list: number; text: string }[]>([])
  const retry = !text && failed.find((draft) => draft.list === list)
  useEffect(() => {
    if (!retry) return
    setText(retry.text)
    setFailed((drafts) => drafts.filter((draft) => draft !== retry))
  }, [retry])

  // Read the line when typing pauses; a newer line cancels the older ask.
  useEffect(() => {
    if (!text.trim()) {
      setRead(null)
      return
    }
    const ctl = new AbortController()
    const t = setTimeout(() => {
      tapi.parse(list, text, ctl.signal).then((r) => setRead({ list, text, r }), () => {})
    }, pause)
    return () => {
      clearTimeout(t)
      ctl.abort()
    }
  }, [text, list])

  const current = read?.list === list && read.text === text ? read.r : null
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!text.trim()) return
    setText('')
    setRead(null)
    if (!await onAdd(text, current)) setFailed((drafts) => [...drafts, { list, text }])
  }

  // The line with its parts marked; a stale reading's marks are kept
  // only where they still fit the text.
  const marks: ReactNode[] = []
  const spans = read?.list === list ? read.r.spans ?? [] : []
  let at = 0
  for (const s of spans) {
    if (s.end > text.length || s.start < at) continue
    if (s.start > at) marks.push(text.slice(at, s.start))
    marks.push(<mark key={s.start} className={`qa-mark qa-${s.kind}`}>{text.slice(s.start, s.end)}</mark>)
    at = s.end
  }
  marks.push(text.slice(at) + ' ')

  const chips: { icon: Parameters<typeof Icon>[0]['name']; text: string; kind: string }[] = []
  if (current) {
    if (current.due) chips.push({ icon: 'calendarDay', text: dueLabel(current.due), kind: 'date' })
    if (current.rrule) chips.push({ icon: 'repeat', text: repeatText(current.rrule), kind: 'repeat' })
    if (current.list !== list) chips.push({ icon: 'list', text: listName(current.list), kind: 'list' })
    if (current.section) chips.push({ icon: 'section', text: current.section, kind: 'section' })
    for (const l of current.labels ?? []) chips.push({ icon: 'tag', text: l, kind: 'label' })
    if (current.priority !== undefined && current.priority !== null) chips.push({ icon: 'flag', text: priorityName(current.priority), kind: 'priority' })
  }

  return (
    <form className="tadd" onSubmit={submit}>
      <div className="tadd-line">
        <Icon name="plus" size={20} />
        <div className="qa-field">
          <div className="qa-mirror" aria-hidden="true">{marks}</div>
          <textarea ref={inputRef} value={text} rows={1} onChange={(e) => setText(e.target.value.replace(/[\r\n]+/g, ' '))} placeholder={placeholder}
            aria-label="Add a task" maxLength={1000} enterKeyHint="done" autoComplete="off" spellCheck={false}
            onKeyDown={(e) => { if (e.key === 'Enter' && !e.nativeEvent.isComposing) { e.preventDefault(); e.currentTarget.form?.requestSubmit() } }} />
        </div>
        {text.trim() && <Button kind="primary" type="submit">Add</Button>}
      </div>
      {chips.length > 0 && (
        <div className="qa-chips" aria-label="Read as">
          {chips.map((c, i) => <span key={i} className={`qa-chip qa-${c.kind}`}><Icon name={c.icon} size={14} />{c.text}</span>)}
        </div>
      )}
    </form>
  )
}

// repeatText says a rule briefly: Every day, Every 2 weeks on Mon, Fri.
export function repeatText(rule: string): string {
  const parts = Object.fromEntries(rule.split(';').map((p) => p.split('=') as [string, string]))
  const n = Number(parts.INTERVAL ?? 1)
  const unit = ({ DAILY: 'day', WEEKLY: 'week', MONTHLY: 'month', YEARLY: 'year' } as Record<string, string>)[parts.FREQ] ?? ''
  if (!unit) return 'Repeats'
  let s = n > 1 ? `Every ${n} ${unit}s` : `Every ${unit}`
  const names: Record<string, string> = { MO: 'Mon', TU: 'Tue', WE: 'Wed', TH: 'Thu', FR: 'Fri', SA: 'Sat', SU: 'Sun' }
  if (parts.BYDAY) {
    const days = parts.BYDAY.split(',')
    s = days.join(',') === 'MO,TU,WE,TH,FR' && n === 1 ? 'Every weekday' : `${s} on ${days.map((d) => names[d] ?? d).join(', ')}`
  }
  if (parts.BYMONTHDAY && !parts.BYMONTH) s += ` on day ${parts.BYMONTHDAY}`
  return s
}
