// Administration, Mailboxes, Domains: the domains Hearth Mail hosts, each
// with its state (on or off, DKIM, DNS publishing), the DNS records it
// needs, switching it off and on, and removing an empty one. The mail
// server's own console, for everything else, is one link here.
import { useState } from 'react'
import { api, type Schemas } from '../../../api/client'
import { useData } from '../../../lib/data'
import { Icon } from '../../../ui/icons'
import { ask, Badge, Button, Copy, Dialog, Empty, ErrorText, Field, Loading, Switch, toast, useAction } from '../../../ui/ui'
import type { Domain, Overview } from './parts'

export function Domains({ overview, reload }: { overview: Overview; reload: () => Promise<void> }) {
  const [name, setName] = useState('')
  const [open, setOpen] = useState<Domain | null>(null)
  const add = useAction(async () => {
    await api('POST', '/admin/mail/domains', { name })
    setName('')
    await reload()
    toast('Domain added')
  })
  const list = overview.domains ?? []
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
              <button className="list-main" onClick={() => setOpen(d)}>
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
      {overview.consoleUrl && (
        <a className="btn btn-secondary mailadm-console" href={overview.consoleUrl} target="_blank" rel="noopener noreferrer">
          <Icon name="openInNew" size={18} /><span>Server console</span>
        </a>
      )}
      <DomainDialog domain={open} onClose={() => setOpen(null)} onChanged={async (gone) => { await reload(); if (gone) setOpen(null) }} />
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
function DomainDialog({ domain, onClose, onChanged }: { domain: Domain | null; onClose: () => void; onChanged: (gone: boolean) => Promise<void> }) {
  const records = useData(async () => (domain ? api<Schemas['HostedRecords']>('GET', `/admin/mail/domains/${domain.id}/records`) : null), [domain?.id])
  const [enabled, setEnabled] = useState<boolean | null>(null)
  const act = useAction(async (fn: () => Promise<void>) => fn())
  if (!domain) return <Dialog open={false} title="" onClose={onClose}>{null}</Dialog>
  const on = enabled ?? domain.enabled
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
