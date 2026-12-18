// A Talk meeting's page (/meet/<token>; internal/talk meetings.go): what
// an event's or a booking's link opens, signed in here or not. One page
// for everyone: a Hearth person joins as themselves, anyone else types a
// name first and joins as a guest (their token kept in this browser, so a
// reload or coming back joins again under the same name). The call itself
// is Talk's (call/live.ts by a meeting's Way, LiveView.tsx), loaded only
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
import { resumable } from '../talk/call/resume'
import './meet.css'

type View = Schemas['TalkMeetingView']
type Joining = Schemas['TalkJoining']
type Call = Schemas['TalkCall']
type Waiter = Schemas['TalkWaiter']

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

// watching: the page listens to the call's chunk (once per page).
let watching = false

const keyOf = (token: string) => `hearth.meetGuest.${token}`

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
  const knock = useRef(0)
  const base = `/talk/meet/${encodeURIComponent(token)}`
  const headers = useCallback((): Record<string, string> => (guest ? { 'X-Talk-Guest': guest } : {}), [guest])
  const load = useCallback(() => api<View>('GET', base, undefined, { headers: headers() }).then((v) => {
    // A guest's token no longer known (another meeting's, or forgotten):
    // the name is asked again.
    if (guest && !v.me) {
      localStorage.removeItem(keyOf(token))
      setGuest('')
    }
    setView(v)
  }, setError), [base, guest, headers, token])
  useEffect(() => {
    void load()
  }, [load])
  useEffect(() => {
    document.title = view ? `${view.title} - Hearth Suite` : 'Hearth Suite'
  }, [view])
  // Asked again now and then: while nobody here is in the call, and in it
  // by whoever lets people in (the call's data channel tells them first).
  const admits = !!view?.admits && !view.door
  useEffect(() => {
    if (view?.ended || (inCall && !admits)) return
    const t = setInterval(() => document.visibilityState === 'visible' && void load(), admits && !inCall ? POLL_DOOR : POLL)
    return () => clearInterval(t)
  }, [inCall, admits, view?.ended, load])
  useEffect(() => {
    if (!inCall || !admits) return
    let off = () => {}
    void import('../talk/call/live').then((live) => (off = live.onData(LOBBY_TOPIC, () => void load())))
    return () => off()
  }, [inCall, admits, load])

  // enter asks for the call until let in (each ask a knock: ErrLobby while
  // waiting), then joins it by the meeting's Way: the server starts it or
  // hands the one going on, with no frame encryption (meetings.go). Cancel
  // ends the round (knock moves on).
  const enter = async (video: boolean, round: number) => {
    if (!view) return
    setRefused(false)
    let first: Joining | null = null
    while (!first) {
      try {
        first = await api<Joining>('POST', `${base}/call`, { video }, { headers: headers() })
      } catch (e) {
        if (knock.current !== round) return
        if (e instanceof ApiError && e.code === 'talk_meeting_lobby') {
          setKnocking(true)
          await new Promise((r) => setTimeout(r, KNOCK))
          if (knock.current !== round) return
          continue
        }
        setKnocking(false)
        if (e instanceof ApiError && e.code === 'talk_meeting_turned_away') setRefused(true)
        else setJoinError(e)
        return
      }
    }
    if (knock.current !== round) return
    setKnocking(false)
    const live = await import('../talk/call/live')
    if (knock.current !== round) return
    if (!watching) {
      watching = true
      live.subscribe(() => {
        const l = live.getLive()
        setInCall(!!l)
        setUnread(l?.unread ?? 0)
        if (!l) setChatOpen(false)
      })
    }
    let given: Joining | null = first
    await live.enterBy(0, video, {
      title: view.title, direct: false, mini: false, noAnswer: 0, layer: () => {}, chat: true, resume: `meet:${token}`,
      breakouts: { base: (c: Call) => `${base}/calls/${c.id}`, headers },
      // The first join is the knock that got in; a later one (back after
      // a lost connection) asks again.
      join: async () => {
        const j = given ?? await api<Joining>('POST', `${base}/call`, { video }, { headers: headers() })
        given = null
        return { j, key: null }
      },
      leave: (c: Call, page: boolean) => fetch(`/api/v1${base}/calls/${c.id}/leave`, {
        method: 'POST', credentials: 'same-origin', keepalive: page, headers: { 'X-CSRF-Token': csrfToken(), ...headers() },
      }).then(() => load(), () => {}),
    })
  }

  const join = async (video: boolean) => {
    if (joining !== null) return
    const round = ++knock.current
    setJoinError(null)
    setJoining(video)
    try {
      await enter(video, round)
    } catch (e) {
      if (knock.current === round) setJoinError(e)
    } finally {
      if (knock.current === round) setJoining(null)
    }
  }

  // A reload during the call comes back into it (call/resume.ts):
  // once the page knows who this is, the call is joined again as it was.
  const resumed = useRef(false)
  useEffect(() => {
    if (resumed.current || !view?.me || view.ended || !view.calls || inCall) return
    resumed.current = true
    const r = resumable(`meet:${token}`)
    if (r) void join(r.video)
  })

  if (error && !view) {
    const gone = error instanceof ApiError && error.status === 404
    return <Frame><div className="meet-card"><h1>{gone ? 'This meeting is not there' : 'The meeting could not be opened'}</h1>{!gone && <ErrorText error={error} />}</div></Frame>
  }
  if (!view) return <Frame><Loading /></Frame>
  return (
    <Frame>
      <div className="meet-card">
        <span className="meet-icon"><Icon name="video" size={28} /></span>
        <h1>{view.title}</h1>
        <p className="meet-when">{whenText(view)}</p>
        {view.organiser && <p className="meet-muted">Organised by {view.organiser}</p>}
        {view.ended ? (
          <p className="meet-ended" role="status">This meeting has ended</p>
        ) : !view.calls ? (
          <p className="meet-muted">Calls are not set up on this server</p>
        ) : !view.me ? (
          <GuestName base={base} onJoined={(s) => (localStorage.setItem(keyOf(token), s.token), setGuest(s.token))} />
        ) : refused || view.lobby === 'refused' ? (
          <p className="meet-ended" role="status">You were not let into this meeting</p>
        ) : knocking ? (
          <div className="meet-form">
            <p className="meet-waiting" role="status"><span className="meet-spinner" aria-hidden="true" />Waiting for someone to let you in</p>
            <Button onClick={() => { knock.current++; setKnocking(false); setJoining(null) }}>Cancel</Button>
          </div>
        ) : (
          <JoinAs view={view} join={join} joining={joining} error={joinError} />
        )}
        {view.dialIn && !view.ended && <DialIn dial={view.dialIn} />}
        {view.admits && !view.ended && !inCall && <Lobby base={base} view={view} onChange={setView} />}
        {view.organising && !view.ended && <Organiser base={base} view={view} onChange={setView} />}
      </div>
      {inCall && (
        <Suspense fallback={null}>
          <LiveView full
            tools={<ChatButton open={chatOpen} unread={unread} onClick={() => setChatOpen(!chatOpen)} />}
            aside={chatOpen && <ChatPanel onClose={() => setChatOpen(false)} />} />
        </Suspense>
      )}
      {inCall && view.admits && (view.waiting?.length ?? 0) > 0 && (
        <div className="meet-lobby-float" data-surface="card"><Lobby base={base} view={view} onChange={setView} /></div>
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

// JoinAs is who joins, who is in the call already, and the two ways in.
function JoinAs({ view, join, joining, error }: { view: View; join: (video: boolean) => Promise<void>; joining: boolean | null; error: unknown }) {
  const n = view.call?.people.length ?? 0
  return (
    <div className="meet-form">
      <p className="meet-muted">Joining as {view.me}</p>
      {n > 0 && <p className="meet-in" role="status">{n === 1 ? '1 person is in the call' : `${n} people are in the call`}</p>}
      {(view.lobby === 'ask' || view.lobby === 'waiting') && <p className="meet-muted">You’ll wait in the lobby until someone lets you in.</p>}
      <ErrorText error={error} />
      <Button kind="primary" icon="video" disabled={joining !== null} busy={joining === true} onClick={() => void join(true)}>Join with video</Button>
      <Button icon="phone" disabled={joining !== null} busy={joining === false} onClick={() => void join(false)}>Join with audio only</Button>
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
  return (
    <section className="meet-organiser" aria-label="Organiser">
      <div className="meet-door">
        <span>Let people in directly</span>
        <Switch label="Let people in directly" checked={view.door} onChange={(v) => void door(v)} />
      </div>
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
