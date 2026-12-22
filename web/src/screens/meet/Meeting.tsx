// A Talk meeting's page (/meet/<token>; internal/talk meetings.go): what
// an event's or a booking's link opens, signed in here or not. One page
// for everyone: a Hearth person joins as themselves, anyone else types a
// name first and joins as a guest (their token kept in this browser, so a
// reload or coming back joins again under the same name). A provider
// invitation opens its client in a separate tab after admission. Talk's call
// (call/live.ts by a meeting's Way, LiveView.tsx) is loaded only
// on Join, so the page before it stays small; it has the meeting's chat
// (call/chat.ts). The link works from when the meeting is made until it
// ends, early arrivals included; with dial-in on the server, it shows the
// numbers and the PIN to join by phone too. The organiser and the Hearth people the
// event invites come straight in and may let others in; anyone else waits
// in the lobby, the page asking every few seconds (each ask is a knock,
// and the one that is let in joins), unless the organiser turned on "Let
// people in directly". The organiser sees when the link stops, may change
// it, and may end the meeting for everyone.
import { lazy, Suspense, useCallback, useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { api, ApiError, csrfToken, type Schemas } from '../../api/client'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { Button, ErrorText, Field, Loading, Switch } from '../../ui/ui'
import { Brand } from '../Brand'
import { providerName } from '../shared/providers'
import { resumable, type Resume } from '../talk/call/resume'
import './meet.css'

type View = Schemas['TalkMeetingView']
type Joining = Schemas['TalkJoining']
type Call = Schemas['TalkCall']
type Waiter = Schemas['TalkWaiter']
type Round = { attempt: string; tickets: Set<number> }

const LiveView = lazy(() => import('../talk/call/LiveView'))
// The meeting's chat panel: its own chunk, loaded on the first open.
const ChatPanel = lazy(() => import('../talk/call/ChatPanel'))

// POLL: how often the page asks whether the meeting ended or someone is
// in the call, while nobody here is in it (guests have no event stream).
// Someone who lets people in asks more often while the door is shut, so
// a newcomer is seen soon; in the call the server tells them at once over
// the call's data channel (LOBBY_TOPIC), and POLL is only the fallback.
const POLL = 10_000
const POLL_DOOR = 3_000
// KNOCK: how often a waiting visitor asks again (the server lists them as
// waiting while they do).
const KNOCK = 3_000
// LOBBY_TOPIC: the server's word that the lobby changed (talk.LobbyTopic).
const LOBBY_TOPIC = 'hearth.lobby'

const keyOf = (token: string) => `hearth.meetGuest.${token}`

// Never offer a Talk call while the external room is being prepared or
// after its account or server disappeared. The invitation keeps polling.
function providerNotice(view: View) {
  if (view.provider === undefined && view.providerState === undefined) return
  const service = providerName(view.provider)
  if (service) {
    switch (view.providerState) {
      case 'pending': return `Preparing ${service}. This page checks again automatically.`
      case 'failed': return view.organising
        ? `The meeting could not be set up with ${service}. Check the meeting service and your account.`
        : `The meeting could not be set up with ${service}. Contact the organiser.`
      case 'uncertain': return view.organising
        ? `Hearth could not confirm the meeting. Check ${service} before creating another one.`
        : `Hearth could not confirm the meeting with ${service}. Contact the organiser.`
      case 'ready':
      case undefined:
        if (view.calls) return
    }
  }
  return 'The meeting service is unavailable. Try again later.'
}

// Reserve a blank tab during the click. A visitor can be in the lobby
// longer than the browser allows a popup after a gesture. Detach the
// opener immediately and keep the short-lived address out of Hearth's page,
// storage, history and errors. The invitation must never be a referrer.
function meetingTab(provider: string, service: string, cancel: () => void) {
  const tab = window.open('', '_blank')
  if (!tab) return null
  const controller = new AbortController()
  try {
    tab.opener = null
    if (tab.opener !== null) throw new Error()
    const doc = tab.document
    doc.title = `Joining ${service}`
    const viewport = doc.createElement('meta')
    viewport.name = 'viewport'
    viewport.content = 'width=device-width, initial-scale=1'
    doc.head.append(viewport)
    const status = doc.createElement('p')
    status.setAttribute('role', 'status')
    status.textContent = `Joining ${service}. Close this tab to cancel.`
    doc.body.append(status)
    const departing = () => {
      controller.abort()
      cancel()
    }
    tab.addEventListener('pagehide', departing, { once: true })
    const active = () => {
      try { return !tab.closed && tab.document === doc && tab.opener === null } catch { return false }
    }
    return {
      provider, active,
      signal: controller.signal,
      waiting: () => { status.textContent = 'Waiting for someone to let you in. Close this tab to cancel.' },
      close: () => {
        if (controller.signal.aborted) return
        controller.abort()
        if (active()) {
          tab.removeEventListener('pagehide', departing)
          tab.close()
        }
      },
      launch: (address: string) => {
        const url = new URL(address)
        if (!active() || url.protocol !== 'https:' || url.origin === location.origin || url.username || url.password) throw new Error()
        const link = doc.createElement('a')
        link.target = '_self'
        link.rel = 'noopener noreferrer'
        link.referrerPolicy = 'no-referrer'
        link.href = url.href
        tab.removeEventListener('pagehide', departing)
        link.click()
      },
    }
  } catch {
    tab.close()
    return null
  }
}

// Provider failures can carry an address. Only show our own retry advice.
const providerError = (provider?: string, blocked = false) => new ApiError(0, 'meeting_join_failed', blocked
  ? 'Allow pop-ups for Hearth, then try again.'
  : `Could not open ${providerName(provider) ?? 'the meeting'}. Try again.`)

export default function Meeting({ token }: { token: string }) {
  useUsable()
  const [guest, setGuest] = useState(() => localStorage.getItem(keyOf(token)) ?? '')
  const [view, setView] = useState<View | null>(null)
  const [error, setError] = useState<unknown>(null)
  // inCall: a call is on in this tab (live.ts says, once it is loaded).
  const [inCall, setInCall] = useState(false)
  // The meeting's chat beside the call: open or not, and the messages not
  // read yet (live.ts keeps the count; the chat's own chunk counts).
  const [chatOpen, setChatOpen] = useState(false)
  const [unread, setUnread] = useState(0)
  // knocking: waiting in the lobby (the round started by Join); refused:
  // turned away.
  const [knocking, setKnocking] = useState(false)
  const [joining, setJoining] = useState<boolean | null>(null)
  const [joinError, setJoinError] = useState<unknown>(null)
  const [refused, setRefused] = useState(false)
  const [launched, setLaunched] = useState(false)
  const pendingTab = useRef<ReturnType<typeof meetingTab>>(null)
  const watching = useRef<(() => void) | null>(null)
  // Each press of Join has its own set of tickets. A cancelled request
  // can still return the same call as a later press.
  const knock = useRef<Round | null>(null)
  const pending = useRef(new Set<Round>())
  const handed = useRef(0)
  const leaving = useRef(new Map<number, Promise<void>>())
  const base = `/talk/meet/${encodeURIComponent(token)}`
  const headers = useCallback((): Record<string, string> => (guest ? { 'X-Talk-Guest': guest } : {}), [guest])
  // Polls and the lobby listener share a request. A decision from a
  // host supersedes any older read still on its way back.
  const reading = useRef<Promise<void> | null>(null)
  const update = useCallback((v: View) => {
    reading.current = null
    setError(null)
    setView((previous) => {
      if (previous?.ended) return previous
      // One invitation belongs to one service. A partial response from
      // another server during an upgrade must not turn it into a Talk call.
      if (previous?.provider && previous.provider !== v.provider) {
        return { ...v, provider: previous.provider, providerState: 'unavailable', calls: false }
      }
      return v
    })
  }, [])
  const load = useCallback((afterLeave = false) => {
    if (reading.current && !afterLeave) return reading.current
    const request: Promise<void> = api<View>('GET', base, undefined, { headers: headers() }).then((v) => {
      if (reading.current !== request) return
      // A guest's token no longer known (another meeting's, or forgotten):
      // the name is asked again.
      if (guest && !v.me) {
        localStorage.removeItem(keyOf(token))
        setGuest('')
      }
      update(v)
    }, (e) => {
      if (reading.current !== request) return
      reading.current = null
      setError(e)
    })
    reading.current = request
    return request
  }, [base, guest, headers, token, update])
  useEffect(() => {
    void load()
    return () => { reading.current = null }
  }, [load])
  useEffect(() => {
    document.title = view ? `${view.title} - Hearth Suite` : 'Hearth Suite'
  }, [view])
  // Asked again now and then: while nobody here is in the call, and in it
  // by whoever lets people in (the call's data channel tells them first).
  const admits = !!view?.admits && !view.door
  useEffect(() => {
    if (view?.ended || (inCall && !admits)) return
    // A host coming back to this tab sees new arrivals now.
    const refresh = () => { if (document.visibilityState === 'visible') void load() }
    const t = setInterval(refresh, admits && !inCall ? POLL_DOOR : POLL)
    document.addEventListener('visibilitychange', refresh)
    return () => {
      clearInterval(t)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [inCall, admits, view?.ended, load])
  useEffect(() => {
    if (!inCall || !admits) return
    let active = true
    let off = () => {}
    void import('../talk/call/live').then((live) => {
      if (active) off = live.onData(LOBBY_TOPIC, () => void load())
    })
    return () => { active = false; off() }
  }, [inCall, admits, load])

  const leave = useCallback((id: number, page: boolean, attempt: string, cancel: boolean) => fetch(`/api/v1${base}/calls/${id}/leave`, {
    method: 'POST', credentials: 'same-origin', keepalive: page,
    headers: { 'X-CSRF-Token': csrfToken(), 'X-Talk-Attempt': attempt, 'X-Talk-Cancel': String(cancel), ...headers() },
  }).then(() => page ? undefined : load(true), () => {}), [base, headers, load])

  // A ticket can start an empty call on the server. Give it back even
  // on pagehide or a failed import. If another Join is waiting, let it
  // decide which ticket it needs before leaving any of them.
  const release = useCallback((id: number, attempt: string) => {
    if (handed.current === id || leaving.current.has(id)) return
    if (knock.current) {
      knock.current.tickets.add(id)
      return
    }
    leaving.current.set(id, leave(id, true, attempt, true).finally(() => { leaving.current.delete(id) }))
  }, [leave])
  const finish = useCallback(() => {
    const round = knock.current
    if (!round) return
    knock.current = null
    pendingTab.current?.close()
    pendingTab.current = null
    round.tickets.forEach((id) => release(id, round.attempt))
    setKnocking(false)
    setJoining(null)
  }, [release])
  useEffect(() => {
    if (pendingTab.current && (!view?.me || view.provider !== pendingTab.current.provider || providerNotice(view) || view.ended || view.lobby === 'refused')) finish()
  }, [view, finish])
  useEffect(() => {
    addEventListener('pagehide', finish)
    return () => {
      removeEventListener('pagehide', finish)
      finish()
      watching.current?.()
      watching.current = null
    }
  }, [finish])

  // Each attempt is a lobby knock. An admitted visitor takes the
  // provider's short-lived address or joins Talk by the meeting's Way.
  // Cancel ends the round, including any pending provider request.
  const enter = async (video: boolean, round: Round, restore?: Resume) => {
    if (!view?.me || !view.calls || view.ended || providerNotice(view)) return
    setRefused(false)
    let tab: ReturnType<typeof meetingTab> = null
    if (view.provider !== undefined) {
      const service = providerName(view.provider)
      if (!service) return
      setLaunched(false)
      tab = meetingTab(view.provider, service, () => { if (knock.current === round) finish() })
      if (!tab) {
        setJoinError(providerError(view.provider, true))
        return
      }
      pendingTab.current = tab
    }
    // A previous leave already sent may end an empty call. Let it
    // finish before asking the server for another ticket.
    if (leaving.current.size) await Promise.all(leaving.current.values())
    if (knock.current !== round) return
    const ticket = () => api<Joining>('POST', `${base}/call`, { video }, { headers: { 'X-Talk-Attempt': round.attempt, ...headers() } })
    let first: Joining | null = null
    while (!first) {
      try {
        if (tab) {
          if (!tab.active()) return
          const action = tab.provider === 'plugnmeet' ? 'plugnmeet' : 'conference'
          const result = await api<{ url: string }>('POST', `${base}/${action}`, undefined, { headers: headers(), signal: tab.signal })
          if (knock.current !== round) return
          tab.launch(result.url)
          pendingTab.current = null
          setLaunched(true)
          return
        }
        first = await ticket()
      } catch (e) {
        if (knock.current !== round) return
        if (e instanceof ApiError && e.code === 'talk_meeting_lobby') {
          setKnocking(true)
          tab?.waiting()
          await new Promise((r) => setTimeout(r, KNOCK))
          if (knock.current !== round) return
          continue
        }
        setKnocking(false)
        if (tab && e instanceof ApiError && ['conference_pending', 'conference_unavailable'].includes(e.code)) {
          setJoinError(new ApiError(e.status, e.code, e.code === 'conference_pending'
            ? 'The meeting is being prepared. Try again shortly.' : 'The meeting service is unavailable. Try again later.'))
          void load(true)
          return
        }
        if (e instanceof ApiError && e.code === 'talk_meeting_turned_away') setRefused(true)
        else setJoinError(tab ? providerError(tab.provider) : e)
        return
      }
    }
    const id = first.call.id
    if (knock.current !== round) return release(id, round.attempt)
    round.tickets.add(id)
    setKnocking(false)
    const live = await import('../talk/call/live')
    if (knock.current !== round) return
    if (!watching.current) {
      watching.current = live.subscribe(() => {
        const l = live.getLive()
        setInCall(!!l)
        setUnread(l?.unread ?? 0)
        if (!l) {
          handed.current = 0
          setChatOpen(false)
        }
      })
    }
    let given: Joining | null = first
    await live.enterBy(0, video, {
      title: view.title, direct: false, mini: false, noAnswer: 0, layer: () => {}, chat: true, resume: `meet:${token}`, restore,
      breakouts: { base: (c: Call) => `${base}/calls/${c.id}`, headers },
      // The first join is the knock that got in; a later one (back after
      // a lost connection) asks again.
      join: async () => {
        if (given && knock.current !== round) throw new Error('Meeting join cancelled')
        const j = given ?? await ticket()
        if (given) {
          handed.current = j.call.id
          round.tickets.delete(j.call.id)
          finish()
        }
        given = null
        return { j, key: null }
      },
      leave: (c, page) => leave(c.id, page, round.attempt, c.id !== id || live.getLive()?.phase !== 'in'),
    })
  }

  const join = async (video: boolean, restore?: Resume) => {
    if (knock.current || inCall) return
    // Overlapping retries in this tab can claim the very same ticket.
    // Separate tabs share the guest's name and identity, never this id.
    const attempt = view?.provider ? '' : pending.current.values().next().value?.attempt ?? crypto.randomUUID()
    const round = { attempt, tickets: new Set<number>() }
    pending.current.add(round)
    knock.current = round
    setJoinError(null)
    setJoining(video)
    try {
      await enter(video, round, restore)
    } catch (e) {
      if (knock.current === round) setJoinError(view?.provider ? providerError(view.provider) : e)
    } finally {
      if (knock.current === round) finish()
      pending.current.delete(round)
    }
  }

  // A reload during the call comes back into it (call/resume.ts):
  // once the page knows who this is, the call is joined again as it was.
  const resumed = useRef(false)
  useEffect(() => {
    if (resumed.current || !view?.me || view.provider !== undefined || providerNotice(view) || view.ended || !view.calls || inCall) return
    resumed.current = true
    const r = resumable(`meet:${token}`)
    if (r) void join(r.video, r)
  })

  if (error && !view) {
    const gone = error instanceof ApiError && error.status === 404
    return <Frame><div className="meet-card"><h1>{gone ? 'This meeting is not there' : 'The meeting could not be opened'}</h1>{!gone && <ErrorText error={error} />}</div></Frame>
  }
  if (!view) return <Frame><Loading /></Frame>
  const notice = providerNotice(view)
  return (
    <Frame>
      <div className="meet-card">
        <span className="meet-icon"><Icon name="video" size={28} /></span>
        <h1>{view.title}</h1>
        <p className="meet-when">{whenText(view)}</p>
        {view.organiser && <p className="meet-muted">Organised by {view.organiser}</p>}
        {view.recording && !view.ended && <p className="meet-muted meet-recorded"><Icon name="dot" size={16} />This meeting may be recorded</p>}
        {view.ended ? (
          <p className="meet-ended" role="status">This meeting has ended</p>
        ) : notice ? (
          <p className="meet-muted" role="status">{notice}</p>
        ) : !view.calls ? (
          <p className="meet-muted">Calls are not set up on this server</p>
        ) : !view.me ? (
          <GuestName base={base} onJoined={(s) => (localStorage.setItem(keyOf(token), s.token), setGuest(s.token))} />
        ) : refused || view.lobby === 'refused' ? (
          <p className="meet-ended" role="status">You were not let into this meeting</p>
        ) : knocking ? (
          <div className="meet-form">
            <p className="meet-waiting" role="status"><span className="meet-spinner" aria-hidden="true" />Waiting for someone to let you in</p>
            <Button onClick={finish}>Cancel</Button>
          </div>
        ) : (
          <JoinAs view={view} join={join} joining={joining} error={joinError} cancel={finish} launched={launched} />
        )}
        {view.provider === undefined && !notice && view.dialIn && !view.ended && <DialIn dial={view.dialIn} />}
        {view.admits && !view.ended && !inCall && <Lobby base={base} view={view} onChange={update} />}
        {view.organising && !view.ended && <Organiser base={base} view={view} onChange={update} />}
        {view.organising && (view.recorder || view.recording) && <Recordings base={base} />}
      </div>
      {inCall && (
        <Suspense fallback={null}>
          <LiveView full
            tools={<ChatButton open={chatOpen} unread={unread} onClick={() => setChatOpen(!chatOpen)} />}
            aside={chatOpen && <ChatPanel onClose={() => setChatOpen(false)} />} />
        </Suspense>
      )}
      {inCall && view.admits && (view.waiting?.length ?? 0) > 0 && (
        <div className="meet-lobby-float" data-surface="card"><Lobby base={base} view={view} onChange={update} /></div>
      )}
    </Frame>
  )
}

function Frame({ children }: { children: ReactNode }) {
  return (
    <div className="meet-page">
      <header className="meet-bar"><Brand small /></header>
      <main className="meet-main">{children}</main>
    </div>
  )
}

// whenText is the meeting's time in this browser's zone.
function whenText(v: View): string {
  const day = new Intl.DateTimeFormat(undefined, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' })
  const time = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit' })
  const s = new Date(v.startsAt)
  if (!v.endsAt) return `${day.format(s)}, ${time.format(s)}`
  const e = new Date(v.endsAt)
  const sameDay = s.toDateString() === e.toDateString()
  return sameDay ? `${day.format(s)}, ${time.format(s)} to ${time.format(e)}` : `${day.format(s)}, ${time.format(s)} to ${day.format(e)}, ${time.format(e)}`
}

// GuestName asks a visitor without an account here for the name the
// others see.
function GuestName({ base, onJoined }: { base: string; onJoined: (s: Schemas['TalkMeetingGuestSession']) => void }) {
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      onJoined(await api<Schemas['TalkMeetingGuestSession']>('POST', `${base}/guest`, { name: name.trim() }))
    } catch (err) {
      setError(err)
      setBusy(false)
    }
  }
  return (
    <form className="meet-form" onSubmit={(e) => void submit(e)}>
      <Field label="Your name" autoFocus maxLength={100} autoComplete="name" value={name} onChange={(e) => setName(e.target.value)} />
      <ErrorText error={error} />
      <Button kind="primary" type="submit" busy={busy} disabled={!name.trim()}>Continue</Button>
    </form>
  )
}

// JoinAs shows the visitor which service they are about to join.
function JoinAs({ view, join, joining, error, cancel, launched }: {
  view: View; join: (video: boolean) => Promise<void>; joining: boolean | null; error: unknown; cancel: () => void; launched: boolean
}) {
  const n = view.call?.people.length ?? 0
  const service = providerName(view.provider)
  // Ahead of time the organiser starts the meeting, whenever they like;
  // nobody else is there to join yet.
  const verb = view.organising && n === 0 && Date.now() <= Date.parse(view.startsAt) ? 'Start' : 'Join'
  return (
    <div className="meet-form">
      <p className="meet-muted">Joining as {view.me}</p>
      {!view.provider && n > 0 && <p className="meet-in" role="status">{n === 1 ? '1 person is in the call' : `${n} people are in the call`}</p>}
      {!launched && (view.lobby === 'ask' || view.lobby === 'waiting') && <p className="meet-muted">You’ll wait in the lobby until someone lets you in.</p>}
      {service && (launched
        ? <p className="meet-in" role="status">{service} opened in a new tab.{view.admits && ' Keep this page open to admit visitors.'}</p>
        : <p className="meet-muted">Joining opens {service} in a new tab{view.provider === 'bigbluebutton' || view.provider === 'jitsi' || view.provider === 'plugnmeet'
          ? ' and shares your name with the meeting service.' : '. The meeting service may ask you to sign in.'}</p>)}
      <ErrorText error={error} />
      {view.provider
        ? <Button kind="primary" icon="video" busy={joining !== null} onClick={() => void join(true)}>{launched ? 'Join again' : verb}</Button>
        : <>
          <Button kind="primary" icon="video" disabled={joining !== null} busy={joining === true} onClick={() => void join(true)}>{verb} with video</Button>
          <Button icon="phone" disabled={joining !== null} busy={joining === false} onClick={() => void join(false)}>{verb} with audio only</Button>
        </>}
      {joining !== null && <Button onClick={cancel}>Cancel</Button>}
    </div>
  )
}

// DialIn is how to join by phone (internal/talk dialin.go): each number
// to call, and the PIN to key in then #. A caller waits in the lobby like
// a guest, named by their number's last digits.
function DialIn({ dial }: { dial: Schemas['TalkDialIn'] }) {
  const pin = dial.pin.replace(/(\d{3})(?=\d)/g, '$1 ')
  return (
    <section className="meet-dial" aria-label="Join by phone">
      <h2>Join by phone</h2>
      <dl>
        {dial.numbers.map((n) => (
          <div key={n.number}>
            <dt>{n.label}</dt>
            <dd><a href={`tel:${n.number},,,${dial.pin}%23`}>{n.number}</a></dd>
          </div>
        ))}
        <div>
          <dt>PIN</dt>
          <dd className="meet-dial-pin">{pin} #</dd>
        </div>
      </dl>
    </section>
  )
}

// ChatButton is the meeting's Chat among the call's controls, drawn as
// they are (live.css), with the count of messages not read yet.
function ChatButton({ open, unread, onClick }: { open: boolean; unread: number; onClick: () => void }) {
  const label = open ? 'Close the chat' : unread ? `Chat, ${unread} new` : 'Chat'
  return (
    <span className="call-ctl-badged">
      <button type="button" className={`call-ctl big${open ? ' active' : ''}`} aria-label={label} title={label} aria-pressed={open || undefined} onClick={onClick}>
        <Icon name="chat" size={24} />
      </button>
      {unread > 0 && !open && <span className="call-badge" aria-hidden="true">{unread > 99 ? '99+' : unread}</span>}
    </span>
  )
}

// Lobby is who waits to come in, for someone who may let them in: each
// one let in or turned away, or everyone let in at once.
function Lobby({ base, view, onChange }: { base: string; view: View; onChange: (v: View) => void }) {
  const [error, setError] = useState<unknown>(null)
  const list: Waiter[] = view.waiting ?? []
  if (!list.length) return null
  const decide = async (admit: boolean, who?: number) => {
    setError(null)
    try {
      onChange(await api<View>('POST', `${base}/lobby`, who ? { who: [who], admit } : { admit }))
    } catch (err) { setError(err) }
  }
  return (
    <section className="meet-lobby" aria-label="Waiting to join">
      <h2>Waiting to join</h2>
      <ul>
        {list.map((w) => (
          <li key={w.who}>
            <span className="meet-lobby-name">{w.name}{w.who < 0 && <span className="meet-muted"> (guest)</span>}</span>
            <Button onClick={() => void decide(false, w.who)} aria-label={`Turn ${w.name} away`}>Deny</Button>
            <Button kind="primary" onClick={() => void decide(true, w.who)} aria-label={`Let ${w.name} in`}>Admit</Button>
          </li>
        ))}
      </ul>
      {list.length > 1 && <Button onClick={() => void decide(true)}>Admit all</Button>}
      <ErrorText error={error} />
    </section>
  )
}

// local is an instant as a datetime-local field shows it, in this
// browser's zone.
function local(iso: string): string {
  const d = new Date(iso)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`
}

// Organiser is the organiser's part: when the link stops (the event's end
// and an hour, or a time of their own), and ending it for everyone.
function Organiser({ base, view, onChange }: { base: string; view: View; onChange: (v: View) => void }) {
  const [until, setUntil] = useState(view.until ? local(view.until) : '')
  const [sure, setSure] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const save = async (to: string | null) => {
    setError(null)
    try {
      const v = await api<View>('PUT', `${base}/until`, to ? { until: new Date(to).toISOString() } : {})
      onChange(v)
      setUntil(v.until ? local(v.until) : '')
    } catch (err) { setError(err) }
  }
  const end = async () => {
    try {
      await api('POST', `${base}/end`)
      onChange({ ...view, ended: true, call: undefined })
    } catch (err) { setError(err) }
  }
  const door = async (open: boolean) => {
    setError(null)
    try {
      onChange(await api<View>('PUT', `${base}/door`, { open }))
    } catch (err) { setError(err) }
  }
  const record = async (allow: boolean) => {
    setError(null)
    try {
      onChange(await api<View>('PUT', `${base}/recording`, { allow }))
    } catch (err) { setError(err) }
  }
  return (
    <section className="meet-organiser" aria-label="Organiser">
      <div className="meet-door">
        <span>Let people in directly</span>
        <Switch label="Let people in directly" checked={view.door} onChange={(v) => void door(v)} />
      </div>
      {(view.recorder || view.recording) && <>
        <div className="meet-door">
          <span>Allow recording</span>
          <Switch label="Allow recording" checked={!!view.recording} disabled={!view.recorder} onChange={(v) => void record(v)} />
        </div>
        <p className="meet-muted">Changing this closes the meeting if it is running. Everyone can join again.</p>
      </>}
      <Field label="Link works until" type="datetime-local" value={until} onChange={(e) => setUntil(e.target.value)} />
      <div className="meet-actions">
        <Button disabled={!until} onClick={() => void save(until)}>Save</Button>
        {view.untilSet && <Button onClick={() => void save(null)}>An hour after the end</Button>}
      </div>
      {sure ? (
        <div className="meet-actions">
          <Button kind="danger" onClick={() => void end()}>End for everyone</Button>
          <Button onClick={() => setSure(false)}>Cancel</Button>
        </div>
      ) : (
        <Button kind="danger" onClick={() => setSure(true)}>End meeting</Button>
      )}
      <ErrorText error={error} />
    </section>
  )
}

// Recordings lists the organiser's recordings of this meeting, saved in
// their Files once the meeting service has made them (a few minutes after
// each recording stops). Asked once when the page opens.
function Recordings({ base }: { base: string }) {
  const [list, setList] = useState<Schemas['Saved'][]>([])
  useEffect(() => {
    let live = true
    api<Schemas['MeetRecordingsOutputBody']>('GET', `${base}/recordings`)
      .then((r) => { if (live) setList(r.recordings ?? []) })
      .catch(() => undefined)
    return () => { live = false }
  }, [base])
  if (!list.length) return null
  return (
    <section className="meet-recordings" aria-label="Recordings">
      <h2>Recordings</h2>
      <ul>
        {list.map((r) => (
          <li key={r.file}><a href={`/files/id/${r.file}`}><Icon name="film" size={16} />{r.name}</a></li>
        ))}
      </ul>
    </section>
  )
}
