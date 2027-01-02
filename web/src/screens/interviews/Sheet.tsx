// An interviewer's score sheet on one applicant (docs/interviews-plan.md,
// "Scores"): the application, a mark from 1 to 5 for each criterion, notes,
// and Done, which sends it and brings the others' sheets. It stands beside
// the call (over it on a phone) or, from the timetable, in a dialog, and
// saves as it is filled in (sheet.ts).
import { lazy, Suspense, useEffect, useMemo, useState, type ReactNode } from 'react'
import { api, ApiError } from '../../api/client'
import { usePhone } from '../../lib/media'
import { Icon } from '../../ui/icons'
import { Button, Dialog, ErrorText, IconButton, Loading } from '../../ui/ui'
import type { MyItem } from './iapi'
import { keeperOf, type Draft, type SheetView, type State } from './sheet'
import './scores.css'

const PdfView = lazy(() => import('../files/PdfView'))

const MARKS = [1, 2, 3, 4, 5]

export default function Sheet({ base, item, call, onClose }: { base: string; item: Pick<MyItem, 'applicant' | 'with'>; call?: boolean; onClose: () => void }) {
  const phone = usePhone()
  const at = `${base}/applicants/${item.applicant}`
  const name = item.with.join(' and ')
  const [paper, setPaper] = useState(false)
  const form = <Form key={at} at={at} paper={paper} onPaper={() => setPaper(!paper)} />
  const pdf = <Suspense fallback={<Loading />}><PdfView url={`/api/v1${at}/application`} /></Suspense>
  if (call) {
    return (
      <>
        <Panel name="iv-sheet" title={name} label={`Scores for ${name}`} onClose={onClose}>{form}</Panel>
        {paper && <Panel name="iv-paper" title="Application" label={`Application of ${name}`} onClose={() => setPaper(false)}>{pdf}</Panel>}
      </>
    )
  }
  return (
    <Dialog open title={name} page="back" wide={paper && !phone ? 'full' : undefined} onClose={onClose}>
      <div className={paper && !phone ? 'iv-both' : undefined}>
        {paper && !phone && <div className="iv-pdf">{pdf}</div>}
        {form}
      </div>
      {paper && phone && <Dialog open title="Application" page="back" onClose={() => setPaper(false)}><div className="iv-pdf">{pdf}</div></Dialog>}
    </Dialog>
  )
}

function Panel({ name, title, label, onClose, children }: { name: string; title: string; label: string; onClose: () => void; children: ReactNode }) {
  return (
    <aside className={`iv-panel ${name}`} data-surface="panel" aria-label={label}>
      <header><h2>{title}</h2><IconButton icon="x" label={`Close ${title}`} onClick={onClose} /></header>
      <div className="iv-panel-body">{children}</div>
    </aside>
  )
}

function Form({ at, paper, onPaper }: { at: string; paper: boolean; onPaper: () => void }) {
  const url = `${at}/sheet`
  const keeper = useMemo(() => keeperOf(url), [url])
  const [view, setView] = useState<SheetView | null>(null)
  // What the form holds: what this browser still has to send, else the
  // server's sheet. Nothing can be marked before it is known: a save
  // replaces the whole sheet.
  const [draft, setDraft] = useState<Draft | null>(keeper.waiting)
  const [state, setState] = useState<State | null>(null)
  const [error, setError] = useState<unknown>(null)
  // Done was pressed and is not answered yet.
  const [sending, setSending] = useState(false)
  useEffect(() => {
    let gone = false
    const show = (v: SheetView) => {
      setView(v)
      setDraft((d) => d ?? keeper.waiting ?? { marks: v.marks, notes: v.notes, done: false })
    }
    const read = () => api<SheetView>('GET', url).then((v) => { if (!gone) show(v) })
    keeper.told = (s, v, e) => {
      setState(s)
      setError(e ?? null)
      if (v) show(v)
      if (s !== 'saving') setSending(false)
      // Refused: the sheet as it is now, read only when scoring is closed.
      if (e instanceof ApiError) void read().catch(() => {})
    }
    // What was typed before it was closed goes first.
    void keeper.flush().then(read).catch((e) => { if (!gone) setError(e) })
    const hide = () => { if (document.visibilityState === 'hidden') void keeper.flush() }
    document.addEventListener('visibilitychange', hide)
    return () => {
      gone = true
      keeper.told = null
      document.removeEventListener('visibilitychange', hide)
      void keeper.flush()
    }
  }, [url, keeper])
  if (!view || !draft) return error ? <ErrorText error={error} /> : <Loading />
  const put = (d: Draft, wait?: number) => {
    setDraft(d)
    keeper.put(d, wait)
  }
  const mark = (key: string, v: number) => {
    const marks = { ...draft.marks }
    // Pressed again, a mark is taken back.
    if (marks[key] === v) delete marks[key]
    else marks[key] = v
    put({ ...draft, marks, done: false })
  }
  return (
    <div className="iv-form">
      {view.file && <Button className="iv-file" icon="doc" aria-pressed={paper} onClick={onPaper}>Application.pdf</Button>}
      {view.criteria.map((c) => (
        <fieldset key={c.id} className="iv-marks" disabled={view.closed}>
          <legend>{c.name}</legend>
          {MARKS.map((v) => <button key={v} type="button" aria-pressed={draft.marks[c.id] === v} onClick={() => mark(String(c.id), v)}>{v}</button>)}
        </fieldset>
      ))}
      <div className="field">
        <label htmlFor="iv-notes">Notes</label>
        <textarea id="iv-notes" className="iv-names" rows={5} maxLength={10000} value={draft.notes} readOnly={view.closed} onChange={(e) => put({ ...draft, notes: e.target.value, done: false })} />
      </div>
      <ErrorText error={error} />
      <div className="iv-sent">
        <span role="status">{view.closed ? 'Scoring is closed' : state === 'saving' ? 'Saving' : state === 'failed' ? 'Not saved yet' : (state || view.done) && <><Icon name="check" size={16} />{view.done ? 'Sent' : 'Saved'}</>}</span>
        {!view.closed && !view.done && <Button kind="primary" busy={sending} disabled={!Object.keys(draft.marks).length} onClick={() => { setSending(true); put({ ...draft, done: true }, 0) }}>Done</Button>}
      </div>
      {view.others.length > 0 && (
        <section className="iv-others" aria-label="Other interviewers">
          <h3>Other interviewers</h3>
          {view.others.map((o, i) => (
            <div key={i}>
              <p><b>{o.name || 'Interviewer'}</b><span>{o.average?.toLocaleString(undefined, { minimumFractionDigits: 2 })}</span></p>
              <dl>{view.criteria.map((c) => <div key={c.id}><dt>{c.name}</dt><dd>{o.marks[c.id] ?? '–'}</dd></div>)}</dl>
              {o.notes && <p className="iv-note">{o.notes}</p>}
            </div>
          ))}
        </section>
      )}
    </div>
  )
}
