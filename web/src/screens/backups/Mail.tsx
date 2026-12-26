// Administration, Backups, Hearth Mail (internal/backup mail.go): whether
// the mail is backed up, with Hearth's own backup or at a time of its own,
// how the last one went, and one now. Without the mail database's address
// the card says what is missing.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { ago, when } from '../../lib/format'
import { Button, ErrorText, Switch, toast, useAction } from '../../ui/ui'
import { StateBadge, pad, partsDetail, type Overview } from './shared'

type Mail = Schemas['MailOverview']
type Plan = Schemas['MailPlan']

export function MailForm({ data, mail, onSaved, asked }: { data: Overview; mail: Mail; onSaved: (o: Overview) => void; asked: () => void }) {
  const [p, setP] = useState<Plan>(mail.plan)
  const saved = JSON.stringify(mail.plan)
  useEffect(() => setP(mail.plan), [saved]) // eslint-disable-line react-hooks/exhaustive-deps
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    onSaved(await api<Overview>('PUT', '/admin/backups/mail', p))
    toast('Saved')
  })
  const now = useAction(async () => {
    asked()
    await api('POST', '/admin/backups/mail/run')
    toast('Backup started')
  })
  if (!mail.ready) {
    return (
      <section className="stack backups-card" aria-label="Hearth Mail">
        <h3>Hearth Mail</h3>
        <p className="muted">The mail is not backed up here yet. Set BACKUP_MAIL_DATABASE_URL_FILE to back it up.</p>
      </section>
    )
  }
  const last = mail.last
  const detail = last && (last.state === 'failed' ? last.error : [ago(last.started), partsDetail(last)].filter(Boolean).join(' · '))
  return (
    <form className="stack backups-card" onSubmit={(e) => void save.run(e)} aria-label="Hearth Mail">
      <h3>Hearth Mail</h3>
      <div className="setting">
        <span className="setting-label"><strong>Last backup</strong>{detail && <span className="backups-mail-last">{detail}</span>}</span>
        <StateBadge row={last} stale={!mail.next} />
      </div>
      <div className="setting">
        <span className="setting-label"><strong>Back up the mail</strong></span>
        <Switch label="Back up the mail" checked={p.on} onChange={(on) => setP({ ...p, on })} />
      </div>
      {p.on && (
        <div className="setting">
          <span className="setting-label">
            <strong>When</strong>
            {!p.apart && !data.settings.schedule && <span>Hearth&rsquo;s nightly backup is off</span>}
          </span>
          <div className="row">
            <select aria-label="When the mail is backed up" value={p.apart ? 'apart' : 'with'} onChange={(e) => setP({ ...p, apart: e.target.value === 'apart' })}>
              <option value="with">With Hearth&rsquo;s backup</option>
              <option value="apart">At its own time</option>
            </select>
            {p.apart && (
              <input aria-label="Time for the mail" type="time" value={`${pad(p.hour)}:${pad(p.minute)}`}
                onChange={(e) => { const [h, m] = e.target.value.split(':').map(Number); if (!isNaN(h) && !isNaN(m)) setP({ ...p, hour: h, minute: m }) }} />
            )}
          </div>
        </div>
      )}
      <ErrorText error={now.error || save.error} />
      <div className="actions">
        {mail.next && <span className="muted small">Next {when(mail.next)}</span>}
        <span className="grow" />
        <Button type="button" icon="archive" disabled={!data.enabled || data.settings.kind === ''} busy={now.busy} onClick={() => void now.run()}>Back up the mail now</Button>
        <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
      </div>
    </form>
  )
}
