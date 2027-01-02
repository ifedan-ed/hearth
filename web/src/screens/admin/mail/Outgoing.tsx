// Outgoing mail: whether people's mail goes from Hearth Mail straight to
// each recipient's server or through an SMTP relay, for all of the
// server's domains or chosen ones (internal/mailadmin outgoing.go).
// Usually there is one relay for all domains, and the page is its form
// and no more; the choice of domains and Add relay come with a second
// domain. What it shows is what the mail server holds; a saved password
// never comes back, and an empty box keeps it. Routing somebody set by
// hand on the mail server is shown as it is, and the form comes only with
// Replace.
import { useEffect, useId, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../../api/client'
import { useData } from '../../../lib/data'
import { Badge, Button, ErrorText, Field, Loading, toast, useAction } from '../../../ui/ui'
import { PasswordField } from '../../../ui/rarer'
import { NotNow } from '../../../ui/waiting'

type Outgoing = Schemas['MailOutgoing']
type Security = Schemas['MailRelay']['security']

// The port each kind of security usually has: choosing one moves the port
// with it, unless another was typed.
const PORTS: Record<Security, string> = { starttls: '587', tls: '465' }

// One relay as typed: key tells the forms apart, name is a saved relay's.
type Relay = {
  key: number; name?: string; server: string; port: string; security: Security; username: string; password: string
  saved: boolean; all: boolean; domains: string[]
}

let keys = 0
const blank = (all: boolean): Relay => ({ key: ++keys, server: '', port: PORTS.starttls, security: 'starttls', username: '', password: '', saved: false, all, domains: [] })

const relaysOf = (o: Outgoing): Relay[] => (o.relays ?? []).map((r) => ({
  key: ++keys, name: r.name, server: r.server, port: String(r.port), security: r.security, username: r.username, password: '',
  saved: r.hasPassword, all: r.allDomains, domains: r.domains ?? [],
}))

const serverOf = (r: Relay) => ({ server: r.server, port: Number(r.port), security: r.security, username: r.username, password: r.password })

export function Outgoing() {
  const { data, error, reload } = useData(() => api<Outgoing>('GET', '/admin/mail/outgoing'))
  const [relays, setRelays] = useState<Relay[] | null>(null)
  const [replace, setReplace] = useState(false)
  useEffect(() => { if (data) { setRelays(relaysOf(data)); setReplace(false) } }, [data])
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    await api('PUT', '/admin/mail/outgoing', {
      relays: relays!.map((r) => ({ ...serverOf(r), name: r.name, allDomains: r.all, domains: r.all ? [] : r.domains })), replace,
    })
    await reload()
    toast('Saved')
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data || !relays) return <Loading />
  if (data.rules && !replace) {
    return (
      <div className="stack mailadm-outgoing">
        <div><Badge tone="warn">Set by hand on the mail server</Badge></div>
        <ul className="mailadm-rows">{data.rules.map((r) => <li key={r}><code>{r}</code></li>)}</ul>
        <div className="actions"><Button type="button" onClick={() => setReplace(true)}>Replace</Button></div>
      </div>
    )
  }
  const domains = data.domains ?? []
  return (
    <form className="stack mailadm-outgoing" onSubmit={(e) => void save.run(e)}>
      <div className="field">
        <label htmlFor="mail-out-mode">People's mail goes</label>
        <select id="mail-out-mode" value={relays.length ? 'relay' : 'direct'}
          onChange={(e) => setRelays(e.target.value === 'relay' ? (relaysOf(data).length ? relaysOf(data) : [blank(true)]) : [])}>
          <option value="direct">Directly</option>
          <option value="relay">Through a relay</option>
        </select>
      </div>
      {relays.map((r) => (
        <RelayForm key={r.key} relay={r} others={relays.filter((x) => x !== r)} domains={domains}
          set={(patch) => setRelays(relays.map((x) => (x === r ? { ...x, ...patch } : x)))}
          remove={() => setRelays(relays.filter((x) => x !== r))} />
      ))}
      <ErrorText error={save.error} />
      <div className="actions">
        {relays.length > 0 && domains.length > 1 && (
          <Button type="button" icon="plus" onClick={() => setRelays([...relays, blank(!relays.some((r) => r.all))])}>Add relay</Button>
        )}
        <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
      </div>
    </form>
  )
}

// RelayForm is one relay: its server and login, the test of both, and,
// with several domains on the mail server, whose mail goes through it.
function RelayForm({ relay: r, others, domains, set, remove }: {
  relay: Relay; others: Relay[]; domains: string[]; set: (patch: Partial<Relay>) => void; remove: () => void
}) {
  const id = useId()
  const [tested, setTested] = useState<Schemas['MailRelayTest'] | null>(null)
  const change = (patch: Partial<Relay>) => { setTested(null); set(patch) }
  const test = useAction(async () => {
    setTested(null)
    setTested(await api<Schemas['MailRelayTest']>('POST', '/admin/mail/outgoing/test', serverOf(r)))
  })
  const taken = others.flatMap((o) => (o.all ? [] : o.domains))
  // A domain gone from the mail server stays listed until it is unticked.
  const choices = [...domains, ...r.domains.filter((d) => !domains.includes(d))]
  return (
    <section className="stack mailadm-relay" aria-label={r.server || 'New relay'}>
      {others.length > 0 && (
        <div className="mailadm-section-head">
          <h3>{r.server || 'New relay'}</h3>
          <Button type="button" onClick={remove}>Remove</Button>
        </div>
      )}
      {(choices.length > 1 || !r.all) && (
        <div className="field">
          <label htmlFor={`${id}-for`}>For</label>
          <select id={`${id}-for`} value={r.all ? 'all' : 'some'} onChange={(e) => set({ all: e.target.value === 'all' })}>
            <option value="all" disabled={others.some((o) => o.all)}>{others.length ? 'All other domains' : 'All domains'}</option>
            <option value="some">Chosen domains</option>
          </select>
        </div>
      )}
      {!r.all && (
        <fieldset className="choice block">
          <legend>Domains</legend>
          {choices.map((d) => (
            <label key={d}>
              <input type="checkbox" checked={r.domains.includes(d)} disabled={taken.includes(d) && !r.domains.includes(d)}
                onChange={(e) => set({ domains: e.target.checked ? [...r.domains, d] : r.domains.filter((x) => x !== d) })} />
              <span>{d}</span>
            </label>
          ))}
        </fieldset>
      )}
      <Field label="Server" required maxLength={255} autoCapitalize="none" autoComplete="off" spellCheck={false} placeholder="smtp.example.org"
        value={r.server} onChange={(e) => change({ server: e.target.value })} />
      <div className="field-pair">
        <div className="field">
          <label htmlFor={`${id}-security`}>Security</label>
          <select id={`${id}-security`} value={r.security} onChange={(e) => {
            const security = e.target.value as Security
            change({ security, port: r.port === PORTS[r.security] ? PORTS[security] : r.port })
          }}>
            <option value="starttls">STARTTLS</option>
            <option value="tls">TLS</option>
          </select>
        </div>
        <Field label="Port" type="number" inputMode="numeric" required min={1} max={65535} value={r.port} onChange={(e) => change({ port: e.target.value })} />
      </div>
      <Field label="User name" maxLength={512} autoCapitalize="none" autoComplete="off" spellCheck={false}
        value={r.username} onChange={(e) => change({ username: e.target.value })} />
      <PasswordField label="Password" autoComplete="new-password" placeholder={r.saved ? 'Saved' : undefined}
        value={r.password} onChange={(e) => change({ password: e.target.value })} />
      <ErrorText error={test.error} />
      {tested?.error && <div className="error-text" role="alert">{tested.error}</div>}
      <div className="mailadm-test">
        <Button type="button" busy={test.busy} disabled={!r.server.trim()} onClick={() => void test.run()}>Test connection</Button>
        <span role="status">{tested?.connected && (
          <Badge tone="ok">{tested.signedIn ? 'Connected and signed in' : r.username ? 'Connected, password not tried' : 'Connected'}</Badge>
        )}</span>
      </div>
    </section>
  )
}
