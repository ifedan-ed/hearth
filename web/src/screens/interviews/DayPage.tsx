// One interview day as its organiser sets it up: its times, rooms and
// people on the left, the timetable on the right; on a phone the three are
// rows that open, and the timetable shows a room at a time. Every change
// answers with the whole day, which is then what is shown.
import { Suspense, useEffect, useRef, useState, type ReactNode } from 'react'
import { ApiError } from '../../api/client'
import { useData } from '../../lib/data'
import { usePhone } from '../../lib/media'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { lazyScreen } from '../../shell/modules'
import { NoAccess } from '../../shell/noaccess'
import { BackButton } from '../../ui/BackButton'
import { Icon, type IconName } from '../../ui/icons'
import { ask, Avatar, Badge, Button, Dialog, ErrorText, Field, IconButton, Loading, Page, toast, useAction } from '../../ui/ui'
import { allZones, browserZone, format, formatDay } from '../calendar/tz'
import { counted } from './Days'
import { AddApplicants, ApplicantEditor, EventEditor, PlacePicker, RoomEditor, kept } from './editors'
import { bareName } from './names'
import { clock, iapi, itemOf, linesOf, minutesOf, settingsOf, wall, zoneName, type Day, type Event, type Line, type Person, type Place, type Room } from './iapi'
import './interviews.css'

// Open is which editor stands over the page.
export type Open =
  | { what: 'applicant'; id: number } | { what: 'add' } | { what: 'room'; id: number } | { what: 'event'; id: number }
  | { what: 'place'; room: number; round: number } | { what: 'times' | 'rooms' | 'applicants' } | null

// Edit is what every part of the page is given: the day, a way to change
// it (whose failure is error), a way to show the day an editor saved
// itself, and a way to open an editor.
export type Edit = { day: Day; change: (f: () => Promise<Day>, said?: string) => Promise<boolean>; error: unknown; set: (d: Day) => void; open: (o: Open) => void }

const Today = lazyScreen(() => import('./Today'))
const Scores = lazyScreen(() => import('./Scores'))

// tab: '' for setting the day up, 'today' for the day while it is held,
// 'scores' for its scores.
export default function DayPage({ id, tab }: { id: number; tab: string }) {
  const { data, error, setData } = useData(() => iapi.get(id), [id])
  useUsable(!!data || !!error)
  if (error) return <NoAccess what="interview" error={error} />
  if (!data) return <Page title="Interview day" back={<Back />}><Loading /></Page>
  return <Shown day={data} setDay={setData} tab={tab} />
}

const Back = ({ season }: { season?: number }) => <BackButton parent={`/meetings/interviews${season ? `/season/${season}/days` : ''}`} />

const peopleOf = (d: Day) => [...d.rooms.flatMap((r) => r.people), ...d.applicants.filter((a) => !a.out)]

const TABS = [['', 'Set up'], ['today', 'On the day'], ['scores', 'Scores']] as const

function Shown({ day, setDay, tab }: { day: Day; setDay: (d: Day) => void; tab: string }) {
  const phone = usePhone()
  const [open, setOpen] = useState<Open>(null)
  const act = useAction(async (f: () => Promise<Day>, said?: string) => {
    setDay(await f())
    if (said) toast(said)
  })
  const edit: Edit = {
    day, error: act.error, set: setDay, open: (o) => { act.setError(null); setOpen(o) },
    change: async (f, said) => {
      let ok = false
      await act.run(async () => {
        const d = await f()
        ok = true
        return d
      }, said)
      return ok
    },
  }
  const waiting = peopleOf(day).filter((p) => p.email && (!p.sentAt || p.undelivered)).length
  const send = () => act.run(async () => {
    const r = await iapi.send(day.id)
    toast(sentText(r))
    return r.day
  })
  const workOut = async () => {
    if (peopleOf(day).some((p) => p.sentAt) && !(await ask('Work out the timetable again? People who have their link see the new times at once.', 'Work out', false))) return
    await edit.change(() => iapi.workOut(day.id))
  }
  const ready = day.rooms.length > 0 && day.applicants.some((a) => !a.out)
  const clash = day.places.some((p) => p.clash)
  const remove = async () => {
    if (!(await ask(`Delete “${day.title}” with its people and timetable? Their links stop working.`, 'Delete'))) return
    await act.run(async () => {
      await iapi.remove(day.id)
      toast('Deleted')
      navigate(day.season ? `/meetings/interviews/season/${day.season}/days` : '/meetings/interviews', true)
      return day
    })
  }
  const timetable = (
    <section className="iv-table" aria-label="Timetable">
      <Head name="Timetable">
        {day.places.length > 0 && <Badge tone={clash ? 'warn' : 'ok'}>{clash ? 'Clashes' : 'No clashes'}</Badge>}
        {day.places.length > 0 && !phone && <IconButton icon="print" label="Print" onClick={() => print()} />}
        {ready && <Button icon="refresh" kind={day.places.length ? 'secondary' : 'primary'} busy={act.busy} onClick={() => void workOut()}>{day.places.length ? 'Work out again' : 'Work out timetable'}</Button>}
      </Head>
      {phone ? <RoomTable {...edit} /> : <Grid {...edit} />}
    </section>
  )
  return (
    <Page title={day.title} back={<Back season={day.season} />}
      action={!tab && day.mail && day.places.length > 0 && waiting > 0 && <Button kind="primary" icon="send" busy={act.busy} disabled={clash} onClick={() => void send()}>{`Send ${counted(waiting, 'link')}`}</Button>}>
      <p className="iv-sub">{formatDay(day.day, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' })} · {zoneName(day.zone)} time</p>
      <nav className="tabs" aria-label="Interview day">
        {TABS.map(([to, name]) => <Link key={to} href={`/meetings/interviews/${day.id}${to && `/${to}`}`} className={tab === to ? 'active' : undefined} aria-current={tab === to ? 'page' : undefined}>{name}</Link>)}
      </nav>
      {!open && <ErrorText error={act.error} />}
      {day.changes.length > 0 && (
        <section className="iv-changes" aria-label="Changes">
          <Head name="Changed by applicants"><Button busy={act.busy} onClick={() => void edit.change(() => iapi.seenChanges(day.id))}>Seen</Button></Head>
          <ul className="card iv-list" data-surface="card">
            {day.changes.map((c, i) => <li key={i}><Icon name={c.came ? 'plus' : 'x'} size={18} /><span className="iv-what"><b>{c.name}</b><span>{c.came ? 'Chose this day' : 'No longer on this day'}, {format(Date.parse(c.at), browserZone(), { day: 'numeric', month: 'short', hour: 'numeric', minute: '2-digit' })}</span></span></li>)}
          </ul>
        </section>
      )}
      {tab === 'today' ? <Suspense fallback={<Loading />}><Today {...edit} /></Suspense>
        : tab === 'scores' ? <Suspense fallback={<Loading />}><Scores day={day} /></Suspense> : phone ? (
        <div className="iv-col">
          <ul className="card iv-list" data-surface="card">
            <Way icon="clock" name="Times" line={`From ${clock(day.starts)} · ${day.length} min each · ${day.gap} min between`} onClick={() => setOpen({ what: 'times' })} />
            <Way icon="video" name="Rooms" line={`${counted(day.rooms.length, 'room')} · ${counted(day.rooms.reduce((n, r) => n + r.people.length, 0), 'interviewer')}`} onClick={() => setOpen({ what: 'rooms' })} />
            <Way icon="people" name="Applicants" line={counted(day.applicants.length, 'applicant')} onClick={() => setOpen({ what: 'applicants' })} />
          </ul>
          {timetable}
        </div>
      ) : (
        <div className="iv-set">
          <div className="iv-col iv-side">
            <section aria-label="Times"><Head name="Times" /><div className="card" data-surface="card"><Times {...edit} /></div></section>
            <section aria-label="Rooms"><Rooms {...edit} /></section>
            <section aria-label="Applicants"><Applicants {...edit} /></section>
          </div>
          {timetable}
        </div>
      )}
      {!tab && (
        <div className="iv-foot">
          {day.season && <Button kind="ghost" onClick={() => void edit.change(() => iapi.putInSeason(day.id, 0), 'A day by itself now')}>Take out of the season</Button>}
          <Button kind="ghost" icon="trash" onClick={() => void remove()}>Delete interview day</Button>
        </div>
      )}
      <Editors {...edit} at={open} />
    </Page>
  )
}

// sentText says what sending came to, and whose link has to go another way.
export function sentText(r: { sent: number; limited: string[]; noAddress: string[] }): string {
  const list = (names: string[]) => new Intl.ListFormat(undefined, { type: 'conjunction' }).format(names.length > 3 ? [...names.slice(0, 2), `${names.length - 2} more`] : names)
  return [
    r.sent > 0 && `${counted(r.sent, 'link')} sent`,
    r.limited.length > 0 && `Not to ${list(r.limited)}: too many mails to that address today`,
    r.noAddress.length > 0 && `No address for ${list(r.noAddress)}`,
  ].filter(Boolean).join('. ')
}

function Editors({ at, ...edit }: Edit & { at: Open }) {
  const { day, open } = edit
  const close = () => open(null)
  switch (at?.what) {
    case 'add': return <AddApplicants most={100} add={(people) => kept(edit, () => iapi.addApplicants(day.id, people))} close={close} />
    case 'applicant': {
      const a = day.applicants.find((x) => x.id === at.id)
      return a ? <ApplicantEditor key={a.id} {...edit} one={a} /> : null
    }
    case 'room': return <RoomEditor key={at.id} {...edit} room={day.rooms.find((r) => r.id === at.id)} />
    case 'event': return <EventEditor key={at.id} {...edit} event={day.events.find((e) => e.id === at.id)} />
    case 'place': return <PlacePicker {...edit} room={at.room} round={at.round} />
    case 'times': return <Dialog open title="Times" page="back" onClose={close}><Times {...edit} /></Dialog>
    case 'rooms': return <Dialog open title="Rooms" page="back" onClose={close}><Rooms {...edit} bare /></Dialog>
    case 'applicants': return <Dialog open title="Applicants" page="back" onClose={close}><Applicants {...edit} bare /></Dialog>
  }
  return null
}

export function Head({ name, count, children }: { name: string; count?: number; children?: ReactNode }) {
  return <div className="iv-head"><h2>{name}{!!count && <span className="muted"> {count}</span>}</h2>{children}</div>
}

function Way({ icon, name, line, onClick }: { icon: IconName; name: string; line: string; onClick: () => void }) {
  return <li className="iv-press"><span className="iv-tile"><Icon name={icon} /></span><button type="button" className="iv-what" onClick={onClick}><b>{name}</b><span>{line}</span></button><Icon name="chevron" /></li>
}

// Times are the day's date and lengths, saved as each field is left, and
// what everybody does together.
function Times({ day, change, open, error }: Edit) {
  const [form, setForm] = useState(() => ({ title: day.title, day: day.day, zone: day.zone, starts: wall(day.starts), length: String(day.length), gap: String(day.gap), each: day.each ? String(day.each) : '' }))
  const set = (p: Partial<typeof form>) => setForm({ ...form, ...p })
  const [wrong, setWrong] = useState('')
  const now = useRef({ form, day, change })
  now.current = { form, day, change }
  const save = () => {
    const { form, day, change } = now.current
    const next = { ...settingsOf(day), title: form.title.trim(), day: form.day, zone: form.zone, starts: minutesOf(form.starts), length: Number(form.length), gap: Number(form.gap), each: Number(form.each) }
    const off = (n: number, from: number, to: number) => !Number.isInteger(n) || n < from || n > to
    const wrong = off(next.length, 5, 240) ? 'An interview takes 5 to 240 minutes' : off(next.gap, 0, 120) ? 'Between interviews: 0 to 120 minutes'
      : form.each && off(next.each, 1, 30) ? 'Interviews each: 1 to 30' : ''
    setWrong(wrong)
    const whole = !wrong && next.title && next.day && Number.isInteger(next.starts) && form.gap !== ''
    if (!whole || JSON.stringify(next) === JSON.stringify(settingsOf(day))) return
    void change(() => iapi.save(day.id, next))
  }
  // Leaving the panel leaves its field too.
  useEffect(() => () => save(), [])
  return (
    <div className="stack iv-times" onBlur={save}>
      <Field label="Name" value={form.title} required maxLength={200} onChange={(e) => set({ title: e.target.value })} />
      <div className="iv-pair">
        <Field label="Date" type="date" value={form.day} required onChange={(e) => set({ day: e.target.value })} />
        <Field label="First interview" type="time" step={300} value={form.starts} required onChange={(e) => set({ starts: e.target.value })} />
      </div>
      <div className="iv-pair">
        <Field label="Interview (minutes)" type="number" inputMode="numeric" min={5} max={240} value={form.length} required onChange={(e) => set({ length: e.target.value })} />
        <Field label="Between (minutes)" type="number" inputMode="numeric" min={0} max={120} value={form.gap} required onChange={(e) => set({ gap: e.target.value })} />
      </div>
      <Field label="Interviews each" type="number" inputMode="numeric" min={1} max={30} placeholder="Every room" value={form.each} onChange={(e) => set({ each: e.target.value })} />
      <div className="field"><label htmlFor="iv-zone">Time zone</label>
        <select id="iv-zone" value={form.zone} onChange={(e) => set({ zone: e.target.value })}>
          {[...new Set([form.zone, ...allZones()])].map((z) => <option key={z} value={z}>{z.replaceAll('_', ' ')}</option>)}
        </select>
      </div>
      {wrong ? <p className="error-text" role="alert">{wrong}</p> : <ErrorText error={error} />}
      <div>
        <Head name="Together"><Button kind="ghost" icon="plus" onClick={() => open({ what: 'event', id: 0 })}>Add</Button></Head>
        <ul className="iv-list iv-events">
          {day.events.map((e) => (
            <li key={e.id} className="iv-press">
              <span className="iv-time">{clock(e.starts)}</span>
              <button type="button" className="iv-what" onClick={() => open({ what: 'event', id: e.id })}><b>{e.title}</b><span>{eventLine(e)}</span></button>
              <Icon name="chevron" size={18} />
            </li>
          ))}
        </ul>
      </div>
    </div>
  )
}

const WHO: Record<string, string> = { everyone: 'Everyone', applicants: 'Applicants', interviewers: 'Interviewers' }
const eventLine = (e: Event) => [WHO[e.who], `${e.length} min`, e.video && 'Video'].filter(Boolean).join(' · ')

function Rooms({ day, open, bare }: Edit & { bare?: boolean }) {
  return (
    <>
      <Head name={bare ? '' : 'Rooms'} count={bare ? 0 : day.rooms.length}><Button kind="ghost" icon="plus" onClick={() => open({ what: 'room', id: 0 })}>Add room</Button></Head>
      {day.rooms.length > 0 && (
        <ul className="card iv-list" data-surface="card">
          {day.rooms.map((r) => (
            <li key={r.id} className="iv-press">
              <Avatar name={bareName(r.people[0]?.name ?? r.name)} size={32} />
              <button type="button" className="iv-what" onClick={() => open({ what: 'room', id: r.id })}><b>{r.name}</b><span>{r.people.map((p) => p.name).join(', ') || 'Nobody yet'}</span></button>
              <RoomState r={r} />
            </li>
          ))}
        </ul>
      )}
    </>
  )
}

function Applicants({ day, open, bare }: Edit & { bare?: boolean }) {
  return (
    <>
      <Head name={bare ? '' : 'Applicants'} count={bare ? 0 : day.applicants.length}><Button kind="ghost" icon="plus" onClick={() => open({ what: 'add' })}>Add applicants</Button></Head>
      {day.applicants.length > 0 && (
        <ul className="card iv-list" data-surface="card">
          {day.applicants.map((a) => (
            <li key={a.id} className="iv-press">
              <Avatar name={a.name} size={32} />
              <button type="button" className="iv-what" onClick={() => open({ what: 'applicant', id: a.id })}><b>{a.name}</b><span>{applicantLine(day, a)}</span></button>
              <LinkState p={a} />
            </li>
          ))}
        </ul>
      )}
    </>
  )
}

function applicantLine(day: Day, a: Person): string {
  if (a.out) return 'Does not come'
  const apart = day.rooms.flatMap((r) => r.people).filter((p) => a.apart.includes(p.id)).map((p) => p.name)
  return [day.places.length > 0 && (a.has === a.wants ? counted(a.has, 'interview') : `${a.has} of ${counted(a.wants, 'interview')}`), apart.length > 0 && `not with ${apart.join(', ')}`]
    .filter(Boolean).join(' · ') || a.email || 'No address'
}

function LinkState({ p }: { p: Person }) {
  if (p.out) return null
  if (p.undelivered) return <Badge tone="warn">Not delivered</Badge>
  return p.sentAt ? <Badge tone="ok">Link sent</Badge> : null
}

// RoomState is its interviewers' in one mark.
function RoomState({ r }: { r: Room }) {
  const p = r.people.find((x) => x.undelivered) ?? r.people.find((x) => !x.sentAt) ?? r.people[0]
  return p ? <LinkState p={p} /> : null
}

const short = (r: Room) => r.people.map((p) => p.name.replace(/^(Dr\.?|Prof\.?) .*?(\S+)$/, '$1 $2')).join(', ')

// Grid is the timetable on a computer: a row for each time, a column for
// each room.
function Grid(edit: Edit) {
  const { day } = edit
  if (!day.places.length && !day.events.length) return null
  const wide = Math.max(1, day.rooms.length)
  return (
    <div className="card iv-grid" data-surface="card" tabIndex={0} role="region" aria-label="Times and rooms">
      <table>
        <thead><tr><th scope="col"><span className="muted">{zoneName(day.zone)}</span></th>{day.rooms.map((r) => <th key={r.id} scope="col"><b>{r.name}</b><span>{short(r)}</span></th>)}</tr></thead>
        <tbody>
          {linesOf(day).map((l) => (
            <tr key={'event' in l ? `e${l.event.id}` : l.round} className={'event' in l ? 'iv-all' : undefined}>
              <th scope="row">{clock(l.at)}</th>
              {'event' in l
                ? <td colSpan={wide}><div><b>{l.event.title}</b><span>{WHO[l.event.who]}</span><span className="iv-end">until {clock(l.at + l.event.length)}</span><JoinEvent {...edit} event={l.event} /></div></td>
                : day.rooms.map((r) => <td key={r.id}><Seat {...edit} room={r} round={l.round} /></td>)}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

const placeAt = (d: Day, room: number, round: number): Place | undefined => d.places.find((p) => p.room === room && p.round === round)

function Seat({ day, open, room, round }: Edit & { room: Room; round: number }) {
  const p = placeAt(day, room.id, round)
  const a = day.applicants.find((x) => x.id === p?.applicant)
  return (
    <button type="button" className={`iv-seat${a ? '' : ' iv-free'}${p?.clash ? ' iv-clash' : ''}`} title={p?.clash}
      onClick={() => open({ what: 'place', room: room.id, round })}>
      {a ? <Avatar name={a.name} size={24} /> : <Icon name="plus" size={16} />}
      <span className="iv-seat-name"><span className="sr-only">{`${clock(day.rounds[round])}, ${room.name}: `}</span>{a?.name ?? 'Free'}{p?.clash && <span>{p.clash}</span>}</span>
      {p?.fixed && <Icon name="pinned" size={16} label="Set by hand" />}
    </button>
  )
}

// useJoin opens a call of the day in a tab made in the press itself: a
// browser refuses one opened after an answer has been waited for.
export function useJoin(day: Day) {
  return useAction(async (item: string) => {
    const tab = window.open('', '_blank')
    try {
      const to = await iapi.join(day.id, item)
      if (tab) tab.location.replace(to)
      else location.assign(to)
    } catch (e) {
      tab?.close()
      toast(e instanceof ApiError ? e.message : 'The call could not be opened')
    }
  })
}

function JoinEvent({ day, event }: { day: Day; event: Event }) {
  const join = useJoin(day)
  if (!event.video || !day.calls) return null
  return <Button kind="ghost" icon="video" busy={join.busy} aria-label={`Join ${event.title}`} onClick={() => void join.run(itemOf({ event }))}>Join</Button>
}

// RoomTable is the timetable on a phone: one room at a time.
function RoomTable(edit: Edit) {
  const { day, open } = edit
  const [picked, setPicked] = useState(0)
  const room = day.rooms.find((r) => r.id === picked) ?? day.rooms[0]
  if (!day.places.length && !day.events.length) return null
  return (
    <>
      {day.rooms.length > 1 && (
        <div className="field iv-room"><label htmlFor="iv-room" className="sr-only">Room</label>
          <select id="iv-room" value={room.id} onChange={(e) => setPicked(Number(e.target.value))}>
            {day.rooms.map((r) => <option key={r.id} value={r.id}>{r.name}{r.people.length > 0 && `: ${short(r)}`}</option>)}
          </select>
        </div>
      )}
      <ul className="card iv-list" data-surface="card">
        {linesOf(day).map(line)}
      </ul>
    </>
  )
  function line(l: Line) {
    if ('event' in l) {
      return <li key={`e${l.event.id}`}><span className="iv-time">{clock(l.at)}</span><span className="iv-what"><b>{l.event.title}</b><span>{WHO[l.event.who]}</span></span><JoinEvent {...edit} event={l.event} /></li>
    }
    if (!room) return null
    const p = placeAt(day, room.id, l.round)
    const a = day.applicants.find((x) => x.id === p?.applicant)
    return (
      <li key={l.round} className="iv-press">
        <span className="iv-time">{clock(l.at)}</span>
        {a && <Avatar name={a.name} size={32} />}
        <button type="button" className="iv-what" onClick={() => open({ what: 'place', room: room.id, round: l.round })}>
          <b className={a ? undefined : 'muted'}>{a?.name ?? 'Free'}</b>{p?.clash && <span className="iv-warn">{p.clash}</span>}
        </button>
        {p?.fixed && <Icon name="pinned" size={16} label="Set by hand" />}
      </li>
    )
  }
}
