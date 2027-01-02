// Messages: what happened to the mail from or to an address on a day.
// Addresses, times and results only; each look is in the audit log. One
// opens with every step and the other server's answers.
import { useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../../../api/client'
import { Icon } from '../../../../ui/icons'
import { useRows } from '../../../../ui/find'
import { Badge, Button, Dialog, Empty, ErrorText, Field, useAction } from '../../../../ui/ui'
import { dayOf, firstOf, today, when } from './format'

type Track = Schemas['MailTrack']
type Result = Schemas['TrackRecipient']['result']
type What = Schemas['TrackStep']['what']

const RESULT: Record<Result, { text: string; tone: 'neutral' | 'ok' | 'warn' }> = {
  delivered: { text: 'Delivered', tone: 'ok' }, spam: { text: 'Marked as spam', tone: 'warn' }, waiting: { text: 'Waiting', tone: 'neutral' },
  refused: { text: 'Refused', tone: 'warn' }, unknown: { text: 'No result', tone: 'neutral' },
}
const STEP: Record<What, string> = {
  received: 'Taken by Hearth Mail', tried: 'Tried', delivered: 'Delivered', spam: 'Delivered to Junk', waiting: 'Still waiting', refused: 'Refused',
}

/** The results of a message, each once, the ones that need a look first. */
function results(m: Track): Result[] {
  // Turned away before it named a recipient.
  if (!m.recipients?.length) return ['refused']
  const has = new Set(m.recipients.map((r) => r.result))
  return (['refused', 'waiting', 'spam', 'unknown', 'delivered'] as const).filter((r) => has.has(r))
}

export function Tracks() {
  const [f, setF] = useState({ address: '', day: today() })
  const [found, setFound] = useState<Schemas['MailTracks'] | null>(null)
  const [open, setOpen] = useState<Track | null>(null)
  const look = useAction(async (e: FormEvent) => {
    e.preventDefault()
    setFound(null)
    pages.go(1)
    setFound(await api<Schemas['MailTracks']>('POST', '/admin/mail/tracks', { address: f.address, ...dayOf(f.day) }))
  })
  const list = found?.messages ?? []
  const pages = useRows(found?.messages, (m) => [m.from, ...(m.recipients ?? []).map((r) => r.address)].join(' '), 'Search these messages', { own: true })
  return (
    <>
      <form className="inline-form" onSubmit={(e) => void look.run(e)}>
        <Field label="Address" type="search" inputMode="email" required maxLength={320} autoCapitalize="none" autoComplete="off" spellCheck={false} placeholder="name@example.org"
          value={f.address} onChange={(e) => setF({ ...f, address: e.target.value })} />
        <Field className="fit" label="Day" type="date" required max={today()} value={f.day} onChange={(e) => setF({ ...f, day: e.target.value })} />
        <Button kind="primary" icon="search" type="submit" busy={look.busy}>Search</Button>
      </form>
      <ErrorText error={look.error} />
      {found && (list.length === 0 ? <Empty icon="mail" text="No messages" /> : (
        <>{pages.find}<ul className="list mailflow-list">
          {pages.rows.map((m) => (
            <li key={m.id}>
              <button className="list-main" onClick={() => setOpen(m)}>
                <span className="list-icon"><Icon name="mail" /></span>
                <span className="list-text">
                  <span className="list-title">{firstOf((m.recipients ?? []).map((r) => r.address)) || 'No recipient'}</span>
                  <span className="muted">{`From ${m.from || 'Hearth Mail'} · ${when(m.at)}`}</span>
                </span>
              </button>
              <span className="badges">{results(m).map((r) => <Badge key={r} tone={RESULT[r].tone}>{RESULT[r].text}</Badge>)}</span>
            </li>
          ))}
        </ul>{pages.pager}</>
      ))}
      {found?.more && <p className="mailadm-unowned">Only the newest messages of the day are shown</p>}
      {open && (
        <Dialog open title={open.from || 'Hearth Mail'} onClose={() => setOpen(null)} page="back">
          <div className="stack">
            {(open.recipients ?? []).length > 0 && <ul className="mailflow-rows" aria-label="Recipients">
              {(open.recipients ?? []).map((r) => (
                <li key={r.address}>
                  <div className="mailflow-row-head"><span className="list-title">{r.address}</span><Badge tone={RESULT[r.result].tone}>{RESULT[r.result].text}</Badge></div>
                  {r.answer && <span className="mailflow-answer">{r.answer}</span>}
                  {(r.server || r.nextTry) && <span className="muted">{[r.server, r.nextTry && `Next try ${when(r.nextTry)}`].filter(Boolean).join(' · ')}</span>}
                </li>
              ))}
            </ul>}
            {(open.steps ?? []).length > 0 && (
              <section className="stack" aria-label="Steps">
                <h3 className="mailadm-h3">Steps</h3>
                <ol className="mailflow-rows">
                  {(open.steps ?? []).map((s, i) => (
                    <li key={i}>
                      <span>{[STEP[s.what], s.address].filter(Boolean).join(' · ')}</span>
                      {s.answer && <span className="mailflow-answer">{s.answer}</span>}
                      <span className="muted">{[when(s.at), s.server].filter(Boolean).join(' · ')}</span>
                    </li>
                  ))}
                </ol>
              </section>
            )}
          </div>
        </Dialog>
      )}
    </>
  )
}
