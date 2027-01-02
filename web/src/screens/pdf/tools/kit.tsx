// The pieces every PDF tool form is built from: a job that shows how
// long it has been working and can be cancelled (the server's work stops
// with the request), a tool's place in a panel's list (one open at a
// time, label and control only), and the choice of pages a tool acts on.
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Icon, type IconName } from '../../../ui/icons'
import { Button, ErrorText } from '../../../ui/ui'

// A running job: what it is (which tool), the seconds since it began, a
// way to stop it, and the last result's words or error.
export type Job = {
  running: string
  seconds: number
  note: Record<string, string>
  error: unknown
  run: (what: string, fn: (signal: AbortSignal) => Promise<string | void>) => Promise<void>
  cancel: () => void
}

export function useJob(): Job {
  const [running, setRunning] = useState('')
  const [seconds, setSeconds] = useState(0)
  const [note, setNote] = useState<Record<string, string>>({})
  const [error, setError] = useState<unknown>(null)
  const ctrl = useRef<AbortController | null>(null)
  useEffect(() => {
    if (!running) return
    const start = Date.now()
    setSeconds(0)
    const t = setInterval(() => setSeconds(Math.floor((Date.now() - start) / 1000)), 1000)
    return () => clearInterval(t)
  }, [running])
  // A job still running when the panel closes is stopped with it.
  useEffect(() => () => ctrl.current?.abort(), [])
  const run = async (what: string, fn: (signal: AbortSignal) => Promise<string | void>) => {
    const c = new AbortController()
    ctrl.current = c
    setRunning(what)
    setError(null)
    setNote((n) => ({ ...n, [what]: '' }))
    try {
      const said = await fn(c.signal)
      setNote((n) => ({ ...n, [what]: said || (c.signal.aborted ? 'Cancelled' : '') }))
    } catch (e) {
      if (c.signal.aborted) setNote((n) => ({ ...n, [what]: 'Cancelled' }))
      else setError(e)
    } finally {
      if (ctrl.current === c) ctrl.current = null
      setRunning('')
    }
  }
  return { running, seconds, note, error, run, cancel: () => ctrl.current?.abort() }
}

// JobStatus shows a tool's job while it runs (with Cancel), then what it
// did, then its error.
export function JobStatus({ job, what }: { job: Job; what: string }) {
  if (job.running === what) {
    return (
      <div className="pdf-job" role="status">
        <span className="pdf-job-bar" aria-hidden="true" />
        <span>Working{job.seconds >= 2 ? ` · ${job.seconds} s` : '…'}</span>
        <Button kind="ghost" onClick={job.cancel}>Cancel</Button>
      </div>
    )
  }
  return (
    <>
      {job.note[what] && <p className="muted" role="status">{job.note[what]}</p>}
      {!job.running && job.error !== null && job.note[what] === '' && <ErrorText error={job.error} />}
    </>
  )
}

// Tool is one tool in a panel's list: its name opens its form below it.
export function Tool({ id, open, onOpen, icon, title, children }: { id: string; open: string; onOpen: (id: string) => void; icon: IconName; title: string; children: ReactNode }) {
  const shown = open === id
  // Asked for by the address (ToolsPanel), it may be far down the list.
  const place = useRef<HTMLElement>(null)
  useEffect(() => { if (open === id) place.current?.scrollIntoView({ block: 'nearest' }) }, []) // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <section ref={place} className="pdf-tool-item" data-tool={id}>
      <button type="button" className="pdf-acc" aria-expanded={shown} onClick={() => onOpen(shown ? '' : id)}>
        <Icon name={icon} size={20} />
        <span>{title}</span>
        <Icon name={shown ? 'chevronUp' : 'chevronDown'} size={18} />
      </button>
      {shown && <div className="pdf-acc-body stack">{children}</div>}
    </section>
  )
}

// parsePages reads "1-3, 6" as [1, 2, 3, 6] (in order, each once), or
// null when it names a page the document does not have or is not pages.
export function parsePages(text: string, count: number): number[] | null {
  const out = new Set<number>()
  const parts = text.split(',').map((p) => p.trim()).filter(Boolean)
  if (!parts.length) return null
  for (const p of parts) {
    const m = /^(\d+)\s*(?:-\s*(\d+))?$/.exec(p)
    if (!m) return null
    const a = Number(m[1])
    const b = m[2] ? Number(m[2]) : a
    if (a < 1 || b < a || b > count) return null
    for (let n = a; n <= b; n++) out.add(n)
  }
  return [...out].sort((x, y) => x - y)
}

// Pages is which pages a tool acts on: all, all but the first, or some.
export type PagesChoice = { which: 'all' | 'notFirst' | 'some'; text: string }

// pagesOf is the choice as page numbers: undefined for all, null when
// the typed pages are not pages of the document.
export function pagesOf(c: PagesChoice, count: number): number[] | undefined | null {
  if (c.which === 'all') return undefined
  if (c.which === 'notFirst') return count > 1 ? Array.from({ length: count - 1 }, (_, i) => i + 2) : null
  return parsePages(c.text, count)
}

export function PagesField({ value, onChange, count, notFirst }: { value: PagesChoice; onChange: (c: PagesChoice) => void; count: number; notFirst?: boolean }) {
  const bad = value.which === 'some' && value.text.trim() !== '' && parsePages(value.text, count) === null
  return (
    <div className="stack">
      <label className="pdf-label">Pages
        <select aria-label="Pages" value={value.which} onChange={(e) => onChange({ ...value, which: e.target.value as PagesChoice['which'] })}>
          <option value="all">All pages</option>
          {notFirst && count > 1 && <option value="notFirst">All but the first</option>}
          <option value="some">Some pages</option>
        </select>
      </label>
      {value.which === 'some' && (
        <label className="pdf-label">Page numbers
          <input className="pdf-input" inputMode="numeric" placeholder={count > 2 ? `1-${Math.min(3, count)}, ${count}` : '1'} value={value.text}
            aria-invalid={bad} onChange={(e) => onChange({ ...value, text: e.target.value })} />
        </label>
      )}
      {bad && <p className="pdf-note">Pages 1 to {count}</p>}
    </div>
  )
}
