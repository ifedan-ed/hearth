// Administration, Mailboxes: Hearth Mail from inside Hearth, in tabs.
// New members: every new member's mailbox (internal/mailprov), made when
// an invitation is accepted or someone first signs in through the
// organisation's provider: the domain, the address's pattern, the quota,
// and how long a deleted member's mail is kept. Domains, Mailboxes,
// Groups and Lists: the day-to-day administration of the mail server
// itself (internal/mailadmin), read and written live through its
// management API; its deep settings stay in its own console, linked from
// Domains. Without Hearth Mail connected only New members is shown.
import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { Badge, Button, ErrorText, Field, Loading, Switch, toast, useAction } from '../../ui/ui'
import { Domains } from './mail/Domains'
import { GroupList } from './mail/GroupList'
import { ListList } from './mail/ListList'
import { MailboxList } from './mail/MailboxList'
import type { Contents, Overview } from './mail/parts'
import '../settings/settings.css'
import '../../ui/shared.css'
import '../../ui/sheet.css'
import './signinprovider.css'
import './mail/mailadmin.css'

type Settings = Schemas['ProvisioningSettings']

type Tab = 'members' | 'domains' | 'mailboxes' | 'groups' | 'lists'

const TABS: { id: Tab; title: string }[] = [
  { id: 'members', title: 'New members' }, { id: 'domains', title: 'Domains' }, { id: 'mailboxes', title: 'Mailboxes' },
  { id: 'groups', title: 'Groups' }, { id: 'lists', title: 'Lists' },
]

export function Mailboxes() {
  const overview = useData(() => api<Overview>('GET', '/admin/mail/domains'))
  const [tab, setTab] = useState<Tab>('members')
  useUsable(overview.data !== null || overview.error !== null)
  if (!overview.data) return overview.error ? <ErrorText error={overview.error} /> : <Loading />
  if (!overview.data.connected) return <NewMembers />
  return (
    <div className="stack">
      <div className="tabs mailadm-tabs" role="tablist" aria-label="Mailboxes">
        {TABS.map((t) => <button key={t.id} type="button" role="tab" aria-selected={tab === t.id} onClick={(e) => { setTab(t.id); e.currentTarget.scrollIntoView({ block: 'nearest', inline: 'nearest' }) }}>{t.title}</button>)}
      </div>
      {tab === 'members' && <NewMembers />}
      {tab === 'domains' && <Domains overview={overview.data} reload={overview.reload} />}
      {(tab === 'mailboxes' || tab === 'groups' || tab === 'lists') && <OnDomain tab={tab} overview={overview.data} />}
    </div>
  )
}

const NEW = { mailboxes: 'New mailbox', groups: 'New group mailbox', lists: 'New mailing list' }

// OnDomain is the Mailboxes, Groups and Lists tabs: a domain chosen at the
// top (the one Hearth's members are on first), a filter, the New button,
// and the domain's mailboxes, groups or lists, read in one request.
function OnDomain({ tab, overview }: { tab: keyof typeof NEW; overview: Overview }) {
  const domains = overview.domains ?? []
  const [domainId, setDomainId] = useState(() => (domains.find((d) => d.hearth) ?? domains[0])?.id ?? '')
  const domain = domains.find((d) => d.id === domainId)
  const contents = useData(async () => (domainId ? api<Contents>('GET', `/admin/mail/domains/${domainId}/contents`) : null), [domainId])
  const [q, setQ] = useState('')
  const [creating, setCreating] = useState(false)
  const needle = q.trim().toLowerCase()
  const match = (x: { address: string; name: string }) => !needle || x.address.includes(needle) || x.name.toLowerCase().includes(needle)
  const addresses = useMemo(() => (contents.data?.mailboxes ?? []).map((m) => m.address), [contents.data])
  const reload = async () => { await contents.reload() }
  const done = () => setCreating(false)
  const c = contents.data
  return (
    <div className="stack">
      <div className="toolbar mailadm-toolbar">
        <select aria-label="Domain" value={domainId} onChange={(e) => { setDomainId(e.target.value); setQ('') }}>
          {domains.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
        </select>
        <label className="search-box grow">
          <Icon name="search" size={18} />
          <input type="search" placeholder="Filter" aria-label="Filter" value={q} onChange={(e) => setQ(e.target.value)} />
        </label>
        <Button kind="primary" icon="plus" disabled={!domain} onClick={() => setCreating(true)}>{NEW[tab]}</Button>
      </div>
      {!domain ? null : contents.error ? <ErrorText error={contents.error} /> : !c ? <Loading /> : (
        <>
          {tab === 'mailboxes' && <MailboxList domain={domain} list={(c.mailboxes ?? []).filter(match)} reload={reload} creating={creating} onCreated={done} />}
          {tab === 'groups' && <GroupList domain={domain} list={(c.groups ?? []).filter(match)} mailboxes={addresses} reload={reload} creating={creating} onCreated={done} />}
          {tab === 'lists' && <ListList domain={domain} list={(c.lists ?? []).filter(match)} mailboxes={addresses} reload={reload} creating={creating} onCreated={done} />}
        </>
      )}
    </div>
  )
}

const PATTERNS: { id: Settings['pattern']; title: string }[] = [
  { id: 'first.last', title: 'first.last' }, { id: 'firstlast', title: 'firstlast' }, { id: 'flast', title: 'flast' },
  { id: 'first', title: 'first' }, { id: 'username', title: 'username' },
]

// NewMembers is how every new member's mailbox is made.
function NewMembers() {
  const { data, reload } = useData(() => api<Schemas['MailProvOutputBody']>('GET', '/admin/mail/provisioning'))
  const [f, setF] = useState<Settings | null>(null)
  useEffect(() => { if (data) setF(data.settings) }, [data])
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
