// Administration, Mailboxes (internal/mailprov): every new member's Hearth
// Mail mailbox, made when an invitation is accepted or someone first
// signs in through the organisation's provider: the domain, the address's
// pattern, the quota, and how long a deleted member's mail is kept.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { Badge, Button, ErrorText, Field, Loading, Switch, toast, useAction } from '../../ui/ui'
import '../settings/settings.css'
import '../../ui/shared.css'
import './signinprovider.css'

type Settings = Schemas['ProvisioningSettings']

const PATTERNS: { id: Settings['pattern']; title: string }[] = [
  { id: 'first.last', title: 'first.last' }, { id: 'firstlast', title: 'firstlast' }, { id: 'flast', title: 'flast' },
  { id: 'first', title: 'first' }, { id: 'username', title: 'username' },
]

export function Mailboxes() {
  const { data, reload } = useData(() => api<Schemas['MailProvOutputBody']>('GET', '/admin/mail/provisioning'))
  const [f, setF] = useState<Settings | null>(null)
  useEffect(() => { if (data) setF(data.settings) }, [data])
  useUsable(data !== null)
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    const { updatedAt: _u, ...rest } = f!
    await api('PUT', '/admin/mail/provisioning', rest)
    await reload()
    toast('Saved')
  })
  if (!data || !f) return <Loading />
  const st = data.status
  const set = (patch: Partial<Settings>) => setF({ ...f, ...patch })
  const gb = (mb: number) => (mb ? String(Math.round((mb / 1024) * 10) / 10) : '')
  return (
    <form className="stack" onSubmit={(e) => void save.run(e)}>
      <div className="setting">
        <span className="setting-label"><strong>A mailbox for every new member</strong></span>
        <Switch label="A mailbox for every new member" checked={f.enabled} disabled={!st.connected} onChange={(enabled) => set({ enabled })} />
      </div>
      <div className="sso-status">
        <Badge tone={st.connected ? 'ok' : 'warn'}>{st.connected ? 'Hearth Mail connected' : 'Hearth Mail not connected'}</Badge>
        <span className="muted">{`${st.active} mailboxes · ${st.kept} kept`}</span>
      </div>
      <Field label="Domain" required maxLength={253} autoCapitalize="none" spellCheck={false} placeholder="hospital.org" value={f.domain}
        onChange={(e) => set({ domain: e.target.value })} />
      <div className="field">
        <label htmlFor="mail-pattern">Address</label>
        <select id="mail-pattern" value={f.pattern} onChange={(e) => set({ pattern: e.target.value as Settings['pattern'] })}>
          {PATTERNS.map((p) => <option key={p.id} value={p.id}>{`${p.title}@${f.domain || 'domain'}`}</option>)}
        </select>
      </div>
      <div className="field-pair">
        <Field label="Quota (GB)" type="number" inputMode="decimal" min={0} step={0.5} placeholder="Server's own" value={gb(f.quotaMb)}
          onChange={(e) => set({ quotaMb: Math.max(0, Math.round(Number(e.target.value) * 1024) || 0) })} />
        <Field label="Keep a deleted member's mail (days)" type="number" inputMode="numeric" min={0} max={3650} value={f.retentionDays}
          onChange={(e) => set({ retentionDays: Math.max(0, Math.min(3650, Math.floor(Number(e.target.value) || 0))) })} />
      </div>
      <div className="setting">
        <span className="setting-label"><strong>Mail in phone profiles</strong></span>
        <Switch label="Mail in phone profiles" checked={!!f.mailInProfile} disabled={!st.connected}
          onChange={(mailInProfile) => set({ mailInProfile })} />
      </div>
      <ErrorText error={save.error} />
      <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>Save</Button></div>
    </form>
  )
}
