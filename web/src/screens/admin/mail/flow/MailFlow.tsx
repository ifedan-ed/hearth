// Administration, Mailboxes, Mail flow (internal/mailadmin): whether mail
// moves. On top the alarm (administrators are told when mail stops) with
// what is wrong now; under it the mail that waits, what happened to a
// message, whether others accept a domain's mail, and the addresses the
// mail server shuts out. Everything is read live from the mail server.
import { useState } from 'react'
import { api, type Schemas } from '../../../../api/client'
import { useData } from '../../../../lib/data'
import { Badge, ErrorText, Switch, useAction } from '../../../../ui/ui'
import { NotNow } from '../../../../ui/waiting'
import type { Domain } from '../parts'
import { Blocked } from './Blocked'
import { DomainCheck } from './DomainCheck'
import { Tracks } from './Tracks'
import { Waiting } from './Waiting'
import { when } from './format'
import './flow.css'

type View = 'waiting' | 'messages' | 'check' | 'blocked'

const VIEWS: { id: View; title: string }[] = [
  { id: 'waiting', title: 'Waiting' }, { id: 'messages', title: 'Messages' }, { id: 'check', title: 'Domain check' }, { id: 'blocked', title: 'Blocked' },
]

export function MailFlow({ domains }: { domains: Domain[] }) {
  const [view, setView] = useState<View>('waiting')
  return (
    <div className="stack">
      <Alarm />
      <div className="segmented mailflow-views" role="tablist" aria-label="Mail flow">
        {VIEWS.map((v) => <button key={v.id} type="button" role="tab" aria-selected={view === v.id} onClick={() => setView(v.id)}>{v.title}</button>)}
      </div>
      {view === 'waiting' && <Waiting />}
      {view === 'messages' && <Tracks />}
      {view === 'check' && <DomainCheck domains={domains} />}
      {view === 'blocked' && <Blocked />}
    </div>
  )
}

// Alarm is the switch, and the troubles the watch sees now.
function Alarm() {
  const { data, error, setData, reload } = useData(() => api<Schemas['MailAlarm']>('GET', '/admin/mail/alarm'))
  const set = useAction(async (enabled: boolean) => {
    await api('PUT', '/admin/mail/alarm', { enabled })
    if (data) setData({ ...data, enabled, troubles: enabled ? data.troubles : [] })
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return null
  return (
    <div className="stack">
      <div className="setting">
        <span className="setting-label"><strong>Tell administrators when mail stops</strong></span>
        <Switch label="Tell administrators when mail stops" checked={data.enabled} disabled={set.busy} onChange={(v) => void set.run(v)} />
      </div>
      {data.enabled && !data.mails && <div><Badge tone="warn">By notification only: Hearth has no outgoing mail</Badge></div>}
      {(data.troubles ?? []).length > 0 && (
        <ul className="mailflow-troubles" aria-label="Troubles">
          {(data.troubles ?? []).map((t) => <li key={t.kind} role="alert"><strong>{t.text}</strong><span className="muted">{`Since ${when(t.since)}`}</span></li>)}
        </ul>
      )}
      <ErrorText error={set.error} />
    </div>
  )
}
