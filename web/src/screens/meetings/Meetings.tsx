// Meetings: what is coming, and what was, whichever service holds it, for
// the person's own meetings and those they were invited to
// (internal/meetings). Two lists of one shape: when on the left, what in
// the middle, the one thing to do on the right. A meeting's name opens
// everything Hearth knows of it.
//
// Routes: /meetings (coming up), /meetings/<key>, /meetings/interviews
// (screens/interviews), /meetings/past and /meetings/past/<key>: a past
// meeting opens beside the list where there is room for both, and in its
// place where there is not.
import { Suspense, useEffect, useMemo, useState } from 'react'
import { currentBoot } from '../../lib/boot'
import { useData } from '../../lib/data'
import { Link, match, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { lazyScreen, type ScreenProps } from '../../shell/modules'
import { Icon } from '../../ui/icons'
import { AppFrame } from '../../ui/layout'
import { useWords } from '../../ui/find'
import { useSteps } from '../../ui/pager'
import { Badge, Button, Empty, IconButton, Loading, Page } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { addDays, dayOf, format, time, wallAt } from '../calendar/tz'
import { ASK } from '../shared/MeetingLink'
import { JoinButton } from './JoinButton'
import { MeetingDetail } from './MeetingDetail'
import { RemoveMeeting } from './RemoveMeeting'
import { StartMeeting } from './StartMeeting'
import { dayName, lengthText, mapi, serviceName, zoneOf, type Meeting } from './mapi'
import './meetings.css'

export default function Meetings({ path }: ScreenProps) {
  const wide = useWide()
  // /meetings/interviews, /meetings/interviews/<id> and
  // /meetings/interviews/season/<id>, each with its tabs: interview days and
  // seasons, each its own chunk.
  const [interview, tab = '', part = ''] = path.startsWith('/meetings/interviews/') ? path.split('/').slice(3) : []
  if (interview === 'season') return <AppFrame className="mtg"><Suspense fallback={<Loading />}><InterviewSeason key={tab} id={Number(tab)} tab={part} /></Suspense></AppFrame>
  if (interview) return <AppFrame className="iv"><Suspense fallback={<Loading />}><InterviewDay key={interview} id={Number(interview)} tab={tab} /></Suspense></AppFrame>
  if (match('/meetings/interviews', path)) return <AppFrame className="mtg mtg-lists"><Interviews /></AppFrame>
  const past = path === '/meetings/past' || path.startsWith('/meetings/past/')
  const key = match(past ? '/meetings/past/:key' : '/meetings/:key', path)?.key
  const alone = !!key && !(past && wide)
  return (
    <AppFrame className={alone ? 'mtg' : 'mtg mtg-lists'}>
      {alone ? <MeetingDetail key={key} id={key} /> : past ? <Past key="past" open={key} wide={wide} /> : <Coming key="coming" />}
    </AppFrame>
  )
}

const InterviewDays = lazyScreen(() => import('../interviews/Days'))
const InterviewDay = lazyScreen(() => import('../interviews/DayPage'))
const InterviewSeason = lazyScreen(() => import('../interviews/SeasonPage'))

function Interviews() {
  const [adding, setAdding] = useState<'day' | 'season' | null>(null)
  return (
    <Page title="Meetings" action={<><Button onClick={() => setAdding('season')}>New season</Button><Button kind="primary" icon="plus" onClick={() => setAdding('day')}>New interview day</Button></>}>
      <Tabs at="interviews" />
      <Suspense fallback={<Loading />}><InterviewDays adding={adding} onAdded={() => setAdding(null)} /></Suspense>
    </Page>
  )
}

// WIDE is room for the list of past meetings and one of them beside it.
const WIDE = '(min-width: 1100px)'

function useWide() {
  const [wide, setWide] = useState(() => matchMedia(WIDE).matches)
  useEffect(() => {
    const m = matchMedia(WIDE)
    const changed = () => setWide(m.matches)
    m.addEventListener('change', changed)
    return () => m.removeEventListener('change', changed)
  }, [])
  return wide
}

const TABS = [['coming', '/meetings', 'Coming up'], ['past', '/meetings/past', 'Past'], ['interviews', '/meetings/interviews', 'Interviews']] as const

function Tabs({ at }: { at: (typeof TABS)[number][0] }) {
  // Guests are invited to meetings and hold no interviews.
  const tabs = currentBoot()?.user?.kind === 'guest' ? TABS.slice(0, 2) : TABS
  return (
    <nav className="tabs" aria-label="Meetings">
      {tabs.map(([id, href, name]) => <Link key={id} href={href} className={at === id ? 'active' : undefined} aria-current={at === id ? 'page' : undefined}>{name}</Link>)}
    </nav>
  )
}

type Group = { name: string; items: Meeting[] }

// grouped puts a list, already in order, under headings.
function grouped(list: Meeting[], name: (m: Meeting) => string): Group[] {
  const out: Group[] = []
  for (const m of list) {
    const n = name(m)
    if (out.at(-1)?.name !== n) out.push({ name: n, items: [] })
    out.at(-1)!.items.push(m)
  }
  return out
}

function Coming() {
  const { data, error, reload } = useData(mapi.coming, [], 'meetings:coming')
  useUsable(!!data || !!error)
  const [starting, setStarting] = useState(false)
  const [removing, setRemoving] = useState<Meeting | null>(null)
  // Coming back to the tab, or a minute gone: what is on now changes by
  // itself, and a link that ended must not wait there to be pressed. A
  // meeting still being prepared is asked about sooner.
  const preparing = !!data?.meetings.some((m) => m.state === 'preparing')
  useEffect(() => {
    const seen = () => { if (document.visibilityState === 'visible') void reload() }
    const t = setInterval(seen, preparing ? ASK : 60_000)
    document.addEventListener('visibilitychange', seen)
    return () => { clearInterval(t); document.removeEventListener('visibilitychange', seen) }
  }, [reload, preparing])
  const zone = zoneOf(data?.zone)
  const groups = useMemo(() => {
    const day = (t: number) => dayOf(wallAt(t, zone))
    const today = day(Date.now()), tomorrow = addDays(today, 1)
    return grouped(data?.meetings ?? [], (m) => (m.now ? 'Now' : dayName(day(Date.parse(m.start)), today, tomorrow)))
  }, [data, zone])
  return (
    <Page title="Meetings" action={<Button kind="primary" icon="video" onClick={() => setStarting(true)}>Meet now</Button>}>
      <Tabs at="coming" />
      {error ? <NotNow error={error} retry={reload} /> : !data ? <Loading /> : !groups.length ? <Empty icon="video" text="No coming meetings" /> : groups.map((g, i) => (
        <section key={g.name} className="mtg-group" aria-label={g.name}>
          <h2>{g.name}</h2>
          <ul className="card" data-surface="card">
            {g.items.map((m, j) => (
              <li key={m.key} className="mtg-row">
                <span className="mtg-when">
                  <b>{time(Date.parse(m.start), zone)}</b>
                  <span>{lengthText(m)}</span>
                </span>
                <What m={m} />
                <JoinButton m={m} primary={m.now || (i === 0 && j === 0)} />
                <Bin m={m} onClick={() => setRemoving(m)} />
              </li>
            ))}
          </ul>
        </section>
      ))}
      <RemoveMeeting m={removing} onClose={() => setRemoving(null)} onDone={() => { setRemoving(null); void reload() }} />
      {starting && <StartMeeting onClose={() => setStarting(false)} onStarted={() => { setStarting(false); void reload() }} />}
    </Page>
  )
}

// Bin is a line's Delete: the dialog says what that can mean here.
function Bin({ m, onClick }: { m: Meeting; onClick: () => void }) {
  return <IconButton icon="trash" label={`Delete ${m.title}`} aria-haspopup="dialog" onClick={onClick} />
}

// What is a meeting's name, the way to all about it, and under it who
// holds it and whose it is. shown: it is the one open beside the list.
function What({ m, more, past, shown, wide }: { m: Meeting; more?: string[]; past?: boolean; shown?: boolean; wide?: boolean }) {
  const line = [...(more ?? []), serviceName(m), m.organising ? '' : m.organiser].filter(Boolean)
  return (
    <span className="mtg-what">
      <Link className="mtg-title" href={`/meetings/${past ? `past/${m.key}${location.search}` : m.key}`} keepScroll={wide} aria-current={shown || undefined}>{m.title}</Link>
      <span className="mtg-line">
        <span>{line.join(' · ')}</span>
        {m.repeats && <Icon name="repeat" size={16} label="Repeats" />}
      </span>
    </span>
  )
}

function Past({ open, wide }: { open?: string; wide: boolean }) {
  const { words: q, find } = useWords('Find a past meeting')
  const { rows, data, page, error, reload, pager } = useSteps(`meetings:past:${q}`, async (after) => {
    const list = await mapi.past(q, after)
    return { ...list, rows: list.meetings }
  })
  useUsable(!!data || !!error)
  const [removing, setRemoving] = useState<Meeting | null>(null)
  // One is gone: the one opened beside the list closes when it was that.
  const gone = (key: string) => {
    setRemoving(null)
    if (key === open) navigate(`/meetings/past${location.search}`, true, true)
    void reload()
  }
  const zone = zoneOf(data?.zone)
  const months = useMemo(
    () => grouped(rows ?? [], (m) => format(Date.parse(m.start), zone, { month: 'long', year: 'numeric' })), [rows, zone])
  // The newest stands open until one is chosen.
  const shown = wide ? open ?? rows?.[0]?.key : undefined
  const list = (
    <>
      {(!!rows?.length || !!q || page > 1) && find}
      {error ? <NotNow error={error} retry={reload} /> : !data ? <Loading /> : !months.length ? <Empty icon={q ? 'search' : 'video'} text={q ? 'No meeting found' : 'No past meetings'} /> : months.map((g) => (
        <section key={g.name} className="mtg-group" aria-label={g.name}>
          <h2>{g.name}</h2>
          <ul className="card" data-surface="card">
            {g.items.map((m) => (
              <li key={m.key} className="mtg-row mtg-was">
                <span className="mtg-when">
                  <b>{format(Date.parse(m.start), zone, { weekday: 'short', day: 'numeric' })}</b>
                  <span>{time(Date.parse(m.start), zone)}</span>
                </span>
                <What m={m} past wide={wide} shown={m.key === shown} more={[m.people ? `${m.people} ${m.service === 'talk' ? 'came' : 'joined'}` : '']} />
                {!!m.recordings && <Badge><Icon name="film" size={16} />{m.recordings > 1 ? `${m.recordings} recordings` : 'Recording'}</Badge>}
                <Bin m={m} onClick={() => setRemoving(m)} />
              </li>
            ))}
          </ul>
        </section>
      ))}
      {pager}
    </>
  )
  return (
    <Page title="Meetings">
      <Tabs at="past" />
      {/* One shape with and without a meeting beside the list: the find field
          keeps the focus while a search finds nothing. */}
      <div className={shown && 'mtg-split'}>
        <div>{list}</div>
        {shown && <MeetingDetail key={shown} id={shown} pane onDeleted={() => gone(shown)} />}
      </div>
      <RemoveMeeting m={removing} onClose={() => setRemoving(null)} onDone={() => gone(removing!.key)} />
    </Page>
  )
}
