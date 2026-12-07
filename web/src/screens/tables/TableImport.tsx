// The import dialog (internal/tables import.go): a CSV, TSV or Excel file
// into a new table, or its rows appended to a table. One dialog in three
// steps: the file (uploaded and read at once, with its progress), then its
// columns over the first rows, each with its guessed kind (or, into a
// table, the column it goes into) that the person may change or skip,
// then the run in the background, with its progress and Cancel, ending on
// a report of the rows left out. A sheet on phones, where the columns are
// a list instead of a table. Loaded on first use (Tables' Home, a table's
// menu), never with the grid.
import { useEffect, useMemo, useRef, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { download } from '../../lib/download'
import { on } from '../../lib/events'
import { useMedia } from '../../lib/media'
import { Button, Dialog, ErrorText, Field, useAction } from '../../ui/ui'
import './import.css'
import { columnKinds, type Column } from './tapi'

type Preview = Schemas['ImportPreview']
type State = Schemas['ImportState']
type Run = Schemas['ImportRun']
type Kind = NonNullable<Schemas['ImportColumn']['kind']>

/** A column of the file as the person has it: kept or skipped, its name and kind (a new table) or the table's column (key). */
type Plan = { skip: boolean; title: string; kind: Kind; key: string }

// The kinds a file's column may become (the server's ImportKinds), named
// as the column dialog names them.
const importKinds: Kind[] = ['text', 'note', 'number', 'currency', 'boolean', 'date', 'datetime', 'choice', 'multichoice', 'url', 'email', 'phone', 'rating']
const kindName = (k: string) => columnKinds.find((c) => c.kind === k)?.name ?? k
const n = new Intl.NumberFormat()
const ended = (s?: string) => s === 'done' || s === 'failed' || s === 'cancelled'

type Props = {
  open: boolean
  onClose: () => void
  /** Into this table (its columns); none: a new table. */
  table?: { id: number; columns: Column[] }
  /** The run ended with rows in this table. */
  onDone?: (tableId: number) => void
  /** A new table: open it. */
  onOpen?: (tableId: number) => void
  /** The dialog's title, where another app imports into its table (Forms: Import answers). */
  title?: string
}

export default function TableImport({ open, onClose, table, onDone, onOpen, title: named }: Props) {
  const phone = useMedia('(max-width: 720px)')
  const [preview, setPreview] = useState<Preview | null>(null)
  const [state, setState] = useState<State | null>(null)
  useEffect(() => { if (open) { setPreview(null); setState(null) } }, [open])
  const title = named ?? (!table ? 'Import a file' : 'Import rows')
  let body
  if (!preview) body = <Pick table={table} onPreview={setPreview} />
  else if (!state || state.state === 'staged') body = <Columns preview={preview} table={table} phone={phone} onStarted={setState} />
  else body = <Progress state={state} table={table} onState={setState} onBack={() => setState(null)} onClose={onClose} onDone={onDone} onOpen={onOpen} />
  return <Dialog open={open} wide="full" title={title} onClose={onClose}><div className="ti">{body}</div></Dialog>
}

// Pick: the file, uploaded as soon as it is chosen.
function Pick({ table, onPreview }: { table?: Props['table']; onPreview: (p: Preview) => void }) {
  const [sent, setSent] = useState(0)
  const [file, setFile] = useState<File | null>(null)
  const upload = useAction(async (f: File) => {
    setFile(f)
    setSent(0)
    const q = new URLSearchParams({ name: f.name })
    if (table) q.set('table', String(table.id))
    onPreview(await api<Preview>('POST', `/table-imports?${q}`, undefined, { raw: f, type: 'application/octet-stream', onProgress: setSent }))
  })
  const uploading = upload.busy && file && sent < file.size
  return (
    <div className="stack">
      <label className="field">
        <span>File</span>
        <input type="file" accept=".csv,.tsv,.txt,.tab,.xlsx,.xlsm,text/csv,application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" aria-label="File"
          disabled={upload.busy} onChange={(e) => { const f = e.target.files?.[0]; if (f) void upload.run(f) }} />
      </label>
      {upload.busy && file && (
        <div className="ti-progress">
          {/* While the server reads the file there is no measure: the bar runs without a value. */}
          <progress max={file.size || 1} value={uploading ? sent : undefined} aria-label={uploading ? 'Uploading' : 'Reading'} />
          <span className="muted">{uploading ? `${Math.floor((sent / (file.size || 1)) * 100)}%` : 'Reading'}</span>
        </div>
      )}
      <ErrorText error={upload.error} />
    </div>
  )
}

// Columns: the file's columns over its first rows, each the person's to
// name, change or skip; then Import.
function Columns({ preview, table, phone, onStarted }: { preview: Preview; table?: Props['table']; phone: boolean; onStarted: (s: State) => void }) {
  const [header, setHeader] = useState(preview.header)
  const [name, setName] = useState(() => preview.name.replace(/\.[^.]+$/, '').slice(0, 100) || 'Imported')
  const initial = (h: boolean): Plan[] => preview.columns.map((c) => ({
    skip: !!table && !c.match, title: h ? c.title : `Column ${c.index + 1}`, kind: c.guess.kind as Kind, key: c.match ?? '',
  }))
  const [plan, setPlan] = useState<Plan[]>(() => initial(preview.header))
  const set = (i: number, p: Partial<Plan>) => setPlan((all) => all.map((x, j) => (j === i ? { ...x, ...p } : x)))
  const targets = useMemo(() => (table?.columns ?? []).filter((c) => importKinds.includes(c.kind as Kind)), [table])
  const rows = header ? preview.sample.slice(1) : preview.sample.slice(0, 10)
  const total = preview.rows - (header ? 1 : 0)
  const kept = plan.filter((p) => !p.skip).length
  const start = useAction(async () => {
    const run: Run = {
      header, tz: Intl.DateTimeFormat().resolvedOptions().timeZone,
      ...(table ? { tableId: table.id } : { title: name.trim() }),
      columns: preview.columns.map((c, i) => {
        const p = plan[i]
        if (p.skip) return { index: c.index, skip: true }
        return table ? { index: c.index, key: p.key, monthFirst: c.guess.monthFirst }
          : { index: c.index, title: p.title.trim(), kind: p.kind, monthFirst: c.guess.monthFirst }
      }),
    }
    onStarted(await api<State>('POST', `/table-imports/${preview.id}/run`, run))
  })
  // One column's controls: its name and kind (a new table) or the
  // table's column it goes into; Skip either way.
  const controls = (i: number) => {
    const c = preview.columns[i]
    const p = plan[i]
    const label = p.title || `Column ${i + 1}`
    if (table) {
      return (
        <select aria-label={`${preview.columns[i].title}: goes into`} value={p.skip ? '' : p.key}
          onChange={(e) => set(i, e.target.value ? { skip: false, key: e.target.value } : { skip: true })}>
          <option value="">Skip</option>
          {targets.map((t) => <option key={t.key} value={t.key}>{t.title}</option>)}
        </select>
      )
    }
    return (
      <>
        <input aria-label={`Column ${i + 1}: name`} value={p.title} maxLength={100} disabled={p.skip} onChange={(e) => set(i, { title: e.target.value })} />
        <select aria-label={`${label}: kind`} value={p.skip ? '' : p.kind} onChange={(e) => set(i, e.target.value ? { skip: false, kind: e.target.value as Kind } : { skip: true })}>
          <option value="">Skip</option>
          {importKinds.filter((k) => k !== 'currency' || c.guess.currency).map((k) => <option key={k} value={k}>{kindName(k)}</option>)}
        </select>
      </>
    )
  }
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); void start.run() }}>
      {!table && <Field label="Name" required maxLength={100} value={name} onChange={(e) => setName(e.target.value)} />}
      <label className="check-row">
        <input type="checkbox" checked={header} onChange={(e) => { setHeader(e.target.checked); setPlan(initial(e.target.checked)) }} /> First row has the names
      </label>
      {phone ? (
        <ul className="ti-list" aria-label="Columns">
          {preview.columns.map((c, i) => (
            <li key={c.index} className={plan[i].skip ? 'ti-skip' : ''}>
              <div className="ti-controls">{controls(i)}</div>
              <span className="ti-eg muted">{rows.map((r) => r[i]).filter(Boolean).slice(0, 3).join(' · ')}</span>
            </li>
          ))}
        </ul>
      ) : (
        <div className="ti-scroll">
          <table className="ti-table" aria-label="Columns">
            <thead>
              <tr>{preview.columns.map((c, i) => <th key={c.index} className={plan[i].skip ? 'ti-skip' : ''}><div className="ti-controls">{controls(i)}</div></th>)}</tr>
            </thead>
            <tbody>
              {rows.map((r, j) => (
                <tr key={j}>{preview.columns.map((c, i) => <td key={c.index} className={plan[i].skip ? 'ti-skip' : ''}>{r[i]}</td>)}</tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <ErrorText error={start.error} />
      <div className="actions">
        <span className="muted ti-count">{n.format(total)} {total === 1 ? 'row' : 'rows'}</span>
        <Button kind="primary" type="submit" busy={start.busy} disabled={kept === 0 || (!table && !name.trim())}>Import</Button>
      </div>
    </form>
  )
}

// Progress: the run as it goes (the event stream, and a look every two
// seconds in case it is away), then its report.
function Progress({ state, table, onState, onBack, onClose, onDone, onOpen }: {
  state: State; table?: Props['table']; onState: (s: State) => void; onBack: () => void; onClose: () => void
  onDone?: (id: number) => void; onOpen?: (id: number) => void
}) {
  const id = state.id
  const done = ended(state.state)
  useEffect(() => {
    if (done) return
    // Progress from the stream; the report (its first rows left out) is
    // asked for once the run has ended.
    const settle = (s: State) => (ended(s.state) ? api<State>('GET', `/table-imports/${id}`).then(onState, () => onState(s)) : onState(s))
    const off = on('tables.import', (s: State) => { if (s.id === id) void settle(s) })
    const t = setInterval(() => { api<State>('GET', `/table-imports/${id}`).then((s) => { if (s.state !== state.state || s.done !== state.done) onState(s) }, () => {}) }, 2000)
    return () => { off(); clearInterval(t) }
  }, [id, done, state.state, state.done, onState])
  // The host hears once that rows are in (a table's grid fetches again).
  const told = useRef(false)
  useEffect(() => {
    if (state.state === 'done' && state.tableId && !told.current) { told.current = true; onDone?.(state.tableId) }
  }, [state.state, state.tableId, onDone])
  const cancel = useAction(async () => onState(await api<State>('POST', `/table-imports/${id}/cancel`)))

  if (!done) {
    const running = state.state === 'running' || state.state === 'cancelling'
    return (
      <div className="stack">
        <div className="ti-progress">
          <progress max={state.rows || 1} value={running ? state.done : undefined} aria-label="Importing" />
          <span className="muted" role="status">{running ? `${n.format(state.done)} of ${n.format(state.rows)}` : 'Waiting'}</span>
        </div>
        <ErrorText error={cancel.error} />
        <div className="actions">
          <Button onClick={() => void cancel.run()} busy={cancel.busy} disabled={state.state === 'cancelling'}>Cancel import</Button>
        </div>
      </div>
    )
  }
  if (state.state !== 'done') {
    return (
      <div className="stack">
        <p role="status">{state.state === 'cancelled' ? 'Cancelled' : state.error || 'The import stopped'}</p>
        <div className="actions">
          <Button onClick={onBack}>Back</Button>
          <Button kind="primary" onClick={onClose}>Close</Button>
        </div>
      </div>
    )
  }
  const problems = state.problems ?? []
  return (
    <div className="stack">
      <p role="status">{n.format(state.imported)} {state.imported === 1 ? 'row' : 'rows'} imported{state.skipped ? `, ${n.format(state.skipped)} left out` : ''}</p>
      {problems.length > 0 && (
        <section className="stack" aria-label="Left out">
          <ul className="ti-problems">
            {problems.map((p) => <li key={p.row}><span className="ti-row">Row {p.row}</span> {p.problem}</li>)}
          </ul>
          <div><Button icon="download" onClick={() => download(`/api/v1/table-imports/${id}/left-out`)}>Download rows left out</Button></div>
        </section>
      )}
      <div className="actions">
        {!table && state.tableId && onOpen ? <Button kind="primary" onClick={() => onOpen(state.tableId!)}>Open table</Button>
          : <Button kind="primary" onClick={onClose}>Done</Button>}
      </div>
    </div>
  )
}
