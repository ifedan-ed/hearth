// Administration, Mailboxes, Domains: the domains Hearth Mail hosts, each
// with its state (on or off, DKIM, DNS publishing), the DNS records it
// needs, switching it off and on, and removing an empty one; and the DNS
// provider accounts the server publishes records through, with which of
// them (or none) publishes each domain's. The mail
// server's own console, for everything else, opens from a button here
// with the admin's Hearth sign-in: no second one.
import { useId, useState } from 'react'
import { api, type Schemas } from '../../../api/client'
import { useData } from '../../../lib/data'
import { Icon } from '../../../ui/icons'
import { ask, Badge, Button, Copy, Dialog, Empty, ErrorText, Field, IconButton, Loading, Switch, toast, useAction } from '../../../ui/ui'
import type { Domain, Overview } from './parts'

export function Domains({ overview, reload }: { overview: Overview; reload: () => Promise<void> }) {
  const [name, setName] = useState('')
  // The open domain by id, read from the list each time: what the dialog
  // shows follows a change made in it (its DNS publishing and state).
  const [openId, setOpenId] = useState<string | null>(null)
  const add = useAction(async () => {
    await api('POST', '/admin/mail/domains', { name })
    setName('')
    await reload()
    toast('Domain added')
  })
  // The server answers the console's address with a one-time ticket, and
  // this tab goes there: a new tab opened after the answer would be
  // blocked as a pop-up. An old confirmation asks for the password first
  // (api's confirm prompt).
  const console_ = useAction(async () => {
    const { url } = await api<Schemas['MailConsoleOpenOutputBody']>('POST', '/admin/mail-console/open')
    location.assign(url)
  })
  const list = overview.domains ?? []
  const open = list.find((d) => d.id === openId) ?? null
  return (
    <div className="stack">
      <form className="inline-form" onSubmit={(e) => { e.preventDefault(); void add.run() }}>
        <Field label="Domain" required maxLength={253} autoCapitalize="none" spellCheck={false} placeholder="example.org" value={name}
          onChange={(e) => setName(e.target.value)} />
        <Button kind="primary" icon="plus" type="submit" busy={add.busy}>Add</Button>
      </form>
      <ErrorText error={add.error} />
      {list.length === 0 ? <Empty icon="globe" text="No domains" /> : (
        <ul className="list">
          {list.map((d) => (
            <li key={d.id}>
              <button className="list-main" onClick={() => setOpenId(d.id)}>
                <span className="list-icon"><Icon name="globe" /></span>
                <span className="list-text">
                  <span className="list-title">{d.name}</span>
                  <span className="muted">{`DKIM ${d.dkim === 'automatic' ? 'automatic' : 'manual'} · DNS ${d.dns === 'automatic' ? 'automatic' : 'manual'}`}</span>
                </span>
              </button>
              <span className="badges">
                {!d.enabled && <Badge tone="warn">Off</Badge>}
                <PublishBadge d={d} />
              </span>
            </li>
          ))}
        </ul>
      )}
      {overview.connected && <DnsProviders overview={overview} reload={reload} />}
      {overview.console && (
        <>
          <Button className="mailadm-console" icon="openInNew" busy={console_.busy} onClick={() => void console_.run()}>Server console</Button>
          <ErrorText error={console_.error} />
        </>
      )}
      <DomainDialog domain={open} providers={overview.dnsProviders ?? []} onClose={() => setOpenId(null)} onChanged={async (gone) => { if (gone) setOpenId(null); await reload() }} />
    </div>
  )
}

/** Where a domain's automatic DNS publishing stands; nothing for manual DNS. */
function PublishBadge({ d }: { d: Domain }) {
  if (d.publish === 'failed') return <Badge tone="warn">DNS failed</Badge>
  if (d.publish === 'pending') return <Badge>DNS pending</Badge>
  if (d.publish === 'published') return <Badge tone="ok">DNS published</Badge>
  return null
}

// DomainDialog is one domain: on or off, its DKIM keys and DNS state, the
// records it needs (each with a copy button, and the whole zone file),
// and Remove for an empty domain. A domain Hearth's own mailboxes need is
// never switched off or removed (the server refuses it too).
function DomainDialog({ domain, providers, onClose, onChanged }: {
  domain: Domain | null; providers: Provider[]; onClose: () => void; onChanged: (gone: boolean) => Promise<void>
}) {
  const records = useData(async () => (domain ? api<Schemas['HostedRecords']>('GET', `/admin/mail/domains/${domain.id}/records`) : null), [domain?.id])
  const [enabled, setEnabled] = useState<boolean | null>(null)
  const dnsId = useId()
  const act = useAction(async (fn: () => Promise<void>) => fn())
  if (!domain) return <Dialog open={false} title="" onClose={onClose}>{null}</Dialog>
  const on = enabled ?? domain.enabled
  const publisher = domain.dnsProvider ?? ''
  const close = () => { setEnabled(null); act.setError(null); onClose() }
  return (
    <Dialog open title={domain.name} onClose={close} wide page="back">
      <div className="stack">
        <div className="setting">
          <span className="setting-label"><strong>Enabled</strong></span>
          <Switch label="Enabled" checked={on} disabled={act.busy || (domain.hearth && on)} onChange={(v) => void act.run(async () => {
            await api('PUT', `/admin/mail/domains/${domain.id}/enabled`, { enabled: v })
            setEnabled(v)
            await onChanged(false)
          })} />
        </div>
        {(providers.length > 0 || publisher) && (
          <div className="field">
            <label htmlFor={dnsId}>DNS publishing</label>
            <select id={dnsId} value={publisher} disabled={act.busy} onChange={(e) => {
              const to = e.target.value
              void act.run(async () => {
                await api('PUT', `/admin/mail/domains/${domain.id}/dns`, { provider: to })
                await onChanged(false)
              })
            }}>
              <option value="">Manual</option>
              {providers.map((p) => <option key={p.id} value={p.id}>{providerName(p)}</option>)}
            </select>
          </div>
        )}
        <dl className="mailadm-facts">
          <dt>DKIM</dt><dd>{`${domain.dkim === 'automatic' ? 'Automatic' : 'Manual'} · ${domain.dkimKeys} ${domain.dkimKeys === 1 ? 'key' : 'keys'}`}</dd>
          <dt>DNS</dt><dd>{domain.dns === 'automatic' ? `Automatic · ${domain.publish === 'failed' ? 'failed' : domain.publish}` : 'Manual'}</dd>
          {domain.publishError && <><dt>Error</dt><dd>{domain.publishError}</dd></>}
        </dl>
        <ErrorText error={act.error} />
        <section aria-label="DNS records" className="stack">
          <div className="mailadm-section-head">
            <h3>DNS records</h3>
            {records.data?.zone && <CopyZone zone={records.data.zone} />}
          </div>
          {records.error ? <ErrorText error={records.error} /> : !records.data ? <Loading /> : (
            <ul className="mailadm-records">
              {(records.data.records ?? []).map((r, i) => (
                <li key={i}>
                  <div className="mailadm-record-head"><Badge>{r.type}</Badge><span className="mailadm-record-name">{r.name}</span></div>
                  <Copy value={r.value} label={`${r.type} ${r.name}`} />
                </li>
              ))}
            </ul>
          )}
        </section>
        {!domain.hearth && (
          <div className="danger-zone">
            <Button kind="danger" icon="trash" busy={act.busy} onClick={() => void act.run(async () => {
              if (!(await ask(`Remove ${domain.name} from the mail server?`, 'Remove domain'))) return
              await api('DELETE', `/admin/mail/domains/${domain.id}`)
              toast('Domain removed')
              await onChanged(true)
            })}>Remove domain</Button>
          </div>
        )}
      </div>
    </Dialog>
  )
}

type Provider = Schemas['DNSProvider']

/** A provider account as it is listed: the provider, then the account's name. */
const providerName = (p: Provider) => (p.name ? `${p.kind} · ${p.name}` : p.kind)

// DnsProviders are the DNS provider accounts the mail server publishes
// through: the list, each removable once no domain uses it (the server
// refuses otherwise), and a form to connect one. The token is sent once
// and never shown again: the box is cleared and nothing reads it back.
function DnsProviders({ overview, reload }: { overview: Overview; reload: () => Promise<void> }) {
  const kinds = overview.dnsKinds ?? []
  const [kind, setKind] = useState(kinds[0] ?? '')
  const [name, setName] = useState('')
  const [token, setToken] = useState('')
  const kindId = useId()
  const add = useAction(async () => {
    await api('POST', '/admin/mail/dns-providers', { kind, name, token })
    setName('')
    setToken('')
    await reload()
    toast('DNS provider connected')
  })
  const remove = useAction(async (p: Provider) => {
    if (!(await ask(`Remove ${providerName(p)}?`, 'Remove'))) return
    await api('DELETE', `/admin/mail/dns-providers/${p.id}`)
    await reload()
    toast('DNS provider removed')
  })
  const list = overview.dnsProviders ?? []
  return (
    <section aria-label="DNS providers" className="stack">
      <div className="mailadm-section-head"><h3>DNS providers</h3></div>
      {list.length > 0 && (
        <ul className="list">
          {list.map((p) => (
            <li key={p.id}>
              <span className="list-main">
                <span className="list-icon"><Icon name="globe" /></span>
                <span className="list-text"><span className="list-title">{providerName(p)}</span></span>
              </span>
              <IconButton icon="trash" label={`Remove ${providerName(p)}`} disabled={remove.busy} onClick={() => void remove.run(p)} />
            </li>
          ))}
        </ul>
      )}
      <ErrorText error={remove.error} />
      <form className="inline-form mailadm-provider" onSubmit={(e) => { e.preventDefault(); void add.run() }}>
        <div className="field">
          <label htmlFor={kindId}>Provider</label>
          <select id={kindId} value={kind} onChange={(e) => setKind(e.target.value)}>
            {kinds.map((k) => <option key={k} value={k}>{k}</option>)}
          </select>
        </div>
        <Field label="Name" maxLength={100} value={name} onChange={(e) => setName(e.target.value)} />
        <Field label="Token" required type="password" autoComplete="off" maxLength={2048} value={token} onChange={(e) => setToken(e.target.value)} />
        <Button icon="plus" type="submit" busy={add.busy}>Connect</Button>
      </form>
      <ErrorText error={add.error} />
    </section>
  )
}

/** CopyZone copies the whole zone file, for a DNS provider that imports one. */
function CopyZone({ zone }: { zone: string }) {
  const [done, setDone] = useState(false)
  return (
    <Button icon={done ? 'check' : 'copy'} onClick={async () => {
      await navigator.clipboard?.writeText(zone).catch(() => {})
      setDone(true)
      setTimeout(() => setDone(false), 1500)
    }}>{done ? 'Copied' : 'Copy zone file'}</Button>
  )
}
