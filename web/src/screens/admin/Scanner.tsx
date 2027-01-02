// Virus scan (admins): whether clamd answers now and its signatures'
// version and date (the outage banner links here); how uploads are
// scanned (in the background, before accepting, off) and the largest file
// scanned; the queue of files waiting for their check and the verdict
// memory's size; the findings, each file deleted or the finding ignored
// (a finding's notification links to its row). clamd's own settings live in the
// deployment (deploy/clamav).
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { ago, when } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import { useRows } from '../../ui/find'
import { Button, ErrorText, toast, useAction } from '../../ui/ui'
import { NotSetUp, Waiting } from '../../ui/waiting'
import { size } from '../files/paths'
import '../settings/settings.css'
import './scanner.css'

type View = Schemas['ScannerOutputBody']
type Settings = Schemas['ScanSettings']
type Finding = Schemas['Finding']

const MB = 1024 * 1024

const modes: { value: Settings['mode']; label: string }[] = [
  { value: 'background', label: 'In the background' },
  { value: 'strict', label: 'Before accepting' },
  { value: 'off', label: 'Off' },
]

export function Scanner() {
  const { data, error, reload } = useData(() => api<View>('GET', '/admin/scan'))
  useUsable(data !== null || error !== null)
  // The queue moves by itself: look again while files wait.
  const moving = !!data && data.queue.waiting + data.queue.checking > 0
  useEffect(() => {
    if (!moving) return
    const t = setInterval(() => void reload(), 5000)
    return () => clearInterval(t)
  }, [moving, reload])
  // One look that failed leaves what is on the page, typed changes too.
  if (!data) return <Waiting error={error} retry={reload} />
  return (
    <div className="stack scanner">
      <Status data={data} />
      <SettingsForm data={data} reload={reload} />
      <Queue data={data} />
      <Findings items={data.findings} reload={reload} />
    </div>
  )
}

function Status({ data }: { data: View }) {
  if (!data.configured || !data.state) return <NotSetUp text="No virus scanner is set up on this server" settings="CLAMAV_ADDRESS" />
  const st = data.state
  const background = data.settings.mode === 'background'
  const status = st.answering ? <span className="badge badge-ok">Answering</span>
    : <span className="badge badge-warn">{st.down ? (background ? 'Not answering: new files are checked later' : 'Not answering: uploads refused') : 'Not answering'}</span>
  return (
    <>
      <div className="setting">
        <span className="setting-label">Status</span>
        {status}
      </div>
      {!st.answering && st.silentSince && (
        <div className="setting">
          <span className="setting-label">Silent since</span>
          <span>{ago(st.silentSince)}</span>
        </div>
      )}
      {st.version && (
        <div className="setting">
          <span className="setting-label">Signatures</span>
          <span className="scanner-version">{st.version}</span>
        </div>
      )}
    </>
  )
}

function SettingsForm({ data, reload }: { data: View; reload: () => Promise<void> }) {
  const [mode, setMode] = useState(data.settings.mode)
  const [mb, setMb] = useState(String(Math.round(data.settings.maxBytes / MB)))
  useEffect(() => {
    setMode(data.settings.mode)
    setMb(String(Math.round(data.settings.maxBytes / MB)))
  }, [data.settings.mode, data.settings.maxBytes])
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    await api('PUT', '/admin/scan/settings', { mode, maxBytes: Number(mb) * MB })
    await reload()
    toast('Saved')
  })
  const changed = mode !== data.settings.mode || Number(mb) * MB !== data.settings.maxBytes
  const short = data.queue.clamdShort
  return (
    <form className="stack" onSubmit={(e) => void save.run(e)}>
      <label className="setting">
        <span className="setting-label"><strong>Scan uploads</strong></span>
        <select value={mode} onChange={(e) => setMode(e.target.value as Settings['mode'])}>
          {modes.map((m) => <option key={m.value} value={m.value}>{m.label}</option>)}
        </select>
      </label>
      <label className="setting">
        <span className="setting-label"><strong>Largest file to scan</strong></span>
        <span className="setting-amount">
          <input type="number" inputMode="numeric" min={1} max={2000} step={1} required value={mb} aria-label="Largest file to scan, in MB"
            onChange={(e) => setMb(e.target.value)} />
          <span className="muted">MB</span>
        </span>
      </label>
      {short && (
        <p className="error-text">The scanner read only the start of a {size(data.queue.clamdShortBytes ?? 0)} file ({ago(short)}): its own size limit is below this setting.</p>
      )}
      {changed && (
        <div className="row">
          <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
        </div>
      )}
      <ErrorText error={save.error} />
    </form>
  )
}

function Queue({ data }: { data: View }) {
  const q = data.queue
  return (
    <div className="stack" aria-label="Queue">
      <div className="setting"><span className="setting-label">Waiting</span><span>{q.waiting}</span></div>
      <div className="setting"><span className="setting-label">Checking now</span><span>{q.checking}</span></div>
      <div className="setting"><span className="setting-label">Contents remembered</span><span>{q.remembered}</span></div>
    </div>
  )
}

// Findings: files the scan found something in. They stay readable;
// Delete moves the file to the trash, Ignore dismisses a false alarm.
function Findings({ items, reload }: { items: Finding[] | null; reload: () => Promise<void> }) {
  const act = useAction(async (it: Finding, how: 'ignore' | 'delete') => {
    if (how === 'delete') {
      await api('DELETE', `/admin/scan/findings/${it.id}`)
      toast(`${it.name} moved to the trash`)
    } else {
      await api('POST', `/admin/scan/findings/${it.id}/ignore`)
      toast(`${it.name}: finding ignored`)
    }
    await reload()
  })
  // A notification's link names one (#f12): its page is turned to.
  const asked = Number(location.hash.slice(2))
  const list = useRows(items, (it) => [it.name, it.owner, it.storage, it.path, it.signature].join(' '), 'Search findings', { open: asked, is: (it) => it.id === asked })
  return (
    <section className="stack" aria-label="Viruses found">
      <h3 className="scanner-head">Viruses found</h3>
      {list.find}
      {(items ?? []).length === 0 ? <p className="muted">None</p> : (
        <ul className="scanner-q">
          {list.rows.map((it) => (
            <li key={it.id} id={`f${it.id}`} className="setting">
              <div className="scanner-q-what">
                <strong>{it.name}</strong>
                <span className="muted small">{it.owner || it.storage} · {it.path}{it.version ? ' · an old version' : ''}</span>
                <span className="small scanner-q-found">
                  <span className="badge badge-warn">{it.signature}</span>
                  <time dateTime={it.foundAt} title={when(it.foundAt)}>{ago(it.foundAt)}</time>
                  {it.foundBy === 'rescan' && <span className="muted">newer signatures</span>}
                </span>
              </div>
              <div className="row scanner-q-act">
                <Button onClick={() => void act.run(it, 'ignore')}>Ignore</Button>
                <Button kind="danger" onClick={() => void act.run(it, 'delete')}>Delete</Button>
              </div>
            </li>
          ))}
        </ul>
      )}
      {list.pager}
      <ErrorText error={act.error} />
    </section>
  )
}
