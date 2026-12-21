// Appointments (internal/appointments): booking pages people book a time
// on without signing in, the bookings made, and date polls. The left
// navigation has the three; a page or a poll opens in the content.
//
// Routes: /appointments (booking pages), /appointments/pages/new,
// /appointments/pages/<id>, /appointments/bookings, /appointments/polls,
// /appointments/polls/new, /appointments/polls/<id>.
import { useMemo, useState } from 'react'
import { api } from '../../api/client'
import type { ScreenProps } from '../../shell/modules'
import { useData } from '../../lib/data'
import { Link, match, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { AppFrame, AppNavigation, NavItem } from '../../ui/layout'
import { ask, Badge, Button, Copy, Empty, ErrorText, Loading, Page, toast, useAction } from '../../ui/ui'
import { browserZone, validZone } from '../calendar/tz'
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
  const { data, error } = useData(accountZone)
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
  else if (view === 'bookings') body = <Bookings {...display} />
  else if (view === 'polls') body = <PollList {...display} />
  else body = <Pages />
  return <AppFrame navigation={nav} className="appt">{body}</AppFrame>
}

// Pages lists the booking pages with their links.
function Pages() {
  const { data, error, reload } = useData(async () => (await aapi.pages()).pages ?? [])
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
      {error ? <ErrorText error={error} /> : !data ? <Loading /> : data.length === 0 ? <Empty icon="calendar" text="No booking pages" /> : (
        <ul className="appt-cards">
          {data.map((p) => (
            <li key={p.id} className="card appt-card" data-surface="card">
              <div className="appt-card-head">
                <Link className="appt-card-title" href={`/appointments/pages/${p.id}`}>{p.title}</Link>
                {!p.active ? <Badge>Off</Badge> : !p.calendarId ? <Badge tone="warn">No calendar</Badge> : null}
              </div>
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

// Bookings lists what is booked from now on, by day, in the person's zone,
// each with where it happens: the place, or Join and the meeting's link
// as the booker was sent it.
function Bookings({ zone, fallback }: DisplayZone) {
  const { data, error, reload } = useData(() => aapi.bookings())
  useUsable((!!data && (!data.length || !!zone)) || !!error)
  const days = useMemo(() => {
    const out: { day: string; items: { booking: Booking; time: string }[] }[] = []
    if (!zone) return out
    for (const b of data ?? []) {
      const day = bookingDay(b.start, zone)
      if (out.length === 0 || out[out.length - 1].day !== day) out.push({ day, items: [] })
      out[out.length - 1].items.push({ booking: b, time: timeSpan(b.start, b.end, zone, false) })
    }
    return out
  }, [data, zone])
  const [target, setTarget] = useState(0)
  const cancel = useAction(async (b: Booking) => {
    if (!zone || !(await ask(`Cancel ${b.name}'s booking for ${timeSpan(b.start, b.end, zone)} (${zone})?`, 'Cancel booking'))) return
    setTarget(b.id)
    await aapi.cancelBooking(b.id)
    toast('Cancelled')
    await reload()
  })
  return (
    <Page title="Bookings">
      {zone && !!data?.length && <p className="muted">{zoneLabel(zone, fallback)}</p>}
      {error ? <ErrorText error={error} /> : !data ? <Loading /> : !data.length ? <Empty icon="people" text="No bookings" /> : !zone ? <Loading /> : days.map((d) => (
        <section key={d.day} className="appt-day" aria-label={d.day}>
          <h2 className="section-title">{d.day}</h2>
          <ul className="appt-cards">
            {d.items.map(({ booking: b, time }) => (
              <li key={b.id} className="card appt-booking" data-surface="card">
                <div className="appt-card-head">
                  <span className="appt-time">{time}</span>
                  <span className="grow" />
                  <Button kind="ghost" disabled={cancel.busy} onClick={() => void cancel.run(b)}>Cancel</Button>
                </div>
                {target === b.id && <ErrorText error={cancel.error} />}
                <p><b>{b.name}</b> · <a href={`mailto:${b.email}`}>{b.email}</a></p>
                <p className="muted">{b.title}</p>
                {b.location && <p className="appt-where"><Icon name="place" size={16} /><span>{b.location}</span></p>}
                {b.joinUrl && (
                  <div className="appt-join">
                    <a className="btn btn-secondary" href={b.joinUrl} target="_blank" rel="noopener"><Icon name="video" size={18} /><span>Join</span></a>
                    <Copy value={b.joinUrl} label="Meeting link" />
                  </div>
                )}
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
    </Page>
  )
}
