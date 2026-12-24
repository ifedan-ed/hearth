// A person's own page on an interview day (/interview/<token>; docs/
// interviews-plan.md): an applicant's or an interviewer's part of the
// timetable, in their own time zone, and the way into each call at its
// time. Their link is who they are: no account and no name to type. After
// one press (I am here, or Join) the page leads them: into each call as it
// opens, out of it when it is over, and on to the next. It asks again now and
// then, so a changed timetable is there by itself.
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { api, ApiError, csrfToken, type Schemas } from '../../api/client'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { usePhone } from '../../lib/media'
import { Avatar, Badge, Button, ErrorText, Loading, useAction } from '../../ui/ui'
import { browserZone, format, offsetAt } from '../calendar/tz'
import type { Capture } from '../meet/capture'
import { resumable, type Resume } from '../talk/call/resume'
import { Brand } from '../Brand'
import { keyOf, standing, zoneName, type MyItem, type MyPage } from './iapi'
import { bareName } from './names'
import { RoundTools } from './RoundTools'
import { AskOrganiser, Words } from './Words'
import '../meet/meet.css'
import './interviews.css'

type Joining = Schemas['TalkJoining']

const LiveView = lazy(() => import('../talk/call/LiveView'))
const Ready = lazy(() => import('../meet/Ready'))
const Sheet = lazy(() => import('./Sheet'))

// POLL: how often the page asks for the timetable again; LIVE while the day
// is held, when somebody may be moved, or written to.
const POLL = 20_000
const LIVE = 5_000

export default function MyDay({ token }: { token: string }) {
  const base = `/interview/${encodeURIComponent(token)}`
  const [day, setDay] = useState<MyPage | null>(null)
  const [error, setError] = useState<unknown>(null)
  useUsable(!!day || !!error)
  // ahead is how much the server's clock is before this one: its time
  // decides when a call opens.
  const [ahead, setAhead] = useState(0)
  const live = !!day?.items.length && Math.abs(Date.parse(day.now) - Date.parse(day.items[0].start)) < 86_400_000
    && Date.parse(day.now) > Date.parse(day.items[0].start) - 3_600_000 && Date.parse(day.now) < Date.parse(day.items.at(-1)!.end)
  const [, tick] = useState(0)
  const load = useCallback(() => api<MyPage>('GET', base).then((d) => {
    setDay(d)
    setAhead(Date.parse(d.now) - Date.now())
    setError(null)
  }, setError), [base])
  useEffect(() => {
    void load()
    const seen = () => { if (document.visibilityState === 'visible') void load() }
    const poll = setInterval(seen, live ? LIVE : POLL)
    const second = setInterval(() => tick((n) => n + 1), 1000)
    document.addEventListener('visibilitychange', seen)
    return () => { clearInterval(poll); clearInterval(second); document.removeEventListener('visibilitychange', seen) }
  }, [load, live])
  useEffect(() => { document.title = day ? `${day.title} - Hearth Suite` : 'Hearth Suite' }, [day?.title])

  const [inCall, setInCall] = useState(false)
  const call = useCall(base, setInCall, load)
  const ready = useRef<Capture | null>(null)
  const [under, setUnder] = useState<HTMLElement | null>(null)
  const [camera, setCamera] = useState(false)
  const [checking, setChecking] = useState(false)

  // sheet is the item whose score sheet is open on the page; beside a call it
  // stands from the start where there is room.
  const phone = usePhone()
  const [sheet, setSheet] = useState<Pick<MyItem, 'applicant' | 'with'> | null>(null)
  const [beside, setBeside] = useState(!phone)

  const zone = useMemo(browserZone, [])
  const now = Date.now() + ahead
  const items = day?.items ?? []
  // A reload during a call comes back into it.
  const back = useRef(false)
  useEffect(() => {
    if (!day || back.current) return
    back.current = true
    for (const it of day.items) {
      const r = resumable(call.way(it))
      if (r && standing(it, Date.now() + ahead) === 'open') return void call.join(it, null, r)
    }
  }, [day])

  const open = items.filter((it) => it.opens && standing(it, now) === 'open')
  // The latest call to begin is where they belong now.
  const current = open.at(-1)
  // What is on without a call: a break, or everything where the server has
  // no video calls.
  const held = current ?? items.filter((it) => !it.opens && standing(it, now) === 'open').at(-1)
  const next = items.find((it) => Date.parse(it.start) > now && it !== current)
  // Led: out of a call that is over or that something later has taken the
  // place of, then into the one that is on, unless they left it themselves.
  const here = !!day?.here
  useEffect(() => {
    if (call.on && call.on !== (current && keyOf(current)) && (here || !open.some((it) => keyOf(it) === call.on))) call.move()
    else if (here && current && !inCall && !call.joining && call.left !== keyOf(current)) void call.join(current, ready.current)
  })
  const arrive = () => api<MyPage>('POST', `${base}/here`).then(setDay)
  const arriving = useAction(arrive)

  if (error && !day) {
    const gone = error instanceof ApiError && [404, 410, 422].includes(error.status)
    return <Frame><div className="meet-card iv-gone"><h1>{gone ? 'This link opens nothing' : 'The page could not be opened'}</h1>{gone ? <p className="meet-muted">Ask the organiser for a new one.</p> : <ErrorText error={error} />}</div></Frame>
  }
  if (!day) return <Frame><Loading /></Frame>
  const shown = held ?? next
  const video = items.some((it) => it.opens && standing(it, now) !== 'past')
  const preparing = !inCall && video && (checking || !!current || (!!next?.opens && standing(next, now) === 'soon'))
  // Whom the interviewer in a call is talking to.
  const scoring = day.interviewer && current?.applicant && call.on === keyOf(current) ? current : undefined
  const other = offsetAt(now, zone) !== offsetAt(now, day.zone)
  const time = (t: string) => format(Date.parse(t), zone, { hour: 'numeric', minute: '2-digit' })
  const date = (t: string) => format(Date.parse(t), zone, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' })
  return (
    <Frame>
      <div className="iv-hello">
        <h1>{day.name}</h1>
        <p>{day.title}, organised by {day.organiser}</p>
        {items.length > 0 && <p className="meet-muted">{date(items[0].start)}{other && ` · ${zoneName(zone)} time`}</p>}
      </div>
      {day.out || !items.length ? <p className="iv-hello">{day.out ? 'You are no longer on this interview day.' : 'Your timetable is not ready yet.'}</p> : (
        <>
          <section className="card iv-next" data-surface="card" aria-label="Next">
            {shown ? (
              <div className="iv-next-head">
                <Avatar name={bareName(shown.with[0] ?? shown.title)} size={48} />
                <div><span className="muted">{held ? 'Now' : 'Next'}, {time(shown.start)}</span><h2>{shown.with.join(' and ') || shown.title}</h2></div>
                {!held && <Badge tone="accent">{until(Date.parse(shown.start) - now)}</Badge>}
              </div>
            ) : <h2 className="iv-over">Your day is over</h2>}
            {preparing && (
              <Suspense fallback={<div className="meet-preview" />}>
                <Ready key={String(call.been)} name={bareName(day.name)} quiet={call.been} hold={ready} under={under} onCamera={setCamera} />
              </Suspense>
            )}
            {current && (
              <div className="meet-form">
                <ErrorText error={call.error} />
                <Button kind="primary" icon={camera ? 'video' : 'phone'} busy={call.joining} onClick={() => void call.join(current, ready.current).then(() => (here ? undefined : arrive()))}>Join</Button>
              </div>
            )}
            {!held && shown?.opens && <p className="iv-by" role="status">{here ? 'Opens by itself at' : 'Opens at'} {time(shown.opens)}</p>}
            {!current && !here && preparing && <div className="meet-form"><ErrorText error={arriving.error} /><Button kind="primary" icon="check" busy={arriving.busy} onClick={() => void arriving.run()}>I am here</Button></div>}
            {video && !preparing && !inCall && <div className="meet-form"><Button icon="video" onClick={() => setChecking(true)}>Check camera and microphone</Button></div>}
            {preparing && <div ref={setUnder} className="meet-form" />}
          </section>
          <section aria-label="Your day">
            <div className="iv-head"><h2>Your day</h2><AskOrganiser base={base} /></div>
            <ol className="card iv-list" data-surface="card">
              {items.map((it) => {
                const past = standing(it, now) === 'past'
                return (
                  <li key={it.id} className={it === shown ? 'iv-on' : past ? 'iv-past' : undefined}>
                    <span className="iv-time">{time(it.start)}</span>
                    <span className="iv-what"><b>{it.with.join(' and ') || it.title}</b><span>{[it.room, `until ${time(it.end)}`].filter(Boolean).join(' · ')}</span></span>
                    {!!it.applicant && <Button kind="ghost" icon={it.sent ? 'check' : 'forms'} aria-label={`Scores for ${it.with[0]}${it.sent ? ', sent' : ''}`} onClick={() => setSheet(it)}>Scores</Button>}
                    {past ? !it.applicant && <Icon name="check" label="Over" /> : it === shown && <Badge tone="accent">{held ? 'Now' : 'Next'}</Badge>}
                  </li>
                )
              })}
              {day.sheets?.map((x) => (
                <li key={x.applicant}>
                  <span className="iv-time" />
                  <span className="iv-what"><b>{x.name}</b><span>No longer in your timetable</span></span>
                  <Button kind="ghost" icon={x.sent ? 'check' : 'forms'} aria-label={`Scores for ${x.name}${x.sent ? ', sent' : ''}`} onClick={() => setSheet({ applicant: x.applicant, with: [x.name] })}>Scores</Button>
                </li>
              ))}
            </ol>
          </section>
        </>
      )}
      <Words words={day.words} time={time} />
      {inCall && (
        <Suspense fallback={null}>
          <LiveView full aside={scoring && beside && <Sheet key={scoring.applicant} base={base} item={scoring} call onClose={() => setBeside(false)} />} tools={day.interviewer && current?.room && call.on === keyOf(current)
            ? <RoundTools item={current} next={next} left={Date.parse(current.end) - now} time={time} ask={(what) => api<MyPage>('POST', `${base}/items/${current.id}/${what}`).then(setDay)}
              scores={{ open: beside, press: () => setBeside(!beside) }} /> : undefined} />
        </Suspense>
      )}
      {sheet && !inCall && <Suspense fallback={null}><Sheet key={sheet.applicant} base={base} item={sheet} onClose={() => { setSheet(null); void load() }} /></Suspense>}
    </Frame>
  )
}

function Frame({ children }: { children: ReactNode }) {
  return <div className="meet-page iv-page"><header className="meet-bar"><Brand small /></header><main className="iv-mine">{children}</main></div>
}

// until says how long it is to something: days, hours or minutes.
function until(ms: number): string {
  const min = Math.ceil(ms / 60_000)
  if (min < 60) return `In ${min} min`
  if (min < 1440) return `In ${Math.floor(min / 60)} h ${min % 60} min`
  const days = Math.floor(min / 1440)
  return days === 1 ? 'In 1 day' : `In ${days} days`
}

// useCall joins the page's calls and leaves them (talk/call/live.ts, loaded
// with the first press). on is the one going on, left the last one the
// person hung up themselves, or that ended: the page does not lead them back
// into it. been: a call was on here, so the camera does not open by itself
// after it; what was on in it is on in the next.
function useCall(base: string, setInCall: (on: boolean) => void, ended: () => void) {
  const [joining, setJoining] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [been, setBeen] = useState(false)
  const [on, setOn] = useState('')
  const [left, setLeft] = useState('')
  const stop = useRef<(() => void) | null>(null)
  const busy = useRef(false)
  const kept = useRef<{ mic: boolean; camera: boolean } | null>(null)
  const now = useRef({ id: '', moving: false, quiet: false, ended })
  now.current.ended = ended
  useEffect(() => () => stop.current?.(), [])
  const way = (it: MyItem) => `interview:${base}/${it.id}`
  const watch = (live: typeof import('../talk/call/live')) => {
    stop.current ??= live.subscribe(() => {
      const l = live.getLive()
      setInCall(!!l)
      // What a person has off only to listen says nothing of the next call.
      if (l?.phase === 'in' && !now.current.quiet) kept.current = { mic: l.mic, camera: l.camera }
      if (l) return setBeen(true)
      const was = now.current
      if (!was.id) return
      if (!was.moving) setLeft(was.id)
      now.current = { ...was, id: '', moving: false }
      setOn('')
      was.ended()
    })
  }
  const move = () => {
    if (now.current.moving) return
    now.current.moving = true
    void import('../talk/call/live').then((live) => live.hangUp())
  }
  const join = async (it: MyItem, ready: Capture | null, restore?: Resume) => {
    // Pressed and led there at once: one join.
    if (busy.current) return
    busy.current = true
    const at = `${base}/items/${it.id}`
    const attempt = crypto.randomUUID()
    const camera = it.quiet ? !!restore?.camera : restore?.video ?? kept.current?.camera ?? !!ready?.get().camera.on
    const ticket = () => api<Joining>('POST', `${at}/call`, { video: camera }, { headers: { 'X-Talk-Attempt': attempt } })
    const leave = (id: number, page: boolean, cancel: boolean) => fetch(`/api/v1${at}/calls/${id}/leave`, {
      method: 'POST', credentials: 'same-origin', keepalive: page,
      headers: { 'X-CSRF-Token': csrfToken(), 'X-Talk-Attempt': attempt, 'X-Talk-Cancel': String(cancel) },
    }).then(() => {}, () => {})
    setJoining(true)
    setError(null)
    try {
      let given: Joining | null = await ticket()
      const live = await import('../talk/call/live')
      watch(live)
      now.current = { ...now.current, id: keyOf(it), moving: false, quiet: !!it.quiet }
      setOn(keyOf(it))
      let start = kept.current && !ready?.get().camera.on ? { ...kept.current, tracks: [] } : ready?.take()
      if (it.quiet) {
        // Listening first: what they got ready is for the next call.
        if (start) kept.current = { mic: start.mic, camera: start.camera }
        start?.tracks.forEach((t) => t.stop())
        start = { mic: false, camera: false, tracks: [] }
      }
      await live.enterBy(0, camera, {
        title: it.room ? `${it.title}, ${it.room}` : it.title, direct: false, mini: false, noAnswer: 0, layer: () => {}, resume: way(it), restore,
        start: restore ? undefined : start,
        // The first join has its ticket; a later one (back after a lost
        // connection) asks again.
        join: async () => {
          const j = given ?? await ticket()
          given = null
          return { j, key: null }
        },
        // A common session can be split into rooms by its organiser; this
        // page goes where it is put.
        breakouts: it.room ? undefined : { base: (c) => `${at}/calls/${c.id}`, headers: () => ({}) },
        leave: (c, page) => leave(c.id, page, live.getLive()?.phase !== 'in'),
      })
    } catch (e) {
      // Not led there again and again: Join is offered with the reason.
      setLeft(keyOf(it))
      setError(e)
    } finally {
      busy.current = false
      setJoining(false)
    }
  }
  return { join, move, way, joining, error, been, on, left }
}
