// Administration, Mailboxes: Hearth Mail from inside Hearth, in tabs.
// Members: every new member's mailbox (internal/mailprov), made when
// an invitation is accepted or someone first signs in through the
// organisation's provider, and, on a second switch of its own, the
// members who were there before and the mailboxes already on the domain
// (the reconcile): the domain, the address's pattern, the quota, who
// gets one (everyone, or one group), how long a deleted member's mail is
// kept, and the last comparison with the mail server's directory (what
// it changed, what it could not do), and the linked mailboxes' own
// passwords kept as Mail app passwords. Domains, Mailboxes,
// Groups and Lists: the day-to-day administration of the mail server
// itself (internal/mailadmin), read and written live through its
// management API; Limits: the one place its sending limits are changed;
// Outgoing mail: straight to each recipient's server or through a relay;
// Spam: the filter's strength and the senders for everyone; Mail flow: what waits, what happened to a message,
// whether others accept the mail, who is shut out, and the alarm.
// Without Hearth Mail connected only Members is shown.
import { Suspense, useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { navigate, useSearch } from '../../lib/router'
import { lazyNamed } from '../../shell/modules'
import { useRows } from '../../ui/find'
import { Badge, Button, ErrorText, Field, Loading, Switch, toast, useAction } from '../../ui/ui'
import { NotNow, Waiting } from '../../ui/waiting'
import { Domains } from './mail/Domains'
import { GroupList } from './mail/GroupList'
import { Limits } from './mail/Limits'
import { ListList } from './mail/ListList'
import { MailboxList } from './mail/MailboxList'
import { Outgoing } from './mail/Outgoing'
import { unownedSentence, type Contents, type Domain, type Overview } from './mail/parts'
import '../settings/settings.css'
import '../../ui/shared.css'
import '../../ui/sheet.css'
import './signinprovider.css'
import './mail/mailadmin.css'

const MailFlow = lazyNamed<{ domains: Domain[] }, typeof import('./mail/flow/MailFlow')>(() => import('./mail/flow/MailFlow'), 'MailFlow')

const Spam = lazyNamed(() => import('./mail/Spam'), 'Spam')

type Settings = Schemas['ProvisioningSettings']
type Report = Schemas['ReconcileReport']

type Tab = 'members' | 'domains' | 'mailboxes' | 'groups' | 'lists' | 'limits' | 'outgoing' | 'spam' | 'flow'

const TABS: { id: Tab; title: string }[] = [
  { id: 'members', title: 'Members' }, { id: 'domains', title: 'Domains' }, { id: 'mailboxes', title: 'Mailboxes' },
  { id: 'groups', title: 'Groups' }, { id: 'lists', title: 'Lists' }, { id: 'limits', title: 'Limits' },
  { id: 'outgoing', title: 'Outgoing mail' }, { id: 'spam', title: 'Spam' },
  { id: 'flow', title: 'Mail flow' },
]

export function Mailboxes() {
  const overview = useData(() => api<Overview>('GET', '/admin/mail/domains'))
  // A notification's link asks for Mail flow, also while this page is open.
  const asked = new URLSearchParams(useSearch()).get('tab') === 'flow'
  const [tab, setTab] = useState<Tab>(asked ? 'flow' : 'members')
  useEffect(() => { if (asked) setTab('flow') }, [asked])
  useUsable(overview.data !== null || overview.error !== null)
  // The open tab is in view in a phone's row of them.
  const tabs = useRef<HTMLDivElement>(null)
  const ready = overview.data?.connected
  useEffect(() => { if (ready) tabs.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' }) }, [ready, tab])
  if (!overview.data) return <Waiting error={overview.error} retry={overview.reload} />
  if (!overview.data.connected) return <Members />
  return (
    <div className="stack">
      <div ref={tabs} className="tabs mailadm-tabs" role="tablist" aria-label="Mailboxes">
        {TABS.map((t) => <button key={t.id} type="button" role="tab" aria-selected={tab === t.id} onClick={() => { setTab(t.id); navigate(location.pathname, true, true) }}>{t.title}</button>)}
      </div>
      {tab === 'members' && <Members />}
      {tab === 'domains' && <Domains overview={overview.data} reload={overview.reload} />}
      {tab === 'limits' && <Limits />}
      {tab === 'outgoing' && <Outgoing />}
      {tab === 'spam' && <Suspense fallback={<Loading />}><Spam /></Suspense>}
      {tab === 'flow' && <Suspense fallback={<Loading />}><MailFlow domains={overview.data.domains ?? []} /></Suspense>}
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
  const text = (x: { address: string; name: string }) => `${x.address} ${x.name}`
  const mailboxes = useRows(tab === 'mailboxes' ? contents.data?.mailboxes : [], text, 'Search mailboxes', { of: `${tab}:${domainId}` })
  const groups = useRows(tab === 'groups' ? contents.data?.groups : [], text, 'Search group mailboxes', { of: `${tab}:${domainId}` })
  const lists = useRows(tab === 'lists' ? contents.data?.lists : [], text, 'Search mailing lists', { of: `${tab}:${domainId}` })
  const open = { mailboxes, groups, lists }[tab]
  const [creating, setCreating] = useState(false)
  const addresses = useMemo(() => (contents.data?.mailboxes ?? []).map((m) => m.address), [contents.data])
  const reload = async () => { await contents.reload() }
  const done = () => setCreating(false)
  const c = contents.data
  return (
    <div className="stack">
      <div className="toolbar mailadm-toolbar">
        <select aria-label="Domain" value={domainId} onChange={(e) => { setDomainId(e.target.value); open.go(1, true) }}>
          {domains.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
        </select>
        {open.find ?? <span className="grow" />}
        <Button kind="primary" icon="plus" disabled={!domain} onClick={() => setCreating(true)}>{NEW[tab]}</Button>
      </div>
      {!domain ? null : contents.error ? <NotNow error={contents.error} retry={contents.reload} /> : !c ? <Loading /> : (
        <>
          {tab === 'mailboxes' && <MailboxList domain={domain} list={mailboxes.rows} unowned={mailboxes.found.filter((m) => m.notLinked).length} canForward={c.canForward} reload={reload} creating={creating} onCreated={done} />}
          {tab === 'groups' && <GroupList domain={domain} list={groups.rows} mailboxes={addresses} reload={reload} creating={creating} onCreated={done} />}
          {tab === 'lists' && <ListList domain={domain} list={lists.rows} mailboxes={addresses} reload={reload} creating={creating} onCreated={done} />}
          {open.found.length > 0 && open.pager}
        </>
      )}
    </div>
  )
}

const PATTERNS: { id: Settings['pattern']; title: string }[] = [
  { id: 'first.last', title: 'first.last' }, { id: 'firstlast', title: 'firstlast' }, { id: 'flast', title: 'flast' },
  { id: 'first', title: 'first' }, { id: 'username', title: 'username' },
]

const REFUSED: Record<NonNullable<Report['refused']>, string> = {
  listing: 'Incomplete listing', missing: 'Too many missing', gone: 'Too many without a person', domain: 'Domain not hosted',
  unavailable: 'Hearth Mail did not answer',
}
const REASONS: Record<Report['problems'][number]['reason'], string> = {
  taken: 'Taken', refused: 'Refused', missing: 'Missing', gone: 'No person', unconnected: 'Not connected',
  ambiguous: 'Address in doubt', foreign: 'Another Hearth', unrecorded: 'Old mark',
}

// LastCheck is the last comparison of Hearth's people with the mail
// server's directory: when, what it changed, what it could not do, and
// Check now. The run is a job: the page reads again until a new report
// is there.
function LastCheck({ report, enabled, reload }: { report?: Report; enabled: boolean; reload: () => Promise<unknown> }) {
  const check = useAction(async () => {
    const was = report?.at
    await api('POST', '/admin/mail/reconcile')
    for (let i = 0; i < 30; i++) {
      await new Promise((r) => setTimeout(r, 1000))
      const next = await api<Schemas['MailProvOutputBody']>('GET', '/admin/mail/provisioning')
      if (next.reconcile && next.reconcile.at !== was) break
    }
    await reload()
  })
  const facts: [string, number][] = report ? [
    ['Mailboxes', report.mailboxes], ['Made', report.made], ['Linked', report.linked], ['Names', report.names], ['Quotas', report.quotas],
    ['Addresses', report.addresses], ['Kept', report.kept], ['Renames offered', report.renames],
  ] : []
  return (
    <section className="stack" aria-label="Last check">
      <div className="mailadm-section-head">
        <h3>Last check</h3>
        <Button type="button" busy={check.busy} disabled={!enabled} onClick={() => void check.run()}>Check now</Button>
      </div>
      {report && (
        <dl className="mailadm-facts">
          <dt>When</dt><dd>{new Date(report.at).toLocaleString()}</dd>
          {report.refused && <><dt>Not done</dt><dd><Badge tone="warn">{REFUSED[report.refused]}</Badge></dd></>}
          {facts.filter(([name, n]) => n > 0 || name === 'Mailboxes').map(([name, n]) => <FactRow key={name} name={name} value={n} />)}
          {(report.links ?? []).map((l) => <FactRow key={`l-${l.address}`} name="Linked" value={`${l.address} · ${l.person}`} />)}
          {(report.problems ?? []).map((p) => <FactRow key={`p-${p.address}`} name={REASONS[p.reason]} value={p.address} />)}
        </dl>
      )}
      {/* They are listed, each with Assign, on the Mailboxes tab. */}
      {report && report.notLinked > 0 && <p className="mailadm-unowned">{unownedSentence(report.notLinked)}</p>}
      <ErrorText error={check.error} />
    </section>
  )
}

type Passwords = Schemas['PasswordImports']

const WHY: Record<Passwords['notImported'][number]['why'], string> = {
  format: 'Not Argon2id', second_factor: 'Second factor', allowed_ips: 'Address limits', expired: 'Expired', several: 'Several passwords',
  none: 'No password', expiry: 'Expires', refused: 'Refused', unsupported: 'Unsupported',
}

// MailPasswords is the import of linked mailboxes' own passwords as Mail
// app passwords (internal/mailprov passwordimport.go): how many are
// kept, how many wait, whose were not imported and why, and Import now.
// The run is a job: the page reads again until nothing waits.
function MailPasswords({ state, reload }: { state: Passwords; reload: () => Promise<unknown> }) {
  const run = useAction(async () => {
    await api('POST', '/admin/mail/password-import')
    for (let i = 0; i < 30; i++) {
      await new Promise((r) => setTimeout(r, 1000))
      const next = await api<Schemas['MailProvOutputBody']>('GET', '/admin/mail/provisioning')
      if (!next.passwords?.waiting) break
    }
    await reload()
  })
  return (
    <section className="stack" aria-label="Mail passwords">
      <div className="mailadm-section-head">
        <h3>Mail passwords</h3>
        <Button type="button" busy={run.busy} onClick={() => void run.run()}>Import now</Button>
      </div>
      <dl className="mailadm-facts">
        <FactRow name="Imported" value={state.imported} />
        {state.waiting > 0 && <FactRow name="Waiting" value={state.waiting} />}
        {(state.notImported ?? []).map((p) => <FactRow key={`n-${p.address}`} name={WHY[p.why]} value={`${p.address} · ${p.person}`} />)}
      </dl>
      <ErrorText error={run.error} />
    </section>
  )
}

function FactRow({ name, value }: { name: string; value: number | string }) {
  return <><dt>{name}</dt><dd>{value}</dd></>
}

// Members is how every member's mailbox is made.
function Members() {
  const { data, error, reload } = useData(() => api<Schemas['MailProvOutputBody']>('GET', '/admin/mail/provisioning'))
  const groups = useData(() => api<{ groups: { id: number; name: string }[] }>('GET', '/admin/groups'))
  const [f, setF] = useState<Settings | null>(null)
  // The quota as typed, in GB; what is saved is f's, in MB.
  const [quota, setQuota] = useState('')
  const fill = (s: Settings) => {
    setF(s)
    setQuota(s.quotaMb ? String(s.quotaMb / 1024) : '')
  }
  // Filled once, and again by Save: Check now and Import now read the page
  // again, and leave what is changed here.
  const fresh = useRef(true)
  useEffect(() => {
    if (!data || !fresh.current) return
    fresh.current = false
    fill(data.settings)
  }, [data])
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    const { updatedAt: _u, ...rest } = f!
    await api('PUT', '/admin/mail/provisioning', rest)
    fresh.current = true
    await reload()
    toast('Saved')
  })
  // A group that was deleted stays chosen (and gives nobody a mailbox)
  // until another is: it is listed by what it was.
  const groupList = groups.data?.groups ?? []
  const goneGroup = f?.groupId != null && groups.data && !groupList.some((g) => g.id === f.groupId)
  if (!data || !f) return <Waiting error={error} retry={reload} />
  const st = data.status
  const set = (patch: Partial<Settings>) => setF({ ...f, ...patch })
  return (
    <form className="stack mailadm-members" onSubmit={(e) => void save.run(e)}>
      <div className="setting">
        <span className="setting-label"><strong>A mailbox for every new member</strong></span>
        <Switch label="A mailbox for every new member" checked={f.enabled} disabled={!st.connected}
          onChange={(enabled) => set(enabled ? { enabled } : { enabled, reconcile: false })} />
      </div>
      <div className="setting">
        <span className="setting-label"><strong>Bring in existing members and mailboxes</strong></span>
        <Switch label="Bring in existing members and mailboxes" checked={!!f.reconcile} disabled={!st.connected || !f.enabled}
          onChange={(reconcile) => set({ reconcile })} />
      </div>
      <div className="sso-status">
        <Badge tone={st.connected ? 'ok' : 'warn'}>{st.connected ? 'Hearth Mail connected' : 'Hearth Mail not connected'}</Badge>
        <span className="muted">{`${st.active} mailboxes · ${st.kept} kept`}</span>
      </div>
      <Field label="Domain" required maxLength={253} autoCapitalize="none" spellCheck={false} placeholder="example.org" value={f.domain}
        onChange={(e) => set({ domain: e.target.value })} />
      <div className="field">
        <label htmlFor="mail-for">For</label>
        <select id="mail-for" value={f.groupId ?? ''} onChange={(e) => set({ groupId: e.target.value ? Number(e.target.value) : undefined })}>
          <option value="">Everyone</option>
          {groupList.map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
          {goneGroup && <option value={f.groupId}>Deleted group</option>}
        </select>
      </div>
      <div className="field">
        <label htmlFor="mail-pattern">Address</label>
        <select id="mail-pattern" value={f.pattern} onChange={(e) => set({ pattern: e.target.value as Settings['pattern'] })}>
          {PATTERNS.map((p) => <option key={p.id} value={p.id}>{`${p.title}@${f.domain || 'domain'}`}</option>)}
        </select>
      </div>
      <div className="field-pair">
        <Field label="Quota (GB)" type="number" inputMode="decimal" min={0} step="any" placeholder="Server's own" value={quota}
          onChange={(e) => { setQuota(e.target.value); set({ quotaMb: Math.max(0, Math.round(Number(e.target.value) * 1024) || 0) }) }} />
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
      {st.connected && <LastCheck report={data.reconcile} enabled={!!data.settings.reconcile} reload={reload} />}
      {st.connected && data.passwords && <MailPasswords state={data.passwords} reload={reload} />}
    </form>
  )
}
