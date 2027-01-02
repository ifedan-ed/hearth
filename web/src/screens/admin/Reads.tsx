// The audit's other parts (docs/plans/organisations.md, O6): the reads of
// the people a policy with "Audit reads" covers, an export of the log or
// the reads as CSV or JSON Lines, how long entries are kept, and the check
// of the log's hash chain. Part of Administration, Audit log (its chunk).
import { useEffect, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { ago, when } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import type { Pages } from '../../ui/find'
import { Badge, Button, Dialog, Empty, ErrorText, Field, Loading, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'

type Read = Schemas['Read']

const KIND_WORDS: Record<string, string> = { file: 'File', mail: 'Message', contact: 'Contact', event: 'Event' }

// Reads lists the reads, newest first, by the audit's pages.
export function Reads({ pages }: { pages: Pages }) {
  const { data, error, reload } = useData(() => api<Schemas['ReadsOutputBody']>('GET', `/admin/audit/reads?${pages.query}`), [pages.query])
  useUsable(data !== null)
  const reads: Read[] = data?.reads ?? []
  if (data === null) return <Waiting error={error} retry={reload} />
  if (reads.length === 0 && pages.page === 1) return <Empty icon="list" text={pages.words ? 'Nothing found' : 'Nothing yet'} />
  return (
    <>
      <ul className="list audit" aria-label="Reads">
        {reads.map((r) => (
          <li key={r.id}>
            <span className="list-main"><span className="list-text">
              <span className="list-title">{r.action === 'downloaded' ? 'Downloaded' : 'Opened'} · {KIND_WORDS[r.kind] ?? r.kind}{r.targetName && <span className="muted"> · {r.targetName}</span>}</span>
              <span className="muted">{r.username} · {r.ip || 'no address'}</span>
            </span></span>
            <time className="muted list-meta" dateTime={r.at} title={when(r.at)}>{ago(r.at)}</time>
          </li>
        ))}
      </ul>
      {pages.pager(reads.length, data.total)}
    </>
  )
}

const day = (d: Date) => d.toISOString().slice(0, 10)

// ExportDialog downloads the log or the reads between two days. The
// export is recorded in the log by the server before its first byte.
export function ExportDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const today = day(new Date())
  const [f, setF] = useState({ what: 'log', format: 'csv', from: day(new Date(Date.now() - 30 * 864e5)), to: today })
  const href = `/api/v1/admin/audit/export?what=${f.what}&format=${f.format}&from=${f.from}&to=${f.to}`
  return (
    <Dialog open={open} title="Export" onClose={onClose}>
      <form className="stack" onSubmit={(e) => e.preventDefault()}>
        <div className="field">
          <label htmlFor="export-what">What</label>
          <select id="export-what" value={f.what} onChange={(e) => setF({ ...f, what: e.target.value })}>
            <option value="log">Audit log</option>
            <option value="reads">Reads</option>
          </select>
        </div>
        <div className="field-row">
          <Field label="From" type="date" className="grow" max={f.to} value={f.from} onChange={(e) => setF({ ...f, from: e.target.value })} />
          <Field label="To" type="date" className="grow" min={f.from} max={today} value={f.to} onChange={(e) => setF({ ...f, to: e.target.value })} />
        </div>
        <div className="field">
          <label htmlFor="export-format">Format</label>
          <select id="export-format" value={f.format} onChange={(e) => setF({ ...f, format: e.target.value })}>
            <option value="csv">CSV</option>
            <option value="jsonl">JSON Lines</option>
          </select>
        </div>
        <div className="actions">
          <a className="btn btn-primary" href={href} download onClick={onClose}>Download</a>
        </div>
      </form>
    </Dialog>
  )
}

// KeepDialog sets how long the log's and the reads' entries are kept.
export function KeepDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [days, setDays] = useState('')
  const load = useAction(async () => {
    const s = await api<Schemas['AuditSettingsOutputBody']>('GET', '/admin/audit/settings')
    setDays(s.keepDays ? String(s.keepDays) : '')
  })
  useEffect(() => {
    if (open) void load.run()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])
  const save = useAction(async () => {
    await api('PUT', '/admin/audit/settings', { keepDays: Math.max(0, Math.min(36500, Math.floor(Number(days) || 0))) })
    onClose()
  })
  return (
    <Dialog open={open} title="Keep entries" onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
        <Field label="Keep for (days)" type="number" inputMode="numeric" min={1} max={36500} placeholder="Always" value={days} onChange={(e) => setDays(e.target.value)} />
        <ErrorText error={load.error || save.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={save.busy} disabled={load.busy || !!load.error}>Save</Button></div>
      </form>
    </Dialog>
  )
}

type Report = Schemas['ChainReport']

const PROBLEM_WORDS: Record<string, string> = {
  changed: 'Changed', missing: 'Missing', start: 'Start removed', anchor: 'Anchor differs', unsealed: 'Not sealed',
}

// VerifyDialog checks the log's hash chain on the server (it seals what
// is committed first) and shows whether it holds; the check is recorded.
export function VerifyDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [rep, setRep] = useState<Report | null>(null)
  const check = useAction(async () => {
    setRep(null)
    setRep(await api<Report>('POST', '/admin/audit/verify'))
  })
  useEffect(() => {
    if (open) void check.run()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])
  return (
    <Dialog open={open} title="Verify" onClose={onClose}>
      <div className="stack">
        {check.busy && <Loading />}
        <ErrorText error={check.error} />
        {rep && (
          <>
            <p>
              <Badge tone={rep.ok ? 'ok' : 'warn'}>{rep.ok ? 'Intact' : 'Not intact'}</Badge>
              <span className="muted"> {rep.checked.toLocaleString()} entries{rep.anchors ? ` · ${rep.anchors} ${rep.anchors === 1 ? 'anchor' : 'anchors'}` : ''}</span>
            </p>
            {rep.problems.length > 0 && (
              <ul className="list" aria-label="Problems">
                {rep.problems.map((p, i) => (
                  <li key={i}>
                    <span className="list-main"><span className="list-text">
                      <span className="list-title">{PROBLEM_WORDS[p.kind] ?? p.kind}</span>
                      <span className="muted">{p.seq ? `Entry ${p.seq.toLocaleString()}` : ''}{p.count ? ` · ${p.count.toLocaleString()}` : ''}</span>
                    </span></span>
                  </li>
                ))}
              </ul>
            )}
          </>
        )}
        <div className="actions"><Button onClick={() => void check.run()} busy={check.busy}>Verify again</Button></div>
      </div>
    </Dialog>
  )
}
