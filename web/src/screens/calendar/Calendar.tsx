// Calendar: the frame (the calendars beside, the toolbar above) around the
// day, week, month and agenda views, and everything they share: which
// days are shown, the occurrences in them, the display time zone, moving
// events, the editor, keyboard shortcuts and live updates. Loaded on first
// visit, with its own styles.
import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { ApiError, type Boot } from '../../api/client'
import { on, onCatchUp } from '../../lib/events'
import { usePhone } from '../../lib/media'
import { kept } from '../../lib/kept'
import { arrival, cameFrom, goBack, navigate, useSearch } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { forget, see, seen, useSeen } from '../../lib/seen'
import { NoAccess } from '../../shell/noaccess'
import { Button, Dialog, IconButton, Loading, toast } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { AppFrame, NavToggle } from '../../ui/layout'
import { Agenda } from './Agenda'
import { capi, DECK_CALENDAR, deckDue, isCalendar, isInvitation, type Collection, type Ev, type Occ, type Scope } from './capi'
import { movedOccurrence, type Move } from './layout'
import { MonthView } from './MonthView'
import { ScopeChoices } from './Scope'
import { Sidebar } from './Sidebar'
import { TimeGrid } from './TimeGrid'
import {
  addDays, addMonths, browserZone, dayStart, format, formatDay, instantOf, parseWall, startOfMonth, startOfWeek, today, validZone,
  wallAt, wallString, weekStartFor, zoneOrDisplay,
} from './tz'
import './calendar.css'
import '../../ui/shared.css'

// The editor is the heaviest part; it loads when first opened.
const Editor = lazy(() => import('./Editor'))

export type View = 'day' | 'week' | 'month' | 'agenda'
const views: { id: View; label: string; key: string }[] = [
  { id: 'day', label: 'Day', key: 'd' },
  { id: 'week', label: 'Week', key: 'w' },
  { id: 'month', label: 'Month', key: 'm' },
  { id: 'agenda', label: 'Agenda', key: 'a' },
]

// AGENDA_DAYS is how far the agenda looks ahead.
export const AGENDA_DAYS = 31

// What the editor is opened on: an existing occurrence, or a new event.
export type Editing =
  | { kind: 'open'; occ: Occ }
  | { kind: 'new'; start: number; end: number; allDay: boolean; day?: string; endDay?: string; attendees?: string[] }

// Context the views share (passed down as one object).
export type Ctx = {
  tz: string
  today: string
  weekStart: number
  colorOf: (o: Occ) => string
  writable: (o: Occ) => boolean
  open: (o: Occ) => void
  create: (e: Extract<Editing, { kind: 'new' }>) => void
  move: (o: Occ, m: Move) => void
}

const stored = (k: string) => {
  try { return localStorage.getItem(k) } catch { return null }
}
const store = (k: string, v: string) => {
  try { localStorage.setItem(k, v) } catch { /* private mode */ }
}

// parsePath reads /calendar/<view>/<day>.
function parsePath(path: string, tz: string, phone: boolean): { view: View; day: string } {
  const [, , v, d] = path.split('/')
  const view = (views.some((x) => x.id === v) ? v : stored('hearth.calendar.view') ?? (phone ? 'day' : 'week')) as View
  const day = /^\d{4}-\d{2}-\d{2}$/.test(d ?? '') ? d : today(tz)
  return { view: views.some((x) => x.id === view) ? view : 'week', day }
}

// rangeOf is the days a view shows: [first, first + count).
export function rangeOf(view: View, day: string, weekStart: number): { first: string; count: number } {
  switch (view) {
    case 'day': return { first: day, count: 1 }
    case 'week': return { first: startOfWeek(day, weekStart), count: 7 }
    case 'month': return { first: startOfWeek(startOfMonth(day), weekStart), count: 42 }
    default: return { first: day, count: AGENDA_DAYS }
  }
}

export default function Calendar({ boot, path }: { boot: Boot; path: string }) {
  const hasDeck = boot.apps.some((a) => a.id === 'deck')
  const phone = usePhone()
  const [tz, setTz] = useSeen('zone', browserZone())
  const weekStart = useMemo(() => weekStartFor(), [])
  const { view, day } = parsePath(path, tz, phone)
  const [collections, setCollections] = useSeen<Collection[] | null>('calendars', null)
  const [error, setError] = useState<unknown>(null)
  // The calendars' own: events that load do not clear it.
  const [listError, setListError] = useState<unknown>(null)
  // loaded: the days the events shown are of (from-to). noEvent: a link's
  // event was not among its day's.
  const [loaded, setLoaded] = useState('')
  const [noEvent, setNoEvent] = useState(false)
  // An event left open (for its file, its meeting) is open again on Back.
  const [editing, setEditing] = useState<Editing | null>(() => arrival() === 'pop' && kept().event as Editing || null)
  useEffect(() => { kept().event = editing?.kind === 'open' ? editing : undefined }, [editing, path])
  const [scopeAsk, setScopeAsk] = useState<{ verb: string; following: boolean; resolve: (s: Scope | null) => void } | null>(null)
  const range = rangeOf(view, day, weekStart)
  const from = dayStart(range.first, tz)
  const to = dayStart(addDays(range.first, range.count), tz)
  const [events, setEvents] = useState<Occ[] | null>(() => seen<Occ[]>(`events:${from}-${to}`) ?? null)
  const todayDay = today(tz)

  // /calendar/new?attendee=… (a person card's "Schedule a meeting"): a
  // new event with them invited, then the usual view underneath.
  useEffect(() => {
    if (path.split('/')[2] !== 'new') return
    const who = new URLSearchParams(location.search).getAll('attendee').filter(Boolean)
    const w = wallAt(Date.now(), tz)
    const s = instantOf({ ...w, h: Math.min(w.h + 1, 23), mi: 0, s: 0 }, tz)
    setEditing({ kind: 'new', start: s, end: s + 3600_000, allDay: false, attendees: who })
    navigate(`/calendar/${view}/${day}`, true)
    // Only when arriving on that address.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [path])

  // The display zone: the person's setting, else the browser's.
  useEffect(() => {
    capi.timeZone().then((z) => { if (z && validZone(z)) setTz(z) }).catch(() => {})
  }, [])

  const loadCollections = useCallback(async () => {
    try {
      setCollections(await capi.collections())
      setListError(null)
    } catch (e) {
      setListError(e)
    }
  }, [])
  useEffect(() => { void loadCollections() }, [loadCollections])

  // Occurrences for the days shown. The last ones stay on screen while
  // the next load, so nothing jumps; a newer request cancels an older one.
  const req = useRef<AbortController | null>(null)
  // Days seen before in this tab are drawn at once.
  useLayoutEffect(() => {
    const was = seen<Occ[]>(`events:${from}-${to}`)
    if (was) setEvents(was)
  }, [from, to])
  useEffect(() => { if (loaded === `${from}-${to}`) see(`events:${loaded}`, events) }, [events, loaded, from, to])
  const loadEvents = useCallback(async () => {
    req.current?.abort()
    const ac = new AbortController()
    req.current = ac
    try {
      // Deck's due cards come too, when the person has Deck.
      const [list, cards] = await Promise.all([capi.events(from, to, ac.signal), hasDeck ? deckDue(from, to, ac.signal) : []])
      if (!ac.signal.aborted) {
        setEvents([...list, ...cards])
        setLoaded(`${from}-${to}`)
        setError(null)
      }
    } catch (e) {
      if (!ac.signal.aborted && !(e instanceof DOMException)) setError(e)
    }
  }, [from, to, hasDeck])
  // A drag can finish saving after navigation. Refresh the current range.
  const [revision, setRevision] = useState(0)
  useEffect(() => { void loadEvents() }, [loadEvents, revision])
  useUsable(events !== null && collections !== null)

  // ?event=<calendar>/<uri>/<recurrence id> (a cited event, from the
  // Copilot): that event opens once its day's events are in. Read on
  // each new address (Calendar may already be open beside the panel);
  // the address keeps it, so a reload or a copied link opens it again.
  // linked: closed, it leads back to where the link was (a meeting).
  const wantedEvent = useRef<string | null>(null)
  const linked = useRef(false)
  const search = useSearch()
  const [eventTick, setEventTick] = useState(0)
  useEffect(() => {
    wantedEvent.current = new URLSearchParams(search).get('event')
    setNoEvent(false)
    setEventTick((n) => n + 1)
  }, [search])
  useEffect(() => {
    const w = wantedEvent.current
    if (!w || !events || loaded !== `${from}-${to}`) return
    const parts = w.split('/')
    const cal = Number(parts.shift())
    const rid = parts.pop() ?? ''
    const uri = parts.join('/')
    const occ = events.find((o) => o.calendarId === cal && o.uri === uri && (!rid || o.recurrenceId === rid))
    // Not among these: the day's own load is still to come, or it has and
    // the event is not there for this person.
    if (!occ) {
      setNoEvent(true)
      return
    }
    setNoEvent(false)
    wantedEvent.current = null
    linked.current = !!cameFrom()
    setEditing({ kind: 'open', occ })
  }, [events, eventTick, loaded, from, to])

  // Live: a change anywhere (another tab, a phone, someone sharing) shows
  // here within a moment.
  useEffect(() => {
    let t: ReturnType<typeof setTimeout> | undefined
    // calendars: they are read again too, also when another change comes
    // before the timer.
    let calendars = false
    const later = (also = false) => {
      calendars ||= also
      // Other days than those shown may have changed with them.
      forget('events:')
      clearTimeout(t)
      t = setTimeout(() => {
        if (calendars) void loadCollections()
        calendars = false
        void loadEvents()
      }, 250)
    }
    const offs = [
      on('pim.object', () => later()),
      on('pim.collection', () => later(true)),
      on('pim.inbox', () => later()),
      on('deck', () => later()),
      // The stream back after failing (a restart, a phone waking).
      onCatchUp(() => later(true)),
    ]
    return () => {
      clearTimeout(t)
      offs.forEach((f) => f())
    }
  }, [loadEvents, loadCollections])

  const byId = useMemo(() => new Map((collections ?? []).map((c) => [c.id, c])), [collections])
  const visible = useMemo(() => new Set([DECK_CALENDAR, ...(collections ?? []).filter((c) => isCalendar(c) && !c.hidden).map((c) => c.id)]), [collections])
  const shown = useMemo(() => (events ?? []).filter((e) => visible.has(e.calendarId)), [events, visible])

  const go = useCallback((v: View, d: string, replace = false) => {
    store('hearth.calendar.view', v)
    navigate(`/calendar/${v}/${d}`, replace)
  }, [])
  const step = useCallback((n: number) => {
    switch (view) {
      case 'day': return go(view, addDays(day, n))
      case 'week': return go(view, addDays(day, 7 * n))
      case 'month': return go(view, addMonths(day, n))
      default: return go(view, addDays(day, AGENDA_DAYS * n))
    }
  }, [view, day, go])

  // following: whether "This and following" is a choice (an answer to an
  // invitation is for one occurrence or the series, never a split).
  const askScope = (verb: string, following = true) => new Promise<Scope | null>((resolve) => setScopeAsk({ verb, following, resolve }))

  // Moves saved by this screen, until the list reloads: an event's last
  // save (moves of one event wait for it) and, per version replaced, the
  // version that replaced it. A second drag before the reload starts from
  // an occurrence still holding the first version; it must send the one
  // its own first save made, not refuse itself with a stale version.
  const saves = useRef(new Map<string, Promise<unknown>>())
  const newer = useRef(new Map<string, string>())

  // move shifts an occurrence: optimistic on screen, then saved; put back
  // if the server refuses.
  const move = useCallback(async (o: Occ, m: Move) => {
    if (!m.days && !m.minutes) return
    const scope: Scope | null = o.recurring ? await askScope('Move') : 'all'
    if (!scope) return
    const moved = movedOccurrence(o, m, tz)
    setEvents((xs) => xs?.map((x) => (x === o ? moved : x)) ?? null)
    const key = o.calendarId + '/' + o.uri
    const before = saves.current.get(key)
    let done = () => {}
    const mine = new Promise<void>((r) => { done = () => r() })
    saves.current.set(key, mine)
    try {
      await before
      let etag = o.etag
      for (let n = newer.current.get(key + ' ' + etag); etag && n; n = newer.current.get(key + ' ' + etag)) etag = n
      const ev = await capi.event(o.calendarId, o.uri, o.recurrenceId)
      const next: Ev = { ...ev }
      if (ev.allDay) {
        next.start = moved.day ?? addDays(ev.start, m.days)
        next.end = moved.endDay ?? addDays(ev.end, m.days)
      } else {
        const sz = zoneOrDisplay(ev.timeZone, tz)
        const ez = zoneOrDisplay(ev.endTimeZone || ev.timeZone, tz)
        next.start = wallString(wallAt(Date.parse(moved.start), sz))
        next.end = wallString(wallAt(Date.parse(moved.end), ez))
      }
      // Check the version the person actually dragged (or this screen's
      // own save of it), even if the details request returned a more
      // recent, concurrently edited one.
      const saved = await capi.update(o.calendarId, o.uri, next, scope, o.recurrenceId, etag || ev.etag)
      if (etag && saved.etag) newer.current.set(key + ' ' + etag, saved.etag)
      setRevision((n) => n + 1)
    } catch (e) {
      setEvents((xs) => xs?.map((x) => (x === moved ? o : x)) ?? null)
      if (e instanceof ApiError && e.status === 412) setRevision((n) => n + 1)
      toast(e instanceof ApiError ? e.message : 'Could not move the event')
    } finally {
      done()
      if (saves.current.get(key) === mine) saves.current.delete(key)
    }
  }, [tz])

  const ctx = useMemo(() => ({
    tz, today: todayDay, weekStart,
    colorOf: (o: Occ) => o.color || byId.get(o.calendarId)?.color || '#0082c9',
    writable: (o: Occ) => !!byId.get(o.calendarId)?.writable && !o.private && !isInvitation(o),
    open: (o: Occ) => (o.calendarId === DECK_CALENDAR ? navigate('/deck/board/' + o.uri.split('-').slice(1).join('/card/')) : setEditing({ kind: 'open', occ: o })),
    create: (e: Extract<Editing, { kind: 'new' }>) => setEditing(e),
    move: (o: Occ, m: Move) => void move(o, m),
  }), [tz, todayDay, weekStart, byId, move])

  // newAt opens the editor on a new event at the next whole hour of a day.
  const newEvent = useCallback(() => {
    const now = Date.now()
    const d = view === 'month' || view === 'agenda' ? (day === todayDay ? todayDay : day) : day
    const w = wallAt(now, tz)
    const h = d === todayDay ? Math.min(w.h + 1, 23) : 9
    const s = instantOf({ ...parseWall(d), h, mi: 0, s: 0 }, tz)
    setEditing({ kind: 'new', start: s, end: s + 3600_000, allDay: false })
  }, [view, day, todayDay, tz])

  // Keyboard shortcuts: m, a and d for month, agenda and day.
  useEffect(() => {
    const k = (e: KeyboardEvent) => {
      if (e.ctrlKey || e.metaKey || e.altKey || editing || scopeAsk) return
      const t = e.target as HTMLElement
      if (t.closest('input, textarea, select, [contenteditable], dialog')) return
      const v = views.find((x) => x.key === e.key || (x.id === 'agenda' && e.key === 'l'))
      if (v) { e.preventDefault(); go(v.id, day) }
      else if (e.key === 't') { e.preventDefault(); go(view, todayDay) }
      else if (e.key === 'ArrowLeft' || e.key === 'k' || e.key === 'p') { e.preventDefault(); step(-1) }
      else if (e.key === 'ArrowRight' || e.key === 'j' || e.key === 'n') { e.preventDefault(); step(1) }
      else if (e.key === 'c') { e.preventDefault(); newEvent() }
    }
    addEventListener('keydown', k)
    return () => removeEventListener('keydown', k)
  }, [view, day, todayDay, editing, scopeAsk, go, step, newEvent])

  const title = useMemo(() => {
    const last = addDays(range.first, range.count - 1)
    switch (view) {
      case 'day': return formatDay(day, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' })
      case 'week': {
        const sameMonth = range.first.slice(0, 7) === last.slice(0, 7)
        return sameMonth ? formatDay(range.first, { month: 'long', year: 'numeric' })
          : `${formatDay(range.first, { month: 'short' })} – ${formatDay(last, { month: 'short', year: 'numeric' })}`
      }
      case 'month': return formatDay(day, { month: 'long', year: 'numeric' })
      default: return `${formatDay(range.first, { day: 'numeric', month: 'short' })} – ${formatDay(last, { day: 'numeric', month: 'short', year: 'numeric' })}`
    }
  }, [view, day, range.first, range.count])

  const writableCals = (collections ?? []).filter((c) => isCalendar(c) && c.writable)

  return (
    <AppFrame className="cal" navigation={
      <Sidebar boot={boot} collections={collections} setCollections={setCollections} reload={() => { void loadCollections(); void loadEvents() }}
        tz={tz} day={day} range={range} todayDay={todayDay} weekStart={weekStart} onDay={(d) => go(view === 'agenda' ? 'day' : view, d)}
        open={(o) => setEditing({ kind: 'open', occ: o })} />
    }>
      <div className="cal-main">
        <div className="cal-bar">
          <NavToggle />
          <Button onClick={() => go(view, todayDay)} title="Today (t)">Today</Button>
          <div className="cal-steps">
            <IconButton icon="back" label="Previous" onClick={() => step(-1)} />
            <IconButton icon="chevron" label="Next" onClick={() => step(1)} />
          </div>
          <h1 className="cal-title" aria-live="polite">{title}</h1>
          <div className="segmented cal-views" role="tablist" aria-label="View">
            {views.map((v) => (
              <button key={v.id} role="tab" aria-selected={view === v.id} title={`${v.label} (${v.key})`} onClick={() => go(v.id, day)}>{v.label}</button>
            ))}
          </div>
          <Button kind="primary" icon="plus" className="cal-new" onClick={newEvent} disabled={!writableCals.length} title="New event (c)" aria-label="New event">
            <span className="label-text">New event</span>
          </Button>
        </div>
        {(error ?? listError) !== null && events !== null && collections !== null && <div className="error-text cal-error" role="alert">{(error ?? listError) instanceof ApiError ? ((error ?? listError) as ApiError).message : 'Could not load the calendar'}</div>}
        {noEvent ? <NoAccess what="event"><Button onClick={() => navigate(location.pathname, true)}>Calendar</Button></NoAccess> : events === null || collections === null ? !error && !listError ? <Loading /> : <NotNow error={error ?? listError} retry={() => Promise.all([loadCollections(), loadEvents()])} /> : (
          <>
            {(view === 'day' || view === 'week') && <TimeGrid ctx={ctx} first={range.first} count={range.count} events={shown} phone={phone} />}
            {view === 'month' && <MonthView ctx={ctx} first={range.first} month={day.slice(0, 7)} events={shown} phone={phone} onDay={(d) => go('day', d)} />}
            {view === 'agenda' && <Agenda ctx={ctx} first={range.first} count={range.count} events={shown} />}
          </>
        )}
        <p className="cal-zone muted">{zoneLabel(tz)}</p>
      </div>
      {/* Not before the calendars: a new event is given one of them as it opens. */}
      {editing && collections !== null && (
        <Suspense fallback={null}>
          <Editor editing={editing} tz={tz} collections={collections} askScope={askScope}
            close={(changed) => {
              setEditing(null)
              if (linked.current) goBack('/calendar')
              else if (changed) void loadEvents()
              linked.current = false
            }} />
        </Suspense>
      )}
      <ScopeDialog ask={scopeAsk} done={(s) => { scopeAsk?.resolve(s); setScopeAsk(null) }} />
    </AppFrame>
  )
}

// zoneLabel writes "Times in Europe/Berlin (GMT+1)".
function zoneLabel(tz: string): string {
  const off = format(Date.now(), tz, { timeZoneName: 'shortOffset' }).split(' ').pop()
  return `Times in ${tz.replace(/_/g, ' ')} (${off})`
}

// ScopeDialog asks which occurrences of a series a change is for.
function ScopeDialog({ ask, done }: { ask: { verb: string; following: boolean } | null; done: (s: Scope | null) => void }) {
  return (
    <Dialog open={ask !== null} title={`${ask?.verb ?? ''} a repeating event`} onClose={() => done(null)}>
      <ScopeChoices following={ask?.following} done={done} />
    </Dialog>
  )
}

