// Spam: how easily Hearth Mail calls a message spam, and the senders it
// refuses or always lets through, for everyone (internal/mailadmin
// spam.go). What one person blocks is in their own Mail settings.
import { useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../../api/client'
import { useData } from '../../../lib/data'
import { useRows } from '../../../ui/find'
import { Button, ErrorText, Field, IconButton, Loading, toast, useAction } from '../../../ui/ui'
import { NotNow } from '../../../ui/waiting'

type Control = Schemas['SpamControl']

const STRENGTHS: { id: Control['strength']; title: string }[] = [
  { id: 'strict', title: 'Strict' }, { id: 'normal', title: 'Normal' }, { id: 'lenient', title: 'Lenient' }, { id: 'off', title: 'Off' },
]

export function Spam() {
  const { data, error, reload } = useData(() => api<Control>('GET', '/admin/mail/spam'))
  const act = useAction(async (fn: () => Promise<unknown>) => { await fn(); await reload() })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  return (
    <div className="stack mailadm-spam">
      <div className="field">
        <label htmlFor="mail-spam-strength">Spam filter</label>
        <select id="mail-spam-strength" value={data.strength} disabled={act.busy} onChange={(e) => void act.run(async () => {
          await api('PUT', '/admin/mail/spam', { strength: e.target.value })
          toast('Saved')
        })}>
          {STRENGTHS.map((s) => <option key={s.id} value={s.id}>{s.title}</option>)}
          {data.strength === 'custom' && <option value="custom">{`Spam from ${data.score} points`}</option>}
        </select>
      </div>
      <ErrorText error={act.error} />
      <Senders title="Blocked for everyone" list={data.blocked ?? []} blocked reload={reload} />
      <Senders title="Never spam" list={data.allowed ?? []} blocked={false} reload={reload} />
    </div>
  )
}

// Senders is one list: each sender with Remove, and a field to add one.
function Senders({ title, list, blocked, reload }: { title: string; list: Schemas['SpamSender'][]; blocked: boolean; reload: () => Promise<void> }) {
  const [sender, setSender] = useState('')
  const pages = useRows(list, (x) => x.sender, 'Search senders', { own: true })
  const act = useAction(async (fn: () => Promise<unknown>) => { await fn(); await reload() })
  return (
    <section className="stack" aria-label={title}>
      <h3 className="mailadm-h3">{title}</h3>
      {pages.find}
      {list.length > 0 && (
        <ul className="list compact">
          {pages.rows.map((s) => (
            <li key={s.id}>
              <span className="list-main"><span className="list-text"><span className="list-title">{s.sender}</span></span></span>
              <IconButton icon="trash" label={`Remove ${s.sender}`} disabled={act.busy} onClick={() => void act.run(() => api('DELETE', `/admin/mail/spam/senders/${s.id}`))} />
            </li>
          ))}
        </ul>
      )}
      {pages.pager}
      <form className="inline-form" onSubmit={(e: FormEvent) => {
        e.preventDefault()
        void act.run(async () => {
          await api('POST', '/admin/mail/spam/senders', { sender, blocked })
          setSender('')
        })
      }}>
        <Field label="Address or domain" required maxLength={253} inputMode="email" autoCapitalize="none" autoComplete="off" spellCheck={false}
          placeholder="name@example.org or example.org" value={sender} onChange={(e) => setSender(e.target.value)} />
        <Button icon="plus" type="submit" busy={act.busy}>Add</Button>
      </form>
      <ErrorText error={act.error} />
    </section>
  )
}
