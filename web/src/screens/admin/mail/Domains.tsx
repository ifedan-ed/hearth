// Administration, Mailboxes, Domains: the domains Hearth Mail hosts, each
// with its state (on or off, DKIM, DNS publishing), the DNS records it
// needs, who gets mail to its unknown addresses, switching it off and on,
// and removing an empty one; and the DNS
// provider accounts the server publishes records through, with which of
// them (or none) publishes each domain's. The records the server published
// itself are named where they matter: kept by hand after a switch to
// manual, and at a removal (removed from the zone, or left there). A
// removed domain's records that could not be removed are listed with the
// reason until they are tried again or put away. The mail
// server's own console, for everything else, opens from a button here
// with the admin's Hearth sign-in: no second one.
import { useEffect, useId, useState } from 'react'
import { api, ApiError, type Schemas } from '../../../api/client'
import { useData } from '../../../lib/data'
import { Icon } from '../../../ui/icons'
import { Copy, copyText } from '../../../ui/copy'
import { ask, Badge, Button, Dialog, Empty, ErrorText, Field, IconButton, Loading, Switch, toast, useAction } from '../../../ui/ui'
import { NotNow } from '../../../ui/waiting'
import type { Contents, Domain, Overview } from './parts'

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
      {(overview.dnsRemovals ?? []).length > 0 && <DnsRemovals removals={overview.dnsRemovals ?? []} reload={reload} />}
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
  // Read again when the domain's DNS publishing changes: the published
  // records and what removing the domain would do to them follow it.
  const records = useData(async () => (domain ? api<Schemas['HostedRecords']>('GET', `/admin/mail/domains/${domain.id}/records`) : null),
    [domain?.id, domain?.dns, domain?.dnsProvider])
  // The removal's question, with the records as the server has them now.
  const [removing, setRemoving] = useState<Schemas['HostedRecords'] | null>(null)
  const [enabled, setEnabled] = useState<boolean | null>(null)
  // Removed, its dialog goes without close(): the next domain is as it is.
  useEffect(() => setEnabled(null), [domain?.id])
  const dnsId = useId()
  const act = useAction(async (fn: () => Promise<void>) => fn())
  if (!domain) return <Dialog open={false} title="" onClose={onClose}>{null}</Dialog>
  const on = enabled ?? domain.enabled
  const publisher = domain.dnsProvider ?? ''
  const close = () => { setEnabled(null); setRemoving(null); act.setError(null); onClose() }
  const kept = domain.dns === 'manual' ? records.data?.published ?? [] : []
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
        <CatchAll domain={domain} onChanged={() => onChanged(false)} />
        <dl className="mailadm-facts">
          <dt>DKIM</dt><dd>{`${domain.dkim === 'automatic' ? 'Automatic' : 'Manual'} · ${domain.dkimKeys} ${domain.dkimKeys === 1 ? 'key' : 'keys'}`}</dd>
          <dt>DNS</dt><dd>{domain.dns === 'automatic' ? `Automatic · ${domain.publish === 'failed' ? 'failed' : domain.publish}` : 'Manual'}</dd>
          {domain.publishError && <><dt>Error</dt><dd>{domain.publishError}</dd></>}
        </dl>
        <ErrorText error={act.error} />
        {kept.length > 0 && (
          <section aria-label="Kept by hand" className="stack">
            <h3 className="mailadm-h3">Kept by hand</h3>
            <RecordRows records={kept} />
          </section>
        )}
        <section aria-label="DNS records" className="stack">
          <div className="mailadm-section-head">
            <h3>DNS records</h3>
            {records.data?.zone && <CopyZone zone={records.data.zone} />}
          </div>
          {records.error ? <NotNow error={records.error} retry={records.reload} /> : !records.data ? <Loading /> : (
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
              // A server that keeps no list of what it published: the
              // plain question. Its records are asked for only if the
              // dialog has not read them yet, and a failure there is no
              // reason to stop a removal.
              const known = records.data ?? await api<Schemas['HostedRecords']>('GET', `/admin/mail/domains/${domain.id}/records`).catch(() => null)
              if (!known?.tracksPublished) {
                if (!(await ask(`Remove ${domain.name} from the mail server?`, 'Remove domain'))) return
                await api('DELETE', `/admin/mail/domains/${domain.id}`)
                toast('Domain removed')
                await onChanged(true)
                return
              }
              setRemoving(await api<Schemas['HostedRecords']>('GET', `/admin/mail/domains/${domain.id}/records`))
            })}>Remove domain</Button>
          </div>
        )}
      </div>
      <RemoveDomain name={domain.name} records={removing} onCancel={() => setRemoving(null)} onRemove={async () => {
        // Sent back: what the question showed. Changed since (a publish
        // landed): the question shows the records as they are now.
        try {
          await api('DELETE', `/admin/mail/domains/${domain.id}?confirm=${encodeURIComponent(removing?.confirm ?? '')}`)
        } catch (e) {
          if (!(e instanceof ApiError) || e.code !== 'mail_dns_records_changed') throw e
          // The domain's state changed too (its DNS publishing): the
          // list and this dialog follow it.
          setRemoving(await api<Schemas['HostedRecords']>('GET', `/admin/mail/domains/${domain.id}/records`))
          await onChanged(false)
          return
        }
        setRemoving(null)
        toast('Domain removed')
        await onChanged(true)
      }} />
    </Dialog>
  )
}

// CatchAll is where mail to the domain's unknown addresses goes: refused,
// or to one of its mailboxes.
function CatchAll({ domain, onChanged }: { domain: Domain; onChanged: () => Promise<void> }) {
  const contents = useData(() => api<Contents>('GET', `/admin/mail/domains/${domain.id}/contents`), [domain.id])
  const id = useId()
  const set = useAction(async (address: string) => {
    await api('PUT', `/admin/mail/domains/${domain.id}/catch-all`, { address })
    await onChanged()
    toast('Saved')
  })
  const to = domain.catchAll ?? ''
  const boxes = (contents.data?.mailboxes ?? []).map((m) => m.address)
  return (
    <div className="field">
      <label htmlFor={id}>Mail to unknown addresses</label>
      <select id={id} value={to} disabled={set.busy || !contents.data} onChange={(e) => void set.run(e.target.value)}>
        <option value="">Refused</option>
        {boxes.map((a) => <option key={a} value={a}>{`To ${a}`}</option>)}
        {to && !boxes.includes(to) && <option value={to}>{`To ${to}`}</option>}
      </select>
      <ErrorText error={set.error ?? contents.error} />
    </div>
  )
}

// RemoveDomain asks before a domain goes, on a server that keeps the list
// of what it published, naming what happens to those records: removed
// from the zone (automatic DNS) or left there, the admin's to delete.
function RemoveDomain({ name, records, onCancel, onRemove }: {
  name: string; records: Schemas['HostedRecords'] | null; onCancel: () => void; onRemove: () => Promise<void>
}) {
  const remove = useAction(onRemove)
  const listed = records?.published ?? []
  const cancel = () => { remove.setError(null); onCancel() }
  return (
    <Dialog open={records !== null} title="Remove domain" onClose={cancel}>
      <div className="stack">
        <p>{`Remove ${name} from the mail server?`}</p>
        {listed.length > 0 && (
          <section aria-label={records?.removedWithDomain ? 'Removed from DNS' : 'Left in DNS'} className="stack">
            <h3 className="mailadm-h3">{records?.removedWithDomain ? 'Removed from DNS' : 'Left in DNS'}</h3>
            <RecordRows records={listed} />
          </section>
        )}
        <ErrorText error={remove.error} />
        <div className="actions">
          <Button onClick={cancel}>Cancel</Button>
          <Button kind="danger" busy={remove.busy} onClick={() => void remove.run()}>Remove domain</Button>
        </div>
      </div>
    </Dialog>
  )
}

/** Records as a short list: the type, the name, the value under them. */
function RecordRows({ records }: { records: Schemas['HostedRecord'][] }) {
  return (
    <ul className="mailadm-rows">
      {records.map((r, i) => (
        <li key={i}>
          <div className="mailadm-record-head"><Badge>{r.type}</Badge><span className="mailadm-record-name">{r.name}</span></div>
          <code>{r.value}</code>
        </li>
      ))}
    </ul>
  )
}

type Removal = Schemas['DNSRemoval']

// DnsRemovals are removed domains whose published records are still in
// their zones: being removed (pending), or left by a removal that gave up
// (failed), with the reason and the records, to run again (after the
// provider's token is fixed) or put away (the records then stay, for the
// admin to delete by hand).
function DnsRemovals({ removals, reload }: { removals: Removal[]; reload: () => Promise<void> }) {
  const act = useAction(async (fn: () => Promise<void>) => { await fn(); await reload() })
  return (
    <section aria-label="DNS removals" className="stack">
      <div className="mailadm-section-head"><h3>DNS removals</h3></div>
      <ul className="mailadm-removals">
        {removals.map((r) => (
          <li key={r.id} className="stack">
            <div className="mailadm-removal-head">
              <span className="list-title">{r.domain}</span>
              {r.state === 'failed' ? <Badge tone="warn">Failed</Badge> : <Badge>Pending</Badge>}
            </div>
            {r.reason && <span className="muted">{r.reason}</span>}
            {r.state === 'failed' && (
              <>
                <RecordRows records={r.left ?? []} />
                <div className="mailadm-removal-actions">
                  <Button icon="refresh" disabled={act.busy} onClick={() => void act.run(async () => {
                    await api('POST', `/admin/mail/dns-removals/${r.id}/retry`)
                  })}>Try again</Button>
                  <Button disabled={act.busy} onClick={() => void act.run(async () => {
                    if (!(await ask(`Leave ${r.domain}'s records in DNS?`, 'Dismiss', false))) return
                    await api('DELETE', `/admin/mail/dns-removals/${r.id}`)
                  })}>Dismiss</Button>
                </div>
              </>
            )}
          </li>
        ))}
      </ul>
      <ErrorText error={act.error} />
    </section>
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
      if (!(await copyText(zone))) return
      setDone(true)
      setTimeout(() => setDone(false), 1500)
    }}>{done ? 'Copied' : 'Copy zone file'}</Button>
  )
}
