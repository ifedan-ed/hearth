// Appointments (internal/appointments): booking pages people book a time
// on without signing in, the bookings made, and date polls. The left
// navigation has the three; a page or a poll opens in the content.
//
// Routes: /appointments (booking pages), /appointments/pages/new,
// /appointments/pages/<id>, /appointments/bookings (what is to come),
// /appointments/bookings/past, /appointments/polls,
// /appointments/polls/new, /appointments/polls/<id>.
import { useEffect, useMemo, useRef, useState } from 'react'
import { api } from '../../api/client'
import type { ScreenProps } from '../../shell/modules'
import { useData } from '../../lib/data'
import { Link, match, navigate, useSearch } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { AppFrame, AppNavigation, NavItem } from '../../ui/layout'
import { useWords } from '../../ui/find'
import { PAGE, useSteps } from '../../ui/pager'
import { Copy } from '../../ui/copy'
import { ask, Badge, Button, Dialog, Empty, ErrorText, Loading, Page, Switch, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { browserZone, validZone } from '../calendar/tz'
import { ASK, MeetingLink } from '../shared/MeetingLink'
import { aapi, hoursText, minutesText, type Booking } from './aapi'
import { PageEditor } from './PageEditor'
import { PollDetail, PollEditor, PollList } from './Polls'
import { bookingDay, timeSpan, zoneLabel, type DisplayZone } from './time'
import './appointments.css'

// Start alongside the route's own requests. An unresponsive setting
// must not block bookings or change the clock under an open confirmation.
async function accountZone() {
  const controller = new AbortController()
  const timeout = setTimeout(() => controller.abort(), 5000)
  try {
    const { timeZone } = await api<{ timeZone: string }>('GET', '/me/timezone', undefined, { signal: controller.signal })
    if (timeZone === '') return browserZone()
    if (!timeZone || !validZone(timeZone)) throw new Error('Unsupported time zone')
    return timeZone
  } finally { clearTimeout(timeout) }
}

export default function Appointments({ path, boot }: ScreenProps) {
  const pageRoute = match('/appointments/pages/:id', path)
  const pollRoute = match('/appointments/polls/:id', path)
  const view = path.startsWith('/appointments/bookings') ? 'bookings' : path.startsWith('/appointments/polls') ? 'polls' : 'pages'
  const { data, error } = useData(accountZone, [], 'zone')
  const display = { zone: error ? browserZone() : data, fallback: !!error }
  const nav = (
    <AppNavigation label="Appointments">
      <NavItem name="Booking pages" icon="calendar" href="/appointments" active={view === 'pages'} />
      <NavItem name="Bookings" icon="people" href="/appointments/bookings" active={view === 'bookings'} />
      <NavItem name="Polls" icon="checklist" href="/appointments/polls" active={view === 'polls'} />
    </AppNavigation>
  )
  let body
  if (pageRoute) body = <PageEditor id={pageRoute.id === 'new' ? 0 : Number(pageRoute.id)} {...display} />
  else if (pollRoute) body = pollRoute.id === 'new' ? <PollEditor {...display} />
    : <PollDetail key={pollRoute.id} id={Number(pollRoute.id)} {...display} me={boot.user?.email ?? ''} />
  else if (view === 'bookings') body = path.startsWith('/appointments/bookings/past') ? <Bookings key="past" past {...display} /> : <Bookings key="upcoming" {...display} />
  else if (view === 'polls') body = <PollList {...display} />
  else body = <Pages />
  return <AppFrame navigation={nav} className="appt">{body}</AppFrame>
}

// Pages lists the booking pages with their links.
function Pages() {
  const { data, error, reload } = useData(async () => (await aapi.pages()).pages ?? [], [], 'appointments:pages')
  useUsable(data !== null || !!error)
  const [target, setTarget] = useState(0)
  const remove = useAction(async (id: number, title: string) => {
    if (!(await ask(`Delete “${title}”?`, 'Delete'))) return
    setTarget(id)
    await aapi.deletePage(id)
    toast('Deleted')
    await reload()
  })
  return (
    <Page title="Booking pages" action={<Button kind="primary" icon="plus" onClick={() => navigate('/appointments/pages/new')}>New page</Button>}>
      {error ? <NotNow error={error} retry={reload} /> : !data ? <Loading /> : data.length === 0 ? <Empty icon="calendar" text="No booking pages" /> : (
        <ul className="appt-cards">
          {data.map((p) => (
            <li key={p.id} className="card appt-card" data-surface="card">
              <div className="appt-card-head">
                <Link className="appt-card-title" href={`/appointments/pages/${p.id}`}>{p.title}</Link>
                {!p.active ? <Badge>Off</Badge> : !p.calendarId ? <Badge tone="warn">No calendar</Badge> : null}
              </div>
              {p.active && !p.calendarId && <p className="appt-way-wrong" role="status">The calendar for its bookings was deleted or is no longer shared with you. This page takes no bookings until you choose another.</p>}
              {p.active && p.unavailable && (
                <p className="appt-way-wrong" role="status">{p.unavailable.join(', ')} {p.unavailable.length > 1 ? 'are' : 'is'} unavailable.{p.closed && ' This page takes no bookings.'}</p>
              )}
              <p className="muted">{p.rules.durations.map(minutesText).join(', ')} · {hoursText(p.rules)} ({p.rules.zone})</p>
              <Copy value={p.url} label="Link" />
              {target === p.id && <ErrorText error={remove.error} />}
              <div className="actions">
                <a className="btn btn-ghost" href={p.url} target="_blank" rel="noopener"><Icon name="openInNew" size={18} /><span>Open</span></a>
                <Button kind="ghost" icon="pencil" onClick={() => navigate(`/appointments/pages/${p.id}`)}>Edit</Button>
                <Button kind="ghost" icon="trash" disabled={remove.busy} onClick={() => void remove.run(p.id, p.title)}>Delete</Button>
              </div>
            </li>
          ))}
        </ul>
      )}
    </Page>
  )
}

// Bookings lists what is booked from now on, soonest first, or what is
// over or cancelled, newest first and a page at a time: by day, in the
// person's zone, each with who, their answers and where it happens: the
// place, and the meeting's link as the booker was sent it. ?booking=<id>
// (a notification's or a mail's link) shows that one: marked, and among
// the past ones when it is not to come any more.
function Bookings({ zone, fallback, past }: DisplayZone & { past?: boolean }) {
  const wanted = Number(new URLSearchParams(useSearch()).get('booking'))
  const { words, find } = useWords('Search bookings')
  const { rows, data, page, go, error, reload, pager } = useSteps(`appointments:bookings:${past ?? ''}:${words}`, async (after) => {
    if (past) {
      const r = await aapi.pastBookings(words, after)
      return { rows: r.bookings, next: r.next, at: 0 }
    }
    // Those to come are one answer. at is the page of the one asked for.
    const all = (await aapi.bookings()).filter((b) => `${b.name} ${b.email} ${b.title}`.toLowerCase().includes(words.toLowerCase()))
    const from = Number(after), to = from + PAGE
    return { rows: all.slice(from, to), next: all.length > to ? String(to) : '', at: Math.floor(all.findIndex((b) => b.id === wanted) / PAGE) + 1 }
  })
  useUsable((!!rows && (!rows.length || !!zone)) || !!error)
  // Coming back to the tab: a meeting may have ended meanwhile, and a
  // link that is dead must not wait there to be joined.
  useEffect(() => {
    const back = () => { if (document.visibilityState === 'visible') void reload() }
    document.addEventListener('visibilitychange', back)
    return () => document.removeEventListener('visibilitychange', back)
  }, [reload])
  // A meeting still being prepared gets its Start without a reload.
  useEffect(() => {
    if (!rows?.some((b) => b.joinState === 'preparing')) return
    const t = setTimeout(() => void reload(), ASK)
    return () => clearTimeout(t)
  }, [rows, reload])
  const found = !!rows?.some((b) => b.id === wanted)
  const ready = !!rows && !!zone
  const on = data?.at ?? 0
  // Once shown, the person turns pages and searches as they like.
  const shown = useRef(0)
  useEffect(() => {
    if (!wanted || !ready || shown.current === wanted) return
    if (found) {
      shown.current = wanted
      document.getElementById(`booking-${wanted}`)?.scrollIntoView({ block: 'center' })
    } else if (on) go(on, true)
    else if (!past) navigate(`/appointments/bookings/past?booking=${wanted}`, true)
  }, [wanted, ready, found, on, go, past])
  const days = useMemo(() => {
    const out: { day: string; items: { booking: Booking; time: string }[] }[] = []
    if (!zone) return out
    for (const b of rows ?? []) {
      const day = bookingDay(b.start, zone)
      if (out.length === 0 || out[out.length - 1].day !== day) out.push({ day, items: [] })
      out[out.length - 1].items.push({ booking: b, time: timeSpan(b.start, b.end, zone, false) })
    }
    return out
  }, [rows, zone])
  const [target, setTarget] = useState(0)
  const cancel = useAction(async (b: Booking) => {
    if (!zone || !(await ask(`Cancel ${b.name}'s booking for ${timeSpan(b.start, b.end, zone)} (${zone})?`, 'Cancel booking'))) return
    setTarget(b.id)
    await aapi.cancelBooking(b.id)
    toast('Cancelled')
    await reload()
  })
  // What the question asks about: one booking, or all the past ones.
  const [doomed, setDoomed] = useState<Booking | 'all'>()
  const deleted = () => {
    setDoomed(undefined)
    toast('Deleted')
    void reload()
  }
  return (
    <Page title="Bookings">
      <nav className="tabs" aria-label="Bookings">
        <Link href="/appointments/bookings" className={past ? undefined : 'active'} aria-current={past ? undefined : 'page'}>Upcoming</Link>
        <Link href="/appointments/bookings/past" className={past ? 'active' : undefined} aria-current={past ? 'page' : undefined}>Past</Link>
      </nav>
      {(!!rows?.length || !!words || page > 1) && find}
      {zone && !!rows?.length && (
        <div className="appt-card-head">
          <p className="muted">{zoneLabel(zone, fallback)}</p>
          <span className="grow" />
          {past && <Button kind="ghost" icon="trash" onClick={() => setDoomed('all')}>Clear past</Button>}
        </div>
      )}
      {error ? <NotNow error={error} retry={reload} /> : !rows ? <Loading /> : !rows.length ? <Empty icon="people" text={words ? 'Nothing found' : past ? 'No past bookings' : 'No bookings'} /> : !zone ? <Loading /> : days.map((d) => (
        <section key={d.day} className="appt-day" aria-label={d.day}>
          <h2 className="section-title">{d.day}</h2>
          <ul className="card" data-surface="card">
            {d.items.map(({ booking: b, time }) => (
              <li key={b.id} id={`booking-${b.id}`} className="appt-booking" aria-current={b.id === wanted || undefined}>
                <div className="appt-card-head">
                  <span className="appt-time">{time}</span>
                  {b.status === 'cancelled' && <Badge tone="warn">Cancelled</Badge>}
                  <span className="grow" />
                  {past && <Button kind="ghost" aria-label={`Delete ${b.name}'s booking`} onClick={() => setDoomed(b)}>Delete</Button>}
                  {!past && <Button kind="ghost" disabled={cancel.busy} onClick={() => void cancel.run(b)}>Cancel</Button>}
                </div>
                {target === b.id && <ErrorText error={cancel.error} />}
                <p><b>{b.name}</b> · <a href={`mailto:${b.email}`}>{b.email}</a></p>
                {b.mailRefused && <p className="appt-refused"><Icon name="alert" size={16} /><span>{`The email to ${b.email} could not be delivered`}</span></p>}
                <p className="muted">{b.title}</p>
                {b.location && <p className="appt-where"><Icon name="place" size={16} /><span>{b.location}</span></p>}
                {b.joinUrl && <MeetingLink url={b.joinUrl} state={b.joinState} provider={b.provider} token={b.meeting} start={b.start} cancelled={b.status === 'cancelled'} />}
                {b.answers.filter((a) => a.answer).map((a, i) => (
                  <p key={i} className="appt-answer"><span className="muted">{a.question}</span><br />
                    {a.callback ? <a href={`tel:${a.answer.replace(/[ ()\-\.]/g, '')}`}>{a.answer}</a> : a.answer}
                  </p>
                ))}
              </li>
            ))}
          </ul>
        </section>
      ))}
      {pager}
      {doomed && zone && <DeletePast what={doomed} zone={zone} onClose={() => setDoomed(undefined)} onDone={deleted} />}
    </Page>
  )
}

// DeletePast asks once before past bookings go, with what the visitors
// gave. Their calendar events stay unless chosen; a cancelled booking has
// none any more, and that of a time still to come (its meeting was ended
// early) goes with it.
function DeletePast({ what, zone, onClose, onDone }: { what: Booking | 'all'; zone: string; onClose: () => void; onDone: () => void }) {
  const [calendar, setCalendar] = useState(false)
  const all = what === 'all'
  const coming = !all && what.status === 'booked' && Date.parse(what.end) > Date.now()
  const remove = useAction(async () => {
    await (all ? aapi.clearPast(calendar) : aapi.deleteBooking(what.id, calendar))
    onDone()
  })
  const label = all ? 'Also remove them from my calendar' : 'Also remove it from my calendar'
  return (
    <Dialog open title={all ? 'Clear past' : 'Delete booking'} onClose={onClose}>
      <p>{all ? 'Delete all past and cancelled bookings, with the names, email addresses and answers in them?'
        : `Delete ${what.name}'s booking for ${timeSpan(what.start, what.end, zone)}, with their email address and answers?${coming ? ' It also leaves your calendar.' : ''}`}</p>
      {(all || what.status === 'booked' && !coming) && (
        <div className="appt-also"><span>{label}</span><Switch label={label} checked={calendar} onChange={setCalendar} /></div>
      )}
      <ErrorText error={remove.error} />
      <div className="actions">
        <Button onClick={onClose} autoFocus>Cancel</Button>
        <Button kind="danger" busy={remove.busy} onClick={() => void remove.run()}>Delete</Button>
      </div>
    </Dialog>
  )
}
