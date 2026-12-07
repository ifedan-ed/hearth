// A Talk meeting's page (/meet/<token>; internal/talk meetings.go): what
// an event's or a booking's link opens, signed in here or not. One page
// for everyone: a Hearth person joins as themselves, anyone else types a
// name first and joins as a guest (their token kept in this browser, so a
// reload or coming back joins again under the same name). The call itself
// is Talk's (call/live.ts by a meeting's Way, LiveView.tsx), loaded only
// on Join, so the page before it stays small. No lobby: the link works
// from when the meeting is made until it ends, early arrivals included.
// The organiser sees when the link stops, may change it, and may end the
// meeting for everyone.
import { lazy, Suspense, useCallback, useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { api, ApiError, csrfToken, type Schemas } from '../../api/client'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { Button, ErrorText, Field, Loading } from '../../ui/ui'
import { Brand } from '../Brand'
import './meet.css'

type View = Schemas['TalkMeetingView']
type Joining = Schemas['TalkJoining']
type Call = Schemas['TalkCall']

const LiveView = lazy(() => import('../talk/call/LiveView'))

// POLL: how often the page asks whether the meeting ended or someone is
// in the call, while nobody here is in it (guests have no event stream).
const POLL = 10_000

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
  // Asked again now and then while nobody here is in the call.
  useEffect(() => {
    if (inCall || view?.ended) return
    const t = setInterval(() => document.visibilityState === 'visible' && void load(), POLL)
    return () => clearInterval(t)
  }, [inCall, view?.ended, load])

  // join enters the call by the meeting's Way: the server starts it or
  // hands the one going on, with no frame encryption (meetings.go).
  const join = async (video: boolean) => {
    if (!view) return
    const live = await import('../talk/call/live')
    if (!watching) {
      watching = true
      live.subscribe(() => setInCall(!!live.getLive()))
    }
    await live.enterBy(0, video, {
      title: view.title, direct: false, mini: false, noAnswer: 0, layer: () => {},
      join: async () => ({ j: await api<Joining>('POST', `${base}/call`, { video }, { headers: headers() }), key: null }),
      leave: (c: Call, keepalive: boolean) => {
        void fetch(`/api/v1${base}/calls/${c.id}/leave`, {
          method: 'POST', credentials: 'same-origin', keepalive, headers: { 'X-CSRF-Token': csrfToken(), ...headers() },
        }).then(() => load(), () => {})
      },
    })
  }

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
        ) : (
          <JoinAs view={view} join={join} />
        )}
        {view.organising && !view.ended && <Organiser base={base} view={view} onChange={setView} />}
      </div>
      {inCall && <Suspense fallback={null}><LiveView full /></Suspense>}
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
function JoinAs({ view, join }: { view: View; join: (video: boolean) => Promise<void> }) {
  const n = view.call?.people.length ?? 0
  return (
    <div className="meet-form">
      <p className="meet-muted">Joining as {view.me}</p>
      {n > 0 && <p className="meet-in" role="status">{n === 1 ? '1 person is in the call' : `${n} people are in the call`}</p>}
      <Button kind="primary" icon="video" onClick={() => void join(true)}>Join with video</Button>
      <Button icon="phone" onClick={() => void join(false)}>Join with audio only</Button>
    </div>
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
  return (
    <section className="meet-organiser" aria-label="Organiser">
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
