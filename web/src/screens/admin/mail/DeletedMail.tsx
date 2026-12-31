// Deleted mail (internal/mailadmin deleted.go): whether the mail server
// keeps what is deleted for good, and for how many days, for every
// mailbox (on the Limits tab); and one mailbox's deleted mail, put back
// message by message or all of it.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../../api/client'
import { useData } from '../../../lib/data'
import { useRows } from '../../../ui/find'
import { ask, Badge, Button, Dialog, Empty, ErrorText, Field, Loading, Switch, toast, useAction } from '../../../ui/ui'
import { NotNow } from '../../../ui/waiting'

/** The days offered when keeping is switched on. */
const DAYS = 30

export function KeepDeleted() {
  const { data, error, reload } = useData(() => api<Schemas['DeletedMailKept']>('GET', '/admin/mail/deleted-mail'))
  const [days, setDays] = useState('')
  useEffect(() => { if (data) setDays(data.days ? String(data.days) : '') }, [data])
  const save = useAction(async (n: number) => {
    await api('PUT', '/admin/mail/deleted-mail', { days: n })
    await reload()
    toast('Saved')
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  return (
    <section className="stack mailadm-limits" aria-label="Deleted mail">
      <div className="setting">
        <span className="setting-label"><strong>Keep deleted mail to put back</strong></span>
        <Switch label="Keep deleted mail to put back" checked={data.days > 0} disabled={save.busy} onChange={(on) => void save.run(on ? DAYS : 0)} />
      </div>
      {data.days > 0 && (
        <form className="inline-form" onSubmit={(e: FormEvent) => { e.preventDefault(); void save.run(Number(days)) }}>
          <Field className="fit" label="Days" type="number" inputMode="numeric" required min={1} max={365} value={days} onChange={(e) => setDays(e.target.value)} />
          <Button type="submit" busy={save.busy} disabled={days === String(data.days)}>Save</Button>
        </form>
      )}
      <ErrorText error={save.error} />
    </section>
  )
}

const day = (at: string) => new Date(at).toLocaleDateString([], { dateStyle: 'medium' })

export function DeletedMail({ id, address, onClose }: { id: string; address: string; onClose: () => void }) {
  const { data, error, reload } = useData(() => api<Schemas['DeletedMail']>('GET', `/admin/mail/mailboxes/${id}/deleted`), [id])
  // Every one of them when none is named, after a question.
  const back = useAction(async (messages: string[]) => {
    if (messages.length === 0 && !(await ask(`Put all ${data?.total} messages back into ${address}?`, 'Put all back', false))) return
    const { asked } = await api<Schemas['MailPutBackOutputBody']>('POST', `/admin/mail/mailboxes/${id}/deleted/restore`, { messages })
    toast(asked === 1 ? 'Putting 1 message back' : `Putting ${asked} messages back`)
    await reload()
  })
  const list = data?.messages ?? []
  const pages = useRows(data?.messages, (m) => `${m.subject ?? ''} ${m.from}`, 'Search deleted mail', { own: true })
  return (
    <Dialog open title={`Deleted mail of ${address}`} onClose={onClose} page="back">
      <div className="stack">
        {error ? <NotNow error={error} retry={reload} /> : !data ? <Loading /> : list.length === 0 ? <Empty icon="trash" text="Nothing to put back" /> : (
          <>
            <div className="mailadm-section-head">
              <h3>{data.total === 1 ? '1 message' : `${data.total} messages`}</h3>
              <Button busy={back.busy} onClick={() => void back.run([])}>Put all back</Button>
            </div>
            <ErrorText error={back.error} />
            {pages.find}
            <ul className="list mailadm-deleted">
              {pages.rows.map((m) => (
                <li key={m.id}>
                  <span className="list-main">
                    <span className="list-text">
                      <span className="list-title">{m.subject || m.from || 'No sender'}</span>
                      <span className="muted">{[m.subject && m.from, `Received ${day(m.received)}`, `Deleted ${day(m.deleted)}`].filter(Boolean).join(' · ')}</span>
                    </span>
                  </span>
                  {m.returning ? <span className="badges"><Badge>Coming back</Badge></span>
                    : <Button disabled={back.busy} aria-label={`Put back the message from ${m.from}`} onClick={() => void back.run([m.id])}>Put back</Button>}
                </li>
              ))}
            </ul>
            {pages.pager}
            {data.total > list.length && <p className="mailadm-unowned">{`The ${list.length} last deleted are listed`}</p>}
          </>
        )}
      </div>
    </Dialog>
  )
}
