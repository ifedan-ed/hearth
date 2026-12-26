// Waiting: the mail that has not gone out, the oldest first: to whom, why
// (the other server's words) and when it is tried next. One opens with
// each recipient, and is tried now or cancelled.
import { useState } from 'react'
import { api, type Schemas } from '../../../../api/client'
import { useData } from '../../../../lib/data'
import { Icon } from '../../../../ui/icons'
import { useRows } from '../../../../ui/pager'
import { ask, Badge, Button, Dialog, Empty, ErrorText, Loading, toast, useAction } from '../../../../ui/ui'
import { firstOf, when } from './format'

type Message = Schemas['WaitingMessage']

const waitingOf = (m: Message) => (m.recipients ?? []).filter((r) => r.state === 'waiting')
const senderOf = (m: { from: string }) => m.from || 'Hearth Mail'
/** Not tried yet and not due: a message meant to go out later. */
const later = (m: Message) => waitingOf(m).every((r) => r.tries === 0) && !!m.nextTry && Date.parse(m.nextTry) > Date.now()

export function Waiting() {
  const { data, error, reload } = useData(() => api<Schemas['WaitingMail']>('GET', '/admin/mail/waiting'))
  const [openId, setOpenId] = useState<string | null>(null)
  const pages = useRows(data?.messages, (m) => [senderOf(m), ...(m.recipients ?? []).flatMap((r) => [r.address, r.reason])].join(' '), 'Search waiting mail')
  if (error) return <Failed error={error} again={reload} />
  if (!data) return <Loading />
  const list = data.messages ?? []
  const open = list.find((m) => m.id === openId) ?? null
  return (
    <>
      <div className="mailadm-section-head">
        <h3>{data.total === 1 ? '1 message' : `${data.total} messages`}</h3>
        <Button icon="refresh" onClick={() => void reload()}>Refresh</Button>
      </div>
      {pages.find}
      {list.length === 0 ? <Empty icon="check" text="Nothing is waiting" /> : (
        <ul className="list mailflow-list">
          {pages.rows.map((m) => {
            const to = waitingOf(m)
            return (
              <li key={m.id}>
                <button className="list-main" onClick={() => setOpenId(m.id)}>
                  <span className="list-icon"><Icon name="clock" /></span>
                  <span className="list-text">
                    <span className="list-title">{firstOf(to.map((r) => r.address))}</span>
                    <span className="muted">{`From ${senderOf(m)} · ${when(m.since)}`}</span>
                    {to[0]?.reason && <span className="muted">{to[0].reason}</span>}
                  </span>
                </button>
                {later(m) && <span className="badges"><Badge>Goes out later</Badge></span>}
              </li>
            )
          })}
        </ul>
      )}
      {pages.pager}
      {open && <MessageDialog m={open} onClose={() => setOpenId(null)} onChanged={reload} />}
    </>
  )
}

/** A screen that could not be read, with a way to ask again. */
export function Failed({ error, again }: { error: unknown; again: () => Promise<unknown> }) {
  return (
    <div className="stack">
      <ErrorText error={error} />
      <div><Button icon="refresh" onClick={() => void again()}>Try again</Button></div>
    </div>
  )
}

const STATE: Record<Schemas['WaitingRecipient']['state'], { text: string; tone: 'neutral' | 'ok' | 'warn' }> = {
  waiting: { text: 'Waiting', tone: 'neutral' }, delivered: { text: 'Delivered', tone: 'ok' }, refused: { text: 'Refused', tone: 'warn' },
}

// MessageDialog is one waiting message. What it shows follows the list: a
// message that went out meanwhile closes it.
function MessageDialog({ m, onClose, onChanged }: { m: Message; onClose: () => void; onChanged: () => Promise<void> }) {
  const act = useAction(async (fn: () => Promise<void>) => {
    try {
      await fn()
    } finally {
      await onChanged()
    }
  })
  const path = `/admin/mail/waiting/${m.id}`
  return (
    <Dialog open title={senderOf(m)} onClose={onClose} page="back">
      <div className="stack">
        <dl className="mailadm-facts">
          <dt>Since</dt><dd>{when(m.since)}</dd>
          {m.nextTry && <><dt>Next try</dt><dd>{when(m.nextTry)}</dd></>}
        </dl>
        <ul className="mailflow-rows" aria-label="Recipients">
          {(m.recipients ?? []).map((r) => (
            <li key={r.address}>
              <div className="mailflow-row-head"><span className="list-title">{r.address}</span><Badge tone={STATE[r.state].tone}>{STATE[r.state].text}</Badge></div>
              {r.reason && <span className="mailflow-answer">{r.reason}</span>}
              <span className="muted">
                {[r.server, r.tries > 0 && (r.tries === 1 ? 'Tried once' : `Tried ${r.tries} times`), r.nextTry && `Next ${when(r.nextTry)}`, r.givesUp && `Gives up ${when(r.givesUp)}`].filter(Boolean).join(' · ')}
              </span>
            </li>
          ))}
        </ul>
        <ErrorText error={act.error} />
        <div className="actions">
          <Button kind="danger" disabled={act.busy} onClick={() => void act.run(async () => {
            if (!(await ask(`Cancel this message from ${senderOf(m)}?`, 'Cancel message'))) return
            await api('DELETE', path)
            toast('Message cancelled')
          })}>Cancel message</Button>
          <Button kind="primary" icon="refresh" busy={act.busy} onClick={() => void act.run(async () => {
            await api('POST', `${path}/try`)
            toast('Trying now')
          })}>Try now</Button>
        </div>
      </div>
    </Dialog>
  )
}
