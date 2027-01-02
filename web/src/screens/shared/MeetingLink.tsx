// A booking's meeting link, the same in Bookings and in the booking's
// calendar event: Start or Join while it can be joined by, else how the
// meeting stands and, when something is to be done, where; the address
// with Copy either way. A meeting of Hearth's own (token) opens its page
// (meetingPage), in a tab of its own so the call does not take this
// screen's place, and that page can still be opened after the end. The
// styles are with each screen (.meet-link), so no stylesheet is added for
// a few rules.
import { useEffect, useState } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { Icon } from '../../ui/icons'
import { Copy } from '../../ui/copy'
import { meetingPage, providerName, providers } from './providers'

// GRACE: how long after the end a link the organiser typed is offered,
// as Hearth's own meetings stay open (talk.MeetingGrace).
const GRACE = 3_600_000
// ASK: how often a meeting still being prepared is asked about.
export const ASK = 4_000

type State = NonNullable<Schemas['ApptBooking']['joinState']>
type Props = {
  url: string
  state?: State
  provider?: string
  // token: the meeting's page, while there is one.
  token?: string
  // start: the organiser's own meeting's planned start. Until then they
  // start it, whenever they like; from then on they join it.
  start?: string
  cancelled?: boolean
}

// said is how a meeting that cannot be joined stands, in a line.
function said(state: State | undefined, provider: string | undefined, cancelled?: boolean) {
  const service = providerName(provider) ?? 'The meeting service'
  switch (state) {
    case 'preparing': return `${service} is preparing this meeting…`
    case 'failed': return `${service} could not set up this meeting. Check the account, then change the booking’s time to try again.`
    case 'uncertain': return `${service} may not have set up this meeting. Check it in ${service}.`
    case 'unavailable': return provider ? `${service} is not connected` : 'Calls are not set up on this server'
    default: return cancelled ? 'Meeting cancelled' : 'Meeting ended'
  }
}

export function MeetingLink({ url, state, provider, token, start, cancelled }: Props) {
  const page = token && meetingPage(token, provider)
  const wrong = state === 'failed' || state === 'uncertain' || state === 'unavailable'
  return (
    <div className="meet-link">
      {state === 'open'
        ? <a className="btn btn-secondary" href={page || url} target="_blank" rel="noopener">
          <Icon name="video" size={18} /><span>{page && start && Date.now() <= Date.parse(start) ? 'Start' : 'Join'}</span>
        </a>
        : <span className={wrong ? 'meet-wrong' : 'muted'} role="status">{said(state, provider, cancelled)}</span>}
      {wrong && provider !== 'bigbluebutton' && provider !== 'jitsi' && providers.some((p) => p.id === provider) &&
        <a className="btn btn-secondary" href="/settings/meetings">Meeting accounts</a>}
      <Copy value={url} label="Meeting link" />
      {state === 'ended' && page && <a className="btn btn-ghost" href={page} target="_blank" rel="noopener"><Icon name="openInNew" size={18} /><span>Meeting page</span></a>}
    </div>
  )
}

// stateOf reads a meeting's page as Bookings' list says it.
function stateOf(v: Schemas['TalkMeetingView']): State {
  if (v.ended) return 'ended'
  if (v.calls) return 'open'
  switch (v.providerState) {
    case 'pending': return 'preparing'
    case 'failed':
    case 'uncertain': return v.providerState
    default: return 'unavailable'
  }
}

// BookedMeeting is the link in the event of a booking, which does not say
// how its meeting stands: Hearth's own is asked, again while it is being
// prepared, and nothing is offered to join before it answers.
export function BookedMeeting({ token, url, end }: { token?: string; url?: string; end: number }) {
  const [shown, setShown] = useState<Omit<Props, 'url'>>()
  useEffect(() => {
    if (!token) return
    let on = true
    let timer = 0
    const ask = () => api<Schemas['TalkMeetingView']>('GET', `/talk/meet/${encodeURIComponent(token)}`).then(
      (v) => {
        if (!on) return
        const state = stateOf(v)
        setShown({ state, provider: v.provider, token, start: v.organising ? v.startsAt : undefined })
        if (state === 'preparing') timer = window.setTimeout(ask, ASK)
      },
      // Forgotten long after its end; or no answer: then the page itself
      // says how it is.
      (e) => { if (on) setShown(e instanceof ApiError && e.status === 404 ? { state: 'ended' } : { state: 'open', token }) },
    )
    void ask()
    return () => { on = false; clearTimeout(timer) }
  }, [token])
  // The event's own address when the service is not known (any more).
  const page = token && (shown?.provider || !url?.endsWith(token) ? location.origin + meetingPage(token, shown?.provider) : url)
  if (page) return shown ? <MeetingLink url={page} {...shown} /> : null
  return url && /^https?:/i.test(url) ? <MeetingLink url={url} state={Date.now() < end + GRACE ? 'open' : 'ended'} /> : null
}
