// Blocked: the network addresses the mail server shuts out, why and until
// when, each let in with one press; and the ones it never shuts out.
import { useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../../../api/client'
import { useData } from '../../../../lib/data'
import { Icon } from '../../../../ui/icons'
import { useRows } from '../../../../ui/pager'
import { ask, Button, Empty, ErrorText, Field, IconButton, Loading, toast, useAction } from '../../../../ui/ui'
import { when } from './format'
import { Failed } from './Waiting'

const REASON: Record<Schemas['BlockedAddress']['reason'], string> = {
  recipients: 'Wrote to too many unknown addresses', password: 'Too many wrong passwords', idle: 'Held connections open', scanning: 'Looked for weak spots',
  manual: 'Blocked by hand', other: 'Blocked',
}

export function Blocked() {
  const { data, error, reload } = useData(() => api<Schemas['BlockedAddresses']>('GET', '/admin/mail/blocked'))
  const [f, setF] = useState({ address: '', note: '' })
  const act = useAction(async (fn: () => Promise<void>) => { await fn(); await reload() })
  const allow = (address: string, note: string) => api('POST', '/admin/mail/allowed', { address, note })
  const pages = useRows(data?.blocked, (b) => `${b.address} ${REASON[b.reason]}`, 'Search blocked addresses')
  if (error) return <Failed error={error} again={reload} />
  if (!data) return <Loading />
  const blocked = data.blocked ?? []
  const allowed = data.allowed ?? []
  return (
    <>
      <section className="stack" aria-label="Blocked now">
        <div className="mailadm-section-head">
          <h3>Blocked now</h3>
          <Button icon="refresh" onClick={() => void reload()}>Refresh</Button>
        </div>
        {pages.find}
        {blocked.length === 0 ? <Empty icon="check" text="Nobody is blocked" /> : (
          <ul className="list mailflow-list">
            {pages.rows.map((b) => (
              <li key={b.id}>
                <span className="list-main">
                  <span className="list-text">
                    <span className="list-title">{b.address}</span>
                    <span className="muted">{`${REASON[b.reason]} · ${b.until ? `until ${when(b.until)}` : 'until you let it in'}`}</span>
                  </span>
                </span>
                <span className="mailflow-row-actions">
                  <Button disabled={act.busy} aria-label={`Let ${b.address} in`} onClick={() => void act.run(async () => {
                    await api('DELETE', `/admin/mail/blocked/${b.id}`)
                    toast('Let in')
                  })}>Let in</Button>
                  <Button disabled={act.busy} aria-label={`Always allow ${b.address}`} onClick={() => void act.run(async () => {
                    if (!(await ask(`Never block ${b.address}?`, 'Always allow', false))) return
                    await allow(b.address, '')
                    toast('Always allowed')
                  })}>Always allow</Button>
                </span>
              </li>
            ))}
          </ul>
        )}
        {pages.pager}
      </section>
      <section className="stack" aria-label="Always allowed">
        <div className="mailadm-section-head"><h3>Always allowed</h3></div>
        {allowed.length > 0 && (
          <ul className="list compact">
            {allowed.map((a) => (
              <li key={a.id}>
                <span className="list-main">
                  <span className="list-icon"><Icon name="check" /></span>
                  <span className="list-text">
                    <span className="list-title">{a.address}</span>
                    {(a.note || a.until) && <span className="muted">{[a.note, a.until && `until ${when(a.until)}`].filter(Boolean).join(' · ')}</span>}
                  </span>
                </span>
                <IconButton icon="trash" label={`Remove ${a.address}`} disabled={act.busy} onClick={() => void act.run(async () => {
                  if (!(await ask(`${a.address} can be blocked again.`, 'Remove'))) return
                  await api('DELETE', `/admin/mail/allowed/${a.id}`)
                  toast('Removed')
                })} />
              </li>
            ))}
          </ul>
        )}
        <form className="inline-form" onSubmit={(e: FormEvent) => {
          e.preventDefault()
          void act.run(async () => {
            await allow(f.address, f.note)
            setF({ address: '', note: '' })
            toast('Always allowed')
          })
        }}>
          <Field label="IP address" required maxLength={64} autoCapitalize="none" autoComplete="off" spellCheck={false} placeholder="192.0.2.10" value={f.address}
            onChange={(e) => setF({ ...f, address: e.target.value })} />
          <Field label="Note" maxLength={200} value={f.note} onChange={(e) => setF({ ...f, note: e.target.value })} />
          <Button icon="plus" type="submit" busy={act.busy}>Add</Button>
        </form>
      </section>
      <ErrorText error={act.error} />
    </>
  )
}
