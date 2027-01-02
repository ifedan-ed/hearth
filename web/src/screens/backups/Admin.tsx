// Administration, Backups (internal/backup): where the server's backup
// goes (Places.tsx), when it runs and how much is kept, the weekly restore test, the
// master key's copy, personal backups' hours and bandwidth, what a backup
// holds, its history, restores of a person or a folder, and the restore
// kit. Labels and controls only.
import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { ago, when } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { Badge, Button, Dialog, ErrorText, Field, Loading, Switch, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { allUsers } from '../admin/allUsers'
import { size } from '../files/paths'
import { MailForm } from './Mail'
import { Places } from './Places'
import { StateBadge, pad, partsDetail, type Overview, type Row } from './shared'
import { scheduleState } from './state'
import '../settings/settings.css'
import './backups.css'

type Plan = Schemas['Plan']

const days = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']
const kindLabel: Record<string, string> = { backup: 'Backup', mail: 'Mail', test: 'Restore test', restore: 'Restore' }

export function AdminBackups() {
  const { data, setData, error, reload } = useData(() => api<Overview>('GET', '/admin/backups'))
  useUsable(data !== null || error !== null)
  // A run, test or restore moves by itself: look again while one runs.
  const running = !!data?.history.some((r) => r.state === 'running')
  // After "Back up now" and the rest the job is queued and starts a moment
  // later: the page looks again until a new row shows.
  const [askedAfter, setAskedAfter] = useState<number | null>(null)
  const waiting = askedAfter !== null && (data?.history[0]?.id ?? 0) <= askedAfter
  useEffect(() => {
    if (!running && !waiting) return
    const t = setInterval(() => void reload(), 2000)
    return () => clearInterval(t)
  }, [running, waiting, reload])
  const asked = () => setAskedAfter(data?.history[0]?.id ?? 0)
  // One look that failed leaves what is on the page, and the next one is made.
  if (!data) return error ? <NotNow error={error} retry={reload} /> : <Loading />
  return (
    <div className="stack backups">
      {!data.enabled && <p className="error-text">Backups are off on this server (BACKUP_RESTIC).</p>}
      <Summary data={data} reload={reload} asked={asked} />
      <Places data={data} onSaved={setData} />
      <PlanForm data={data} onSaved={setData} />
      {data.mail && <MailForm data={data} mail={data.mail} onSaved={setData} asked={asked} />}
      <Contents data={data} />
      <History rows={data.history} />
    </div>
  )
}

function lastOf(rows: Row[], kind: string) {
  return rows.find((r) => r.kind === kind && r.state !== 'running')
}

function Summary({ data, reload, asked }: { data: Overview; reload: () => Promise<unknown>; asked: () => void }) {
  const backup = lastOf(data.history, 'backup')
  const test = lastOf(data.history, 'test')
  const runningNow = data.history.find((r) => r.state === 'running')
  const [restoring, setRestoring] = useState(false)
  const now = useAction(async (what: 'run' | 'test') => {
    await api('POST', `/admin/backups/${what}`)
    asked()
    toast(what === 'run' ? 'Backup started' : 'Restore test started')
    await reload()
  })
  const kit = useAction(async () => {
    const k = await api<unknown>('GET', '/admin/backups/kit')
    const url = URL.createObjectURL(new Blob([JSON.stringify(k, null, 2)], { type: 'application/json' }))
    const a = document.createElement('a')
    a.href = url
    a.download = 'hearth-restore-kit.json'
    a.click()
    URL.revokeObjectURL(url)
  })
  const ready = data.enabled && data.places.length > 0
  const nightly = scheduleState(data)
  return (
    <section className="stack" aria-label="State">
      <div className="setting">
        <span className="setting-label"><strong>Nightly backups</strong></span>
        <Badge tone={nightly.on ? 'ok' : 'warn'}>{nightly.label}</Badge>
      </div>
      <div className="setting">
        <span className="setting-label"><strong>Last backup</strong>{backup && <span>{ago(backup.started)}</span>}</span>
        <StateBadge row={runningNow?.kind === 'backup' ? runningNow : backup} stale={!nightly.on} />
      </div>
      <div className="setting">
        <span className="setting-label"><strong>Last restore test</strong>{test && <span>{ago(test.started)}</span>}</span>
        <StateBadge row={runningNow?.kind === 'test' ? runningNow : test} stale={!nightly.on} />
      </div>
      {(data.nextRun || data.nextTest) && (
        <div className="setting">
          <span className="setting-label"><strong>Next</strong></span>
          <span className="muted small">
            {data.nextRun && <>Backup {when(data.nextRun)}</>}
            {data.nextRun && data.nextTest && ' · '}
            {data.nextTest && <>Test {when(data.nextTest)}</>}
          </span>
        </div>
      )}
      <div className="actions backups-actions">
        <Button kind="primary" icon="archive" disabled={!ready} busy={now.busy} onClick={() => void now.run('run')}>Back up now</Button>
        <Button icon="check" disabled={!ready || (!backup && data.mail?.last?.state !== 'done')} onClick={() => void now.run('test')}>Test restore now</Button>
        <Button icon="restore" disabled={!ready || !backup} onClick={() => setRestoring(true)}>Restore files</Button>
        <Button icon="key" disabled={!ready} busy={kit.busy} onClick={() => void kit.run()}>Restore kit</Button>
      </div>
      <ErrorText error={now.error || kit.error} />
      <RestoreDialog open={restoring} places={data.places} onClose={() => setRestoring(false)} onQueued={() => { asked(); setRestoring(false); void reload() }} />
    </section>
  )
}

function NumberField({ label, value, min, max, onChange, id }: { label: string; value: number; min: number; max: number; id: string; onChange: (n: number) => void }) {
  return (
    <div className="field backups-num">
      <label htmlFor={id}>{label}</label>
      <input id={id} type="number" inputMode="numeric" min={min} max={max} value={value} onChange={(e) => onChange(Number(e.target.value))} />
    </div>
  )
}

function PlanForm({ data, onSaved }: { data: Overview; onSaved: (o: Overview) => void }) {
  const [p, setP] = useState<Plan>(data.settings)
  // Filled again only when the stored plan changed: the page is read again
  // while a backup runs and after every change on it, and what is being
  // typed here must outlive that.
  const saved = JSON.stringify(data.settings)
  useEffect(() => setP(data.settings), [saved]) // eslint-disable-line react-hooks/exhaustive-deps
  const set = (patch: Partial<Plan>) => setP({ ...p, ...patch })
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    onSaved(await api<Overview>('PUT', '/admin/backups/settings', p))
    toast('Saved')
  })
  const time = `${pad(p.hour)}:${pad(p.minute)}`
  return (
    <form className="stack backups-card" onSubmit={(e) => void save.run(e)} aria-label="When">
      <h3>When</h3>
      <div className="setting">
        <span className="setting-label"><strong>Every night</strong></span>
        <div className="row">
          <input aria-label="Time" type="time" value={time} disabled={!p.schedule}
            onChange={(e) => { const [h, m] = e.target.value.split(':').map(Number); if (!isNaN(h) && !isNaN(m)) set({ hour: h, minute: m }) }} />
          <Switch label="Every night" checked={p.schedule} onChange={(v) => set({ schedule: v })} />
        </div>
      </div>
      <div className="setting setting-block">
        <span className="setting-label"><strong>Keep</strong></span>
        <div className="backups-keep">
          <NumberField id="bk-d" label="Days" min={1} max={365} value={p.keepDaily} onChange={(n) => set({ keepDaily: n })} />
          <NumberField id="bk-w" label="Weeks" min={0} max={520} value={p.keepWeekly} onChange={(n) => set({ keepWeekly: n })} />
          <NumberField id="bk-m" label="Months" min={0} max={240} value={p.keepMonthly} onChange={(n) => set({ keepMonthly: n })} />
          <NumberField id="bk-y" label="Years" min={0} max={100} value={p.keepYearly} onChange={(n) => set({ keepYearly: n })} />
        </div>
      </div>
      <div className="setting">
        <span className="setting-label"><strong>Weekly restore test</strong></span>
        <div className="row">
          <select aria-label="Day" value={p.testWeekday} disabled={!p.test} onChange={(e) => set({ testWeekday: Number(e.target.value) })}>
            {days.map((d, i) => <option key={d} value={i}>{d}</option>)}
          </select>
          <select aria-label="Hour" value={p.testHour} disabled={!p.test} onChange={(e) => set({ testHour: Number(e.target.value) })}>
            {Array.from({ length: 24 }, (_, h) => <option key={h} value={h}>{pad(h)}:00</option>)}
          </select>
          <Switch label="Weekly restore test" checked={p.test} onChange={(v) => set({ test: v })} />
        </div>
      </div>
      <Field id="bk-recipient" label="Master key copy: age public key" value={p.keyRecipient} spellCheck={false} autoComplete="off"
        placeholder="age1…" onChange={(e) => set({ keyRecipient: e.target.value })} />
      <div className="backups-keep">
        <NumberField id="bk-up" label="Upload limit (KiB/s, 0 none)" min={0} max={10485760} value={p.uploadKiB} onChange={(n) => set({ uploadKiB: n })} />
      </div>
      <h3>Personal backups</h3>
      <div className="backups-keep">
        <Field id="bk-hours" label="Hours" value={p.personalHours} pattern="\d\d:\d\d-\d\d:\d\d" placeholder="01:00-07:00"
          onChange={(e) => set({ personalHours: e.target.value })} />
        <NumberField id="bk-pkib" label="Bandwidth (KiB/s)" min={64} max={1048576} value={p.personalKiB} onChange={(n) => set({ personalKiB: n })} />
      </div>
      {data.zone && <p className="muted small">Time zone: {data.zone}</p>}
      <div className="actions"><span className="grow" /><Button kind="primary" type="submit" busy={save.busy}>Save</Button></div>
      <ErrorText error={save.error} />
    </form>
  )
}

function Contents({ data }: { data: Overview }) {
  return (
    <section className="stack backups-card" aria-label="In each backup">
      <h3>In each backup</h3>
      <ul className="backups-parts">
        {data.parts.map((p) => (
          <li key={p.name}>
            <Icon name="check" />
            <span><strong>{p.title}</strong>{p.covers.length > 0 && <span className="muted small"> · {p.covers.join(', ')}</span>}</span>
          </li>
        ))}
        <li>
          <Icon name="key" />
          <span><strong>Master key</strong><span className="muted small"> · {data.settings.keyRecipient ? 'Encrypted to your age key, in its own repository' : 'Not copied'}</span></span>
        </li>
        {data.notes.map((n) => (
          <li key={n.title} className="backups-left-out">
            <Icon name="x" />
            <span><strong>{n.title}</strong><span className="muted small"> · {n.text}</span></span>
          </li>
        ))}
      </ul>
    </section>
  )
}

// detail is one history row's figures in a few words.
function detail(r: Row): string {
  const rep = (r.report ?? {}) as Record<string, unknown>
  if (r.kind === 'backup' || r.kind === 'mail') return partsDetail(r)
  if (r.kind === 'test') {
    const checked = rep.filesChecked as number | undefined
    return [rep.place, rep.run && checked !== undefined && `${rep.tables ?? 0} tables · ${rep.filesMatched ?? 0}/${checked} files`,
      !!rep.mail && 'Mail read through'].filter(Boolean).join(' · ')
  }
  // A restore of calendars and contacts makes collections, not a folder.
  if (rep.collections !== undefined) return `${rep.collections} calendars and address books · ${rep.items ?? 0} items`
  const files = rep.files as number | undefined
  return files !== undefined ? `${files} files · ${rep.folder ?? ''}` : ''
}

function History({ rows }: { rows: Row[] }) {
  const [open, setOpen] = useState<number | null>(null)
  if (rows.length === 0) return null
  return (
    <section className="stack backups-card" aria-label="History">
      <h3>History</h3>
      <ul className="list backups-history">
        {rows.map((r) => (
          <li key={r.id} className="backups-history-row">
            <button type="button" className="list-main" aria-expanded={open === r.id} onClick={() => setOpen(open === r.id ? null : r.id)}>
              <span className="list-text">
                <span className="list-title">{kindLabel[r.kind] ?? r.kind} · {when(r.started)}</span>
                <span className="muted small">{r.state === 'failed' ? r.error : detail(r)}</span>
              </span>
              <StateBadge row={r} />
            </button>
            {open === r.id && <pre className="backups-report">{JSON.stringify(r.report, null, 2)}</pre>}
          </li>
        ))}
      </ul>
    </section>
  )
}

type Detail = Schemas['RunDetail']
type SnapEntry = Schemas['SnapshotEntry']

// RestoreDialog chooses a place when there are several, a backup, whose files (a person, a team folder),
// which folder, and whose files receive the "Restored" folder; for a
// person, their calendars and contacts instead, which come back as new
// calendars and address books beside the receiver's own.
export function RestoreDialog({ open, places, onClose, onQueued }: { open: boolean; places: Overview['places']; onClose: () => void; onQueued: () => void }) {
  const [chosen, setPlace] = useState(0)
  // At first one the last backup reached.
  const place = (places.find((p) => p.id === chosen) ?? places.find((p) => p.last && !p.last.error) ?? places[0])?.id ?? 0
  const runs = useData(async () => (open ? api<Schemas['BackupRunsOutputBody']>('GET', `/admin/backups/runs?place=${place}`) : null), [open, place])
  const people = useData(async () => (open ? allUsers() : null), [open])
  const [run, setRun] = useState('')
  const [source, setSource] = useState('')
  const [path, setPath] = useState('')
  const [what, setWhat] = useState<'files' | 'pim'>('files')
  const [into, setInto] = useState<number>(0)
  // The newest, and again when another place does not have the one chosen.
  useEffect(() => { if (runs.data && !runs.data.runs.some((r) => r.run === run)) setRun(runs.data.runs[0]?.run ?? '') }, [runs.data, run])
  const info = useData(async () => (open && run ? api<Detail>('GET', `/admin/backups/runs/${encodeURIComponent(run)}?place=${place}`) : null), [open, run, place])
  const sources = useMemo(() => [
    ...(info.data?.homes ?? []).map((h) => ({ key: `home:${h.id}`, label: h.displayName ? `${h.displayName} (${h.username})` : h.username, user: h.username })),
    ...(info.data?.teamFolders ?? []).map((t) => ({ key: `tf:${t.id}`, label: t.name, user: '' })),
  ], [info.data])
  useEffect(() => { setPath(''); if (!source.startsWith('home:')) setWhat('files') }, [source])
  useEffect(() => {
    // The person whose files they were, when they are still here; else
    // nobody, never the one of the source chosen before.
    const s = sources.find((x) => x.key === source)
    setInto(people.data?.find((u) => u.username === s?.user)?.id ?? 0)
  }, [source, sources, people.data])
  const list = useData(async () => (open && run && source && what === 'files'
    ? api<{ entries: SnapEntry[] }>('GET', `/admin/backups/runs/${encodeURIComponent(run)}/browse?place=${place}&storage=${encodeURIComponent(source)}&path=${encodeURIComponent(path)}`)
    : null), [open, run, source, path, what, place])
  const go = useAction(async () => {
    await api('POST', '/admin/backups/restore', { place, run, storage: source, path: what === 'files' ? path : '', into, what })
    toast('Restore started')
    onQueued()
  })
  const crumbs = path ? path.split('/') : []
  return (
    <Dialog open={open} title="Restore files" onClose={onClose} wide>
      <div className="stack">
        {places.length > 1 && (
          <div className="field">
            <label htmlFor="rs-place">Place</label>
            <select id="rs-place" value={place} onChange={(e) => { setPlace(Number(e.target.value)); setRun(''); setSource('') }}>
              {places.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
            </select>
          </div>
        )}
        <div className="field">
          <label htmlFor="rs-run">Backup</label>
          <select id="rs-run" value={run} onChange={(e) => { setRun(e.target.value); setSource('') }}>
            {(runs.data?.runs ?? []).map((r) => <option key={r.run} value={r.run}>{when(r.started)}</option>)}
          </select>
        </div>
        <div className="field">
          <label htmlFor="rs-src">Files of</label>
          <select id="rs-src" value={source} onChange={(e) => setSource(e.target.value)}>
            <option value="" disabled>Choose…</option>
            {sources.map((s) => <option key={s.key} value={s.key}>{s.label}</option>)}
          </select>
        </div>
        {source.startsWith('home:') && (
          <div className="field">
            <label htmlFor="rs-what">Restore</label>
            <select id="rs-what" value={what} onChange={(e) => setWhat(e.target.value as 'files' | 'pim')}>
              <option value="files">Files</option>
              <option value="pim">Calendars and contacts</option>
            </select>
          </div>
        )}
        {source && what === 'files' && (
          <div className="backups-browse" aria-label="Folder">
            <nav className="backups-crumbs">
              <button type="button" className="link" onClick={() => setPath('')}>All</button>
              {crumbs.map((c, i) => (
                <span key={i}><Icon name="chevron" /><button type="button" className="link" onClick={() => setPath(crumbs.slice(0, i + 1).join('/'))}>{c}</button></span>
              ))}
            </nav>
            {list.data === null ? <Loading /> : (
              <ul className="list backups-entries">
                {list.data.entries.map((e) => (
                  <li key={e.name}>
                    {e.isDir
                      ? <button type="button" className="list-main" onClick={() => setPath(path ? `${path}/${e.name}` : e.name)}>
                        <span className="list-icon"><Icon name="folder" /></span><span className="list-text"><span className="list-title">{e.name}</span></span>
                      </button>
                      : <div className="list-main"><span className="list-icon"><Icon name="file" /></span>
                        <span className="list-text"><span className="list-title">{e.name}</span><span className="muted small">{size(e.size)}</span></span></div>}
                  </li>
                ))}
              </ul>
            )}
            <ErrorText error={list.error} />
          </div>
        )}
        <div className="field">
          <label htmlFor="rs-into">{what === 'pim' ? 'Into the calendars and contacts of' : 'Into the files of'}</label>
          <select id="rs-into" value={into} onChange={(e) => setInto(Number(e.target.value))}>
            <option value={0} disabled>Choose…</option>
            {(people.data ?? []).map((u) => <option key={u.id} value={u.id}>{u.displayName ? `${u.displayName} (${u.username})` : u.username}</option>)}
          </select>
        </div>
        <ErrorText error={runs.error || info.error || people.error || go.error} />
        <div className="actions">
          <span className="grow" />
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" icon="restore" disabled={!run || !source || !into} busy={go.busy} onClick={() => void go.run()}>
            {what === 'pim' ? 'Restore calendars and contacts' : path ? `Restore ${path.split('/').pop()}` : 'Restore all'}
          </Button>
        </div>
      </div>
    </Dialog>
  )
}
