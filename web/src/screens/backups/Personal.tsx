// Settings, Backups (internal/backup/personal): a person's copies of their
// own files to their own storage. Each backup: where, which folders (all
// when none), an optional age public key, whether deletions are copied
// too; its last run and a "Back up now". Labels and controls only.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { ago } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { KindFields, splitValues, type Kind } from '../../ui/kindfields'
import { ask, Badge, Button, Dialog, Empty, ErrorText, Field, Switch, toast, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { size } from '../files/paths'
import '../settings/settings.css'
import './backups.css'

type Backup = Schemas['PersonalBackup']
type Report = { done?: boolean; written?: number; bytes?: number; unchanged?: number; failed?: number; endToEnd?: number }

export function PersonalBackups() {
  const { data, error, reload } = useData(() => api<Schemas['PersonalBackupsOutputBody']>('GET', '/me/backups'))
  const [open, setOpen] = useState<Backup | 'new' | null>(null)
  useUsable(data !== null)
  useEffect(() => {
    const p = new URLSearchParams(location.search)
    if (p.get('connected')) toast(`${p.get('connected')} connected`)
  }, [])
  if (!data) return <Waiting error={error} retry={reload} />
  const kinds = data.kinds as Kind[]
  return (
    <div className="stack backups">
      <div className="toolbar"><span className="grow" /><Button kind="primary" icon="plus" onClick={() => setOpen('new')}>Add backup</Button></div>
      {data.backups.length === 0 ? <Empty icon="archive" text="No backups" /> : data.backups.map((b) => (
        <Card key={b.id} b={b} kinds={kinds} onEdit={() => setOpen(b)} reload={reload} />
      ))}
      <BackupDialog backup={open} kinds={kinds} onClose={() => setOpen(null)} onSaved={() => { setOpen(null); void reload() }} />
    </div>
  )
}

function lastLine(b: Backup): string {
  const r = (b.lastReport ?? {}) as Report
  if (!b.lastFinished) return b.lastStarted ? 'Running' : 'Not run yet'
  const parts = [ago(b.lastFinished)]
  if (r.written !== undefined) parts.push(`${r.written} written`, size(r.bytes ?? 0))
  if (r.unchanged) parts.push(`${r.unchanged} unchanged`)
  return parts.join(' · ')
}

function Card({ b, kinds, onEdit, reload }: { b: Backup; kinds: Kind[]; onEdit: () => void; reload: () => Promise<unknown> }) {
  const [status, setStatus] = useState('')
  const r = (b.lastReport ?? {}) as Report
  const running = !!b.lastStarted && (!b.lastFinished || b.lastStarted > b.lastFinished)
  // Asked for, not yet finished: the run is queued and may start a moment
  // later, so the card looks again until another finish shows than the
  // one there when it was asked for.
  const [askedAt, setAskedAt] = useState<string | null>(null)
  const waiting = askedAt !== null && askedAt === (b.lastFinished ?? '')
  useEffect(() => {
    if (!running && !waiting) return
    const t = setInterval(() => void reload(), 2000)
    return () => clearInterval(t)
  }, [running, waiting, reload])
  const run = useAction(async () => {
    const before = b.lastFinished ?? ''
    await api('POST', `/me/backups/${b.id}/run`)
    setAskedAt(before)
    toast('Backup started')
    await reload()
  })
  const check = useAction(async () => {
    setStatus('…')
    setStatus((await api<{ status: string }>('POST', `/me/backups/${b.id}/check`)).status)
  })
  const kind = kinds.find((k) => k.name === b.kind)
  const busy = running || waiting
  const tone = busy ? 'accent' : b.lastError ? 'warn' : r.done ? 'ok' : 'neutral'
  const state = busy ? 'Running' : b.lastError ? 'Failed' : !b.lastFinished ? 'New' : r.done ? 'Done' : 'Continues tonight'
  return (
    <section className="stack backups-card" aria-label={b.name}>
      <div className="backups-target">
        <Icon name="archive" />
        <h3 className="grow">{b.name}</h3>
        {!b.enabled && <Badge>Off</Badge>}
        {b.ageRecipient && <Badge tone="accent"><Icon name="lock" /> age</Badge>}
        <Badge tone={tone}>{state}</Badge>
      </div>
      <div className="muted small">
        <div>{kind?.label ?? b.kind} · {b.folders.length ? b.folders.join(', ') : 'All files'}</div>
        <div>{lastLine(b)}</div>
      </div>
      {b.lastError && <p className="error-text">{b.lastError}</p>}
      {status && status !== 'ok' && status !== '…' && <p className="error-text" role="alert">{status}</p>}
      {status && <div><Badge tone={status === 'ok' ? 'ok' : status === '…' ? 'neutral' : 'warn'}>{status === 'ok' ? 'Working' : status === '…' ? 'Checking' : 'Failed'}</Badge></div>}
      <div className="actions backups-card-actions">
        <Button onClick={onEdit}>Edit</Button>
        <Button busy={check.busy} onClick={() => void check.run()}>Check</Button>
        <Button kind="primary" busy={run.busy} disabled={busy} onClick={() => void run.run()}>Back up now</Button>
      </div>
      <ErrorText error={run.error || check.error} />
    </section>
  )
}

export function BackupDialog({ backup, kinds, onClose, onSaved }: { backup: Backup | 'new' | null; kinds: Kind[]; onClose: () => void; onSaved: () => void }) {
  // made: a new one that is saved and could not be connected yet.
  const [made, setMade] = useState<Backup | null>(null)
  const existing = backup && backup !== 'new' ? backup : made
  const [name, setName] = useState('')
  const [kind, setKind] = useState('')
  const [values, setValues] = useState<Record<string, string>>({})
  const [folders, setFolders] = useState<string[]>([])
  const [folder, setFolder] = useState('')
  const [recipient, setRecipient] = useState('')
  const [mirror, setMirror] = useState(false)
  const [enabled, setEnabled] = useState(true)
  // Filled when it opens: the list is read again while a backup runs, and
  // what is being typed stays.
  useEffect(() => {
    const from = backup && backup !== 'new' ? backup : null
    setMade(null)
    setName(from?.name ?? '')
    setKind(from?.kind ?? kinds[0]?.name ?? '')
    setValues(from?.params ?? {})
    setFolders(from?.folders ?? [])
    setRecipient(from?.ageRecipient ?? '')
    setMirror(from?.mirror ?? false)
    setEnabled(from?.enabled ?? true)
    setFolder('')
  }, [backup]) // eslint-disable-line react-hooks/exhaustive-deps
  const k = kinds.find((x) => x.name === kind)
  // The folders with the one still in the field.
  const withTyped = () => {
    const f = '/' + folder.trim().replace(/^\/+|\/+$/g, '')
    return f === '/' || folders.includes(f) ? folders : [...folders, f]
  }
  const save = useAction(async (connect: boolean) => {
    // The one warning: a lost private key is a backup nobody can open.
    if (recipient.trim() && recipient.trim() !== (existing?.ageRecipient ?? '')
      && !(await ask('Only your private key opens these copies. Without it they cannot be read, by you or anyone.', 'Encrypt', false))) return
    const body = { name, kind, ...splitValues(k, values), folders: withTyped(), ageRecipient: recipient.trim(), mirror, enabled }
    const b = existing
      ? await api<Backup>('PUT', `/me/backups/${existing.id}`, body)
      : await api<Backup>('POST', '/me/backups', body)
    if (connect) {
      if (!existing) setMade(b)
      const r = await api<{ url: string }>('POST', `/me/backups/${b.id}/connect`)
      location.assign(r.url)
      return
    }
    toast('Saved')
    onSaved()
  })
  const del = useAction(async () => {
    if (!existing || !(await ask(`Remove ${existing.name}? Its copies stay where they are.`, 'Remove'))) return
    await api('DELETE', `/me/backups/${existing.id}`)
    onSaved()
  })
  const addFolder = () => {
    setFolders(withTyped())
    setFolder('')
  }
  return (
    <Dialog open={backup !== null} title={existing ? existing.name : 'Add backup'} onClose={made ? onSaved : onClose} wide>
      <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void save.run(false) }}>
        <Field label="Name" required maxLength={64} value={name} onChange={(e) => setName(e.target.value)} />
        <div className="field">
          <label htmlFor="pb-kind">Kind</label>
          <select id="pb-kind" value={kind} disabled={!!existing} onChange={(e) => { setKind(e.target.value); setValues({}) }}>
            {kinds.map((x) => <option key={x.name} value={x.name}>{x.label}</option>)}
          </select>
        </div>
        <KindFields kind={k} values={values} onChange={setValues} storedSecrets={existing?.secrets ?? []} idPrefix="pb-" />
        <div className="field">
          <label htmlFor="pb-folder">Folders</label>
          <div className="row">
            <input id="pb-folder" className="grow" value={folder} placeholder="All files" spellCheck={false}
              onChange={(e) => setFolder(e.target.value)} onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); addFolder() } }} />
            <Button type="button" icon="plus" disabled={!folder.trim()} onClick={addFolder}>Add</Button>
          </div>
          {folders.length > 0 && (
            <ul className="backups-folders">
              {folders.map((f) => (
                <li key={f}><Icon name="folder" /><span className="grow">{f}</span>
                  <button type="button" className="icon-button" aria-label={`Remove ${f}`} onClick={() => setFolders(folders.filter((x) => x !== f))}><Icon name="x" /></button>
                </li>
              ))}
            </ul>
          )}
        </div>
        <Field label="Encrypt to age public key" value={recipient} placeholder="age1…" spellCheck={false} autoComplete="off"
          onChange={(e) => setRecipient(e.target.value)} />
        <label className="check-row"><input type="checkbox" checked={mirror} onChange={(e) => setMirror(e.target.checked)} />Remove copies of deleted files</label>
        <div className="setting">
          <span className="setting-label"><strong>Every night</strong></span>
          <Switch label="Every night" checked={enabled} onChange={setEnabled} />
        </div>
        <ErrorText error={save.error || del.error} />
        <div className="actions">
          {existing && <Button kind="danger" type="button" icon="trash" onClick={() => void del.run()}>Remove</Button>}
          <span className="grow" />
          {k?.oauth && <Button type="button" busy={save.busy} onClick={() => void save.run(true)}>{existing?.secrets.includes('refresh_token') ? 'Reconnect' : 'Save and connect'}</Button>}
          <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
        </div>
      </form>
    </Dialog>
  )
}
