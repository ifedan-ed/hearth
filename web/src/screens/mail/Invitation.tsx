// A meeting invitation in a message, as a card above its text: title,
// time in the viewer's zone, repeats, place, the meeting link, who
// organises and who is invited, and clashes with Hearth Calendar. Accept,
// Maybe and Decline put the event into Hearth Calendar with the answer
// and mail it to the organiser from the address the invitation reached;
// a cancellation or an attendee's reply updates the calendar. All of that
// is the server's (internal/mailapp/invite.go); nothing happens without a
// button press.
import { useEffect, useState } from 'react'
import { Link } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { Button } from '../../ui/ui'
import * as nc from './core/api'
import { describeRule, describeWhen, calendarPart } from './core/invitations'
import { showError, showSuccess } from './core/toast'
import type { Email } from './core/types'

function statusWord(s: string | null | undefined): string {
  return ({ ACCEPTED: 'Accepted', TENTATIVE: 'Maybe', DECLINED: 'Declined', 'NEEDS-ACTION': 'No answer yet', DELEGATED: 'Delegated' } as Record<string, string>)[s ?? ''] ?? (s ?? '')
}

function conflictTime(c: { start: string, allDay: boolean }): string {
  return c.allDay ? 'all day' : new Date(c.start).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
}

type Answer = 'ACCEPTED' | 'TENTATIVE' | 'DECLINED'

export function Invitation({ email }: { email: Email }) {
  const blobId = calendarPart(email)?.blobId ?? ''
  const [invite, setInvite] = useState<nc.Invitation | null>(null)
  const [failed, setFailed] = useState('')
  const [busy, setBusy] = useState<string | null>(null)
  const [calendar, setCalendar] = useState(0)
  const [people, setPeople] = useState(false)

  const load = async () => {
    try {
      const i = await nc.inspectInvitation(email.acct, blobId)
      setInvite(i)
      setCalendar(i.calendar?.calendarId ?? i.defaultCalendar)
    } catch (e) {
      setFailed(nc.messageOf(e))
    }
  }
  useEffect(() => {
    if (blobId) void load()
    // Once per message part.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [email.acct, blobId])

  if (failed) return <section className="mail-invite"><p className="mail-invite-error"><Icon name="alert" size={16} />{failed}</p></section>
  if (!invite) return <section className="mail-invite loading" aria-busy="true"><span className="skeleton" /></section>

  const kind = invite.method === 'CANCEL' ? 'cancel' : invite.method === 'REPLY' ? 'reply' : invite.method === 'REQUEST' && !invite.iAmOrganizer ? 'request' : 'info'
  // An organiser raises SEQUENCE when the event itself changes (RFC 5546 2.1.4).
  const label = ({ request: invite.sequence > 0 ? 'Updated invitation' : 'Invitation', cancel: 'Cancelled', reply: 'Reply', info: 'Event' } as Record<string, string>)[kind]
  const when = describeWhen(invite.start ?? null, invite.end ?? null, invite.allDay)
  const repeats = invite.rrule ? describeRule(invite.rrule) : ''
  const mine = Intl.DateTimeFormat().resolvedOptions().timeZone
  const zoneNote = invite.timezone && invite.timezone !== mine && !invite.allDay ? `Times in ${mine.replace(/_/g, ' ')}` : ''
  const status = invite.calendar?.myStatus ?? null
  const replier = invite.attendees.find((x) => !x.isMe)

  const run = async (what: string, fn: () => Promise<string>) => {
    setBusy(what)
    try {
      showSuccess(await fn())
      await load()
    } catch (e) {
      showError(nc.messageOf(e))
    } finally {
      setBusy(null)
    }
  }
  const respond = (a: Answer) => run(a, async () => `${statusWord(a)} · sent to ${(await nc.respondInvitation(email.acct, blobId, a, calendar)).to}`)

  return (
    <section className={`mail-invite ${kind}`} aria-label="Invitation">
      <header className="mail-invite-head">
        <span className="mail-invite-badge"><Icon name="calendar" size={20} /></span>
        <div>
          <div className="mail-invite-kind">{label}</div>
          <div className={`mail-invite-title${kind === 'cancel' ? ' cancelled' : ''}`}>{invite.title || '(no title)'}</div>
        </div>
      </header>
      <div className="mail-invite-facts">
        <div><Icon name="clock" size={16} /><span>{when}{zoneNote && <span className="muted"> · {zoneNote}</span>}</span></div>
        {(repeats || invite.recurrenceId) && <div><Icon name="repeat" size={16} /><span>{invite.recurrenceId ? 'One occurrence of a series' : repeats}</span></div>}
        {invite.location && <div><Icon name="pin" size={16} /><span className="wrap">{invite.location}</span></div>}
        {invite.url && <div><Icon name="video" size={16} /><a href={invite.url} target="_blank" rel="noopener noreferrer" className="mail-invite-join">Join</a></div>}
        {invite.organizer && (
          <div><Icon name="users" size={16} /><span>{invite.organizer.name || invite.organizer.email}<span className="muted"> organiser</span>
            {invite.attendees.length > 0 && <> · <button type="button" className="mail-link" aria-expanded={people} onClick={() => setPeople(!people)}>{invite.attendees.length} invited</button></>}
          </span></div>
        )}
      </div>
      {people && (
        <ul className="mail-invite-people">
          {invite.attendees.map((a) => <li key={a.email}><span>{a.name || a.email}{a.isMe && <span className="muted"> you</span>}</span><span className={`mail-answer ${a.status.toLowerCase()}`}>{statusWord(a.status)}</span></li>)}
        </ul>
      )}
      {kind === 'request' && invite.conflicts.length > 0 && (
        <p className="mail-invite-warn" role="status"><Icon name="alert" size={16} />Overlaps {invite.conflicts.map((c) => `${c.title || '(busy)'} ${conflictTime(c)}`).join(', ')}</p>
      )}
      {invite.outdated && <p className="mail-invite-warn"><Icon name="alert" size={16} />A newer version is in your calendar</p>}
      {kind === 'request' && !invite.outdated && (
        <footer className="mail-invite-actions">
          {(['ACCEPTED', 'TENTATIVE', 'DECLINED'] as Answer[]).map((a) => (
            <Button key={a} icon={a === 'ACCEPTED' ? 'check' : a === 'DECLINED' ? 'x' : 'info'} busy={busy === a} disabled={!!busy}
              className={status === a ? 'chosen' : undefined} aria-pressed={status === a} onClick={() => void respond(a)}>
              {a === 'ACCEPTED' ? 'Accept' : a === 'TENTATIVE' ? 'Maybe' : 'Decline'}
            </Button>
          ))}
          {invite.calendars.length > 1 && !invite.calendar && (
            <select aria-label="Calendar" value={calendar} onChange={(e) => setCalendar(Number(e.target.value))}>
              {invite.calendars.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
            </select>
          )}
          {invite.calendar && <Link href="/calendar" className="mail-invite-state"><Icon name="calendarDay" size={16} />{status && status !== 'NEEDS-ACTION' ? statusWord(status) : 'In your calendar'}</Link>}
        </footer>
      )}
      {kind === 'cancel' && (
        <footer className="mail-invite-actions">
          {invite.calendar && !invite.outdated
            ? <Button icon="trash" busy={busy === 'cancel'} onClick={() => void run('cancel', async () => (await nc.cancelInvitation(email.acct, blobId)) === 'absent' ? 'Not in your calendar' : 'Removed from your calendar')}>Remove from calendar</Button>
            : <span className="mail-invite-state muted">Not in your calendar</span>}
        </footer>
      )}
      {kind === 'reply' && (
        <footer className="mail-invite-actions">
          {replier && <span className="mail-invite-state">{replier.name || replier.email}: {statusWord(replier.status)}</span>}
          {invite.calendar && <Button icon="check" busy={busy === 'reply'} onClick={() => void run('reply', async () => (await nc.applyInvitationReply(email.acct, blobId)) === 'absent' ? 'Not in your calendar' : 'Calendar updated')}>Update calendar</Button>}
        </footer>
      )}
    </section>
  )
}
