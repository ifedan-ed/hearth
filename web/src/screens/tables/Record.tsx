// A row's record. Loaded after the grid is shown (late.ts).
import { useEffect, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { AppSidebar } from '../../ui/layout'
import { ask, Button, Dialog, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { formatValue, ValueInput, type Names } from './columns'
import { tapi, type Column, type Row } from './tapi'

// same is whether two values of a cell are the same (none given is empty).
const same = (a: unknown, b: unknown) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null)

// Record is a row's whole record: every column, each saved as it is
// changed, and its earlier versions. In the side pane on a computer, a
// full sheet on a phone; with no row, a new one. Saves go one after the
// other, as the grid's do (start: what of it was typed in the grid), and a field being typed in when the record
// closes (a phone's Back gives it no blur) is saved then.
export function Record({ table, row, start, columns, names, phone, canAdd, onSaved, close }: {
  table: number; row?: Row; start?: Record<string, unknown>; columns: Column[]; names: Names; phone: boolean; canAdd: boolean
  onSaved: (r: Row, keys: string[]) => void; close: () => void
}) {
  const [draft, setDraft] = useState<Record<string, unknown>>(row?.data ?? start ?? {})
  const [current, setCurrent] = useState(row)
  const [versions, setVersions] = useState<null | Awaited<ReturnType<typeof tapi.versions>>>(null)
  const editable = current ? current.canEdit : canAdd
  const latest = useRef(row)
  // take shows the row as the server has it now; what was typed and not
  // saved yet stays.
  const take = (r: Row, sent: Record<string, unknown> = {}) => {
    const was = latest.current?.data ?? {}
    latest.current = r
    setCurrent(r)
    setDraft((d) => {
      const out = { ...d }
      for (const k of new Set([...Object.keys(was), ...Object.keys(r.data)])) if (same(d[k], was[k]) || (k in sent && same(d[k], sent[k]))) out[k] = r.data[k]
      return out
    })
  }
  // Changed meanwhile, in the grid or by someone else.
  useEffect(() => {
    if (row && latest.current && row.version > latest.current.version) take(row)
  }, [row])
  const queue = useRef<Promise<unknown>>(Promise.resolve())
  // The values on their way, so that leaving a field or closing the
  // record does not send one twice.
  const sending = useRef<Record<string, unknown>>({})
  const send = (data: Record<string, unknown>) => {
    Object.assign(sending.current, data)
    const job = queue.current.then(async () => {
      const write = () => tapi.patch(table, [{ id: latest.current!.id, version: latest.current!.version, data }])
      try {
        const [r] = await write().catch(async (e) => {
          if (!(e instanceof ApiError) || e.status !== 409) throw e
          // Someone else changed the row: taken as it is now, and saved over
          // it when what they changed is another value.
          const was = latest.current!.data
          take(await tapi.row(table, latest.current!.id))
          if (Object.keys(data).some((k) => !same(was[k], latest.current!.data[k]))) throw e
          return write()
        })
        take(r, data)
        onSaved(r, Object.keys(data))
      } finally {
        for (const k of Object.keys(data)) if (sending.current[k] === data[k]) delete sending.current[k]
      }
    })
    queue.current = job.catch(() => {})
    return job
  }
  // What was refused, by column: said under the field it is about.
  const [refused, setRefused] = useState<Record<string, unknown>>({})
  const saveField = async (key: string, v: unknown) => {
    const error = await send({ [key]: v }).then(() => null, (e: unknown) => e)
    setRefused((r) => ({ ...r, [key]: error }))
  }
  const unsaved = (key: string) => !!current && !same(draft[key], key in sending.current ? sending.current[key] : current.data[key])
  const flush = useRef(() => {})
  flush.current = () => {
    if (!editable) return
    const left = columns.filter((c) => c.kind !== 'calculated' && unsaved(c.key)).map((c) => [c.key, draft[c.key] ?? null])
    if (left.length) send(Object.fromEntries(left)).catch((e) => toast(e instanceof ApiError ? e.message : 'Not saved'))
  }
  useEffect(() => () => flush.current(), [])
  const create = useAction(async () => {
    const [r] = await tapi.add(table, [draft])
    onSaved(r, Object.keys(draft))
  })
  const fields = (
    <div className="stack tv-record">
      {columns.filter((c) => c.kind !== 'calculated' || current).map((c) => c.kind === 'calculated' || !editable ? (
        <div className="field" key={c.key}><span className="setting-label">{c.title}</span><span>{formatValue(c, current?.data[c.key], names) || '—'}</span></div>
      ) : (
        <div key={c.key} onBlur={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget as Node) && unsaved(c.key)) void saveField(c.key, draft[c.key] ?? null)
        }}>
          <ValueInput col={c} value={draft[c.key]} names={names} onChange={(v) => {
            setDraft((d) => ({ ...d, [c.key]: v }))
            // Choices, yes and no, and people are saved as they are picked.
            if (current && ['choice', 'boolean', 'multichoice', 'person', 'rating', 'lookup', 'date'].includes(c.kind)) void saveField(c.key, v ?? null)
          }} />
          <ErrorText error={refused[c.key]} />
        </div>
      ))}
      <ErrorText error={create.error} />
      {!current && <div className="actions"><Button kind="primary" onClick={() => void create.run()} busy={create.busy}>Add</Button></div>}
      {current && (
        <details className="tv-history" onToggle={(e) => { if ((e.target as HTMLDetailsElement).open && !versions) tapi.versions(table, current.id).then(setVersions, () => setVersions([])) }}>
          <summary>History</summary>
          {!versions ? <Loading /> : versions.length === 0 ? <p className="muted">No earlier versions</p> : (
            <ul className="tv-versions">{versions.map((v) => <li key={v.version}><span>{new Date(v.modified).toLocaleString()}</span> <span className="muted">{v.modifiedBy}</span></li>)}</ul>
          )}
        </details>
      )}
    </div>
  )
  // A new row that was begun is not thrown away without a question.
  const discard = (): true | Promise<boolean> => !!current || !Object.values(draft).some((v) => v !== null && v !== '') || ask('Discard the new row?', 'Discard')
  const title = current ? String(current.data.title ?? 'Untitled') : 'New row'
  if (phone) return <Dialog open title={title} onClose={close} guard={discard} wide="full">{fields}</Dialog>
  return <AppSidebar title={title} label="Row" onClose={() => void Promise.resolve(discard()).then((yes) => { if (yes) close() })}>{fields}</AppSidebar>
}
