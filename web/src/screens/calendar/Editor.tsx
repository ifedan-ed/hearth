// The event editor: everything about one event, in a dialog (on a phone, a
// page of its own with Close, the title and Save in a bar on top). A new
// event or one of yours opens for editing; one you may only see (a
// read-only calendar, a subscription, someone's private event) opens as
// details, with Back and "Copy to my calendar". An invitation shows its
// answer buttons on top. Saving a repeating event asks which occurrences
// the change is for. Closing with changes not saved (Close, Escape, the
// back gesture) asks first.
import { useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import { usePhone } from '../../lib/media'
import { DictateButton } from '../../ui/dictate/Dictate'
import { Icon } from '../../ui/icons'
import { ask, Badge, Button, Dialog, ErrorText, Field, IconButton, Loading, Switch, toast } from '../../ui/ui'
import { lookupPerson, PersonHover, type Person } from '../../people/PersonCard'
import { ConferenceOptions, ConferenceStatus, useConferences } from '../shared/ConferenceChoices'
import { BookedMeeting } from '../shared/MeetingLink'
import { providerName } from '../shared/providers'
import type { Editing } from './Calendar'
import { conferenceTimeError } from './conferenceTime'
import { capi, isCalendar, isInvitation, textOn, type Alarm, type Attendee, type Busy, type Collection, type Ev, type Scope, type Suggestion } from './capi'
import { DAYS, describeRule, nthWeekdayOf, parseRule, presetOn, presets, ruleString, type Freq, type Rule } from './rrule'
import { addDays, allZones, dayOf, daysBetween, format, instantOf, parseWall, time, validZone, wallAt, wallString, zoneOrDisplay } from './tz'
import '../../ui/sheet.css'

type Props = {
  editing: Editing
  tz: string
  collections: Collection[]
  askScope: (verb: string, following?: boolean) => Promise<Scope | null>
  close: (changed: boolean) => void
}

// Form is the editor's state: the event split into what the fields show.
type Form = {
  calendarId: number
  title: string
  allDay: boolean
  startDay: string
  startTime: string // HH:MM
  endDay: string // all day: the last day (inclusive), as people read it
  endTime: string
  timeZone: string // "" floating
  location: string
  description: string
  url: string
  rrule: string
  alarms: Alarm[]
  attendees: Attendee[]
  free: boolean
  private: boolean
  status: string
  // An existing meeting token, a request to create one on save,
  // or "" for none (internal/pim/meeting.go).
  meeting: string
}

const newPlugNmeet = 'new-plugnmeet'

// endOf is the instant an event with times ends.
const endOf = (ev: Ev, tz: string) => instantOf(parseWall(ev.end), zoneOrDisplay(ev.endTimeZone || ev.timeZone, tz))

const hhmm = (w: { h: number; mi: number }) => `${String(w.h).padStart(2, '0')}:${String(w.mi).padStart(2, '0')}`

// formOf reads an event into the form.
function formOf(ev: Ev, tz: string): Form {
  const f: Form = {
    calendarId: ev.calendarId ?? 0, title: ev.title, allDay: !!ev.allDay, startDay: '', startTime: '09:00', endDay: '', endTime: '10:00',
    timeZone: ev.timeZone ?? '', location: ev.location ?? '', description: ev.description ?? '', url: ev.url ?? '', rrule: ev.rrule ?? '',
    alarms: ev.alarms ?? [], attendees: ev.attendees ?? [], free: !!ev.free, private: ev.class === 'PRIVATE' || ev.class === 'CONFIDENTIAL',
    status: ev.status ?? '', meeting: ev.talkMeeting ?? '',
  }
  if (ev.allDay) {
    // Its days have no zone; given times, they are in the one shown.
    f.timeZone = tz
    f.startDay = ev.start
    f.endDay = addDays(ev.end, -1) < ev.start ? ev.start : addDays(ev.end, -1)
  } else {
    const s = parseWall(ev.start), e = parseWall(ev.end)
    f.startDay = dayOf(s)
    f.startTime = hhmm(s)
    // An end in another zone is shown in the start's zone.
    if (ev.endTimeZone && ev.endTimeZone !== ev.timeZone) {
      const t = instantOf(e, zoneOrDisplay(ev.endTimeZone, tz))
      const w = wallAt(t, zoneOrDisplay(ev.timeZone, tz))
      f.endDay = dayOf(w)
      f.endTime = hhmm(w)
    } else {
      f.endDay = dayOf(e)
      f.endTime = hhmm(e)
    }
  }
  return f
}

// evOf writes the form back onto the event it came from.
function evOf(f: Form, base: Ev): Ev {
  const ev: Ev = { ...base, title: f.title.trim() || 'Untitled event', allDay: f.allDay, location: f.location, description: f.description, url: f.url,
    rrule: f.rrule, alarms: f.alarms, attendees: f.attendees, free: f.free, status: (f.status || '') as Ev['status'],
    class: f.private ? 'PRIVATE' : '', timeZone: f.allDay ? '' : f.timeZone, endTimeZone: '', talkMeeting: f.meeting }
  if (f.allDay) {
    ev.start = f.startDay
    ev.end = addDays(f.endDay < f.startDay ? f.startDay : f.endDay, 1)
  } else {
    ev.start = `${f.startDay}T${f.startTime}:00`
    ev.end = `${f.endDay}T${f.endTime}:00`
  }
  return ev
}

const reminderChoices: { label: string; trigger: string }[] = [
  { label: 'At the start', trigger: 'PT0S' },
  { label: '5 minutes before', trigger: '-PT5M' },
  { label: '10 minutes before', trigger: '-PT10M' },
  { label: '15 minutes before', trigger: '-PT15M' },
  { label: '30 minutes before', trigger: '-PT30M' },
  { label: '1 hour before', trigger: '-PT1H' },
  { label: '2 hours before', trigger: '-PT2H' },
  { label: '1 day before', trigger: '-P1D' },
  { label: '2 days before', trigger: '-P2D' },
  { label: '1 week before', trigger: '-P1W' },
]

// describeTrigger writes a trigger in words ("15 minutes before").
export function describeTrigger(t: string): string {
  const known = reminderChoices.find((c) => c.trigger === t || (t === '-PT0S' && c.trigger === 'PT0S') || (t === '-PT15M' && c.trigger === t))
  if (known) return known.label
  const m = /^(-?)P(?:(\d+)W)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$/.exec(t)
  if (!m) return `At ${t}`
  // Minutes that make whole days or hours are said so (a booking page's).
  const min = !m[2] && !m[3] && !m[4] && !m[6] ? +(m[5] ?? 0) : 0
  if (min >= 60 && min % 60 === 0) return describeTrigger(`${m[1]}P${min % 1440 ? `T${min / 60}H` : `${min / 1440}D`}`)
  const parts: string[] = []
  const add = (n: string | undefined, unit: string) => { if (n && +n) parts.push(`${+n} ${unit}${+n === 1 ? '' : 's'}`) }
  add(m[2], 'week'); add(m[3], 'day'); add(m[4], 'hour'); add(m[5], 'minute'); add(m[6], 'second')
  return parts.length ? `${parts.join(' ')} ${m[1] ? 'before' : 'after'}` : 'At the start'
}

// defaultCalendar is where a new or copied event goes: one's own Personal
// calendar, else the first one that can be written.
const defaultCalendar = (cals: Collection[]) => cals.find((c) => c.uri === 'personal' && c.owned) ?? cals[0]

const partLabel: Record<string, string> = { ACCEPTED: 'Accepted', DECLINED: 'Declined', TENTATIVE: 'Maybe', 'NEEDS-ACTION': 'No answer yet', DELEGATED: 'Delegated' }

export default function Editor({ editing, tz, collections, askScope, close }: Props) {
  const writableCals = collections.filter((c) => isCalendar(c) && c.writable)
  const byId = new Map(collections.map((c) => [c.id, c]))
  const [base, setBase] = useState<Ev | null>(null)
  const [form, setForm] = useState<Form | null>(null)
  const descBox = useRef<HTMLTextAreaElement>(null)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const phone = usePhone()
  const formId = useId()
  // The form as it opened, to tell whether closing loses anything.
  const opened = useRef('')
  // Moving the object and saving edits are separate writes. Remember its
  // new path even if the second write fails, including for retries.
  const [moved, setMoved] = useState<{ calendarId: number; uri: string } | null>(null)
  const occ = editing.kind === 'open' ? { ...editing.occ, ...moved } : null
  const cal = occ ? byId.get(occ.calendarId) : undefined
  const saveError = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (error) saveError.current?.scrollIntoView({ block: 'center' })
  }, [error])
  const invitedHere = isInvitation(occ)
  // Edits begun stay when the right to make them is taken away meanwhile:
  // Save then says so, and they can still be copied.
  const begun = !!form && !!opened.current && JSON.stringify(form) !== opened.current
  const readOnly = !!occ && ((!cal?.writable && !begun) || !!occ.private || invitedHere)
  const sourceOwned = !occ || !!cal?.owned
  const owned = sourceOwned && !!form && !!byId.get(form.calendarId)?.owned
  const services = useConferences(form?.meeting ?? '', !!form && sourceOwned && !readOnly && !base?.talkMeeting && !base?.booking)
  // An occurrence can be part of a series even without its own rule.
  // Keep the user's choice if Repeat changes and let them resolve it.
  const series = !!(form?.rrule || occ?.recurring || occ?.recurrenceId)
  const external = form?.meeting === newPlugNmeet ? 'plugNmeet' : providerName(services.provider)
  const repeatError = series && external
    ? `${external} requires a single event. Choose “Does not repeat” or turn off the meeting.`
    : undefined
  const blocked = !!repeatError || (!!external && !owned) || services.unavailable

  useEffect(() => {
    if (editing.kind === 'open') {
      const o = editing.occ
      capi.event(o.calendarId, o.uri, o.recurrenceId).then((ev) => {
        const f = formOf(ev, tz)
        opened.current = JSON.stringify(f)
        setBase(ev)
        setForm(f)
      }).catch(setError)
      return
    }
    const def = defaultCalendar(writableCals)
    const s = wallAt(editing.start, tz), e = wallAt(editing.end, tz)
    const ev: Ev = { calendarId: def?.id, title: '', allDay: editing.allDay, start: '', end: '', timeZone: tz, alarms: [] }
    const f = formOf({ ...ev, start: wallString(s), end: wallString(e) }, tz)
    if (editing.allDay) {
      f.allDay = true
      f.startDay = editing.day ?? dayOf(s)
      f.endDay = addDays(editing.endDay ?? addDays(f.startDay, 1), -1)
    }
    f.timeZone = tz
    f.attendees = (editing.attendees ?? []).map((email) => ({ email, role: 'REQ-PARTICIPANT', partStat: 'NEEDS-ACTION', rsvp: true }))
    opened.current = JSON.stringify(f)
    setBase(ev)
    setForm(f)
    // Once per opening.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const set = <K extends keyof Form>(k: K, v: Form[K]) => {
    if (busy) return
    if (error instanceof ApiError) {
      if (error.code === 'calendar_time_gap' && ['allDay', 'startDay', 'endDay', 'startTime', 'endTime', 'timeZone', 'rrule'].includes(k)) setError(null)
      if (k === 'meeting' && (error.code.startsWith('conference_') || ['meeting_series_split', 'meeting_occurrence', 'meeting_detached', 'plugnmeet_series'].includes(error.code))) setError(null)
      if (['meeting_duration', 'conference_time', 'zoom_time', 'webex_time'].includes(error.code) && ['meeting', 'calendarId', 'allDay', 'startDay', 'endDay', 'startTime', 'endTime', 'timeZone'].includes(k)) setError(null)
      if (error.code === 'meeting_calendar' && (k === 'meeting' || k === 'calendarId')) setError(null)
    }
    setForm((f) => (f ? { ...f, [k]: v } : f))
  }

  const save = async (e?: FormEvent) => {
    e?.preventDefault()
    if (!form || !base || blocked || readOnly || busy) return
    const ev = evOf(form, base)
    if (!occ && !ev.rrule && !ev.allDay && ev.timeZone) {
      for (const field of ['start', 'end'] as const) {
        const wall = ev[field]
        if (wallString(wallAt(instantOf(parseWall(wall), ev.timeZone), ev.timeZone)) !== wall) {
          setError(new ApiError(422, 'calendar_time_gap', `The ${field} time is skipped when the clocks change. Choose another time.`))
          return
        }
      }
    }
    if (!form.allDay && `${form.endDay}T${form.endTime}` < `${form.startDay}T${form.startTime}`) {
      setError(new ApiError(422, 'end', 'The event ends before it starts'))
      return
    }
    if (external) {
      const problem = conferenceTimeError(ev.start, ev.end, ev.timeZone || byId.get(form.calendarId)?.timeZone || tz, services.provider === 'zoom')
      if (problem) {
        setError(new ApiError(422, 'conference_time', problem))
        return
      }
    }
    setBusy(true)
    setError(null)
    try {
      if (!occ) {
        await capi.create(form.calendarId, ev)
        toast('Event created')
      } else {
        const moving = form.calendarId !== occ.calendarId
        const recurring = occ.recurring || occ.recurrenceId || base.rrule
        let scope: Scope = 'all'
        if (moving && recurring) {
          // A move always takes the entire calendar object. Ask before
          // writing anything, even when opened on a later occurrence.
          const to = byId.get(form.calendarId)?.name
          if (!await ask(`Move every occurrence of “${base.title}” to “${to}”? Any other edits will apply to the whole series.`, 'Move series', false)) { setBusy(false); return }
        } else if (occ.recurring && occ.recurrenceId) {
          const s = await askScope('Change')
          if (!s) { setBusy(false); return }
          scope = s
          if (scope === 'this' && ev.rrule !== (base.rrule ?? '')) {
            if (!await ask('Changing the repeat rule affects every occurrence. Apply all your edits to the whole series?', 'Change series', false)) { setBusy(false); return }
            scope = 'all'
          }
        }
        const etag = base.etag || occ.etag
        let uri = occ.uri
        if (moving) {
          const result = await capi.move(occ.calendarId, uri, form.calendarId, etag)
          // The response describes the master. Keep this occurrence's
          // dates and original version for the conditional edit.
          uri = result.uri || uri
          const path = { calendarId: form.calendarId, uri }
          setMoved(path)
          opened.current = JSON.stringify(formOf({ ...base, ...path }, tz))
        }
        // A move on its own must not rewrite a series or notify invitees.
        if ((!moving && !moved) || JSON.stringify(form) !== opened.current) {
          await capi.update(form.calendarId, uri, { ...ev, calendarId: form.calendarId, uri }, scope, occ.recurrenceId, etag)
        }
        toast('Saved')
      }
      close(true)
    } catch (err) {
      setError(services.saveError(err))
      setBusy(false)
    }
  }

  const remove = async () => {
    if (!occ || !base) return
    let scope: Scope = 'all'
    if (occ.recurring && occ.recurrenceId) {
      const s = await askScope('Delete')
      if (!s) return
      scope = s
    } else if (!(await ask(`Delete “${base.title}”?`, 'Delete'))) return
    try {
      await capi.remove(occ.calendarId, occ.uri, scope, occ.recurrenceId, base.etag || occ.etag)
      toast('Deleted')
      close(true)
    } catch (err) { setError(err) }
  }

  // respond answers an invitation; for a repeating one, this occurrence
  // or the whole series (the organizer hears which).
  const respond = async (partStat: string) => {
    if (!occ) return
    let rid: string | undefined
    if (occ.recurring && occ.recurrenceId) {
      const s = await askScope('Answer', false)
      if (!s) return
      if (s === 'this') rid = occ.recurrenceId
    }
    try {
      await capi.respond(occ.calendarId, occ.uri, partStat, rid, base?.etag || occ.etag)
      toast(partStat === 'ACCEPTED' ? 'Accepted' : partStat === 'DECLINED' ? 'Declined' : 'Answered maybe')
      close(true)
    } catch (err) { setError(err) }
  }

  // copy puts a read-only event (a subscription's, a calendar shared to
  // read) into one's own calendar as a plain event of one's own: no
  // invitation, no reminders, and one occurrence of a series on its own.
  const copyTo = readOnly && !invitedHere && !occ?.private ? defaultCalendar(writableCals) : undefined
  const copy = async () => {
    if (!form || !base || !copyTo) return
    const ev = evOf(form, base)
    try {
      await capi.create(copyTo.id, {
        title: ev.title, allDay: ev.allDay, start: ev.start, end: ev.end, timeZone: ev.timeZone, location: ev.location,
        description: ev.description, url: ev.url, free: ev.free, rrule: occ?.recurrenceId ? '' : ev.rrule,
      })
      toast(`Copied to ${copyTo.name}`)
      close(true)
    } catch (err) { setError(err) }
  }

  // Closing loses typed changes only after a yes.
  const guard = (): true | Promise<boolean> => {
    if (busy) return Promise.resolve(false)
    if (readOnly || !form || JSON.stringify(form) === opened.current) return true
    return ask(moved ? `Discard your unsaved changes? The event stays in “${cal?.name}”.` : 'Discard your changes to this event?', 'Discard')
  }
  const conflict = error instanceof ApiError && error.status === 412
  const meetingSplit = error instanceof ApiError && error.code === 'meeting_series_split'
  const dismiss = () => close(!!moved || conflict)

  const title = editing.kind === 'new' ? 'New event' : !readOnly ? 'Edit event' : phone && base ? base.title : 'Event'
  return (
    <Dialog open title={title} onClose={dismiss} wide page={readOnly ? 'back' : 'close'} guard={guard}
      action={!readOnly && form && <Button kind="primary" type="submit" form={formId} busy={busy} disabled={blocked}>Save</Button>}>
      {!form || !base ? (error ? <ErrorText error={error} /> : <Loading />) : (
        <>
          {occ?.myPartStat && base.status !== 'CANCELLED' && <Invite partStat={occ.myPartStat} organizer={base.organizer} respond={respond} />}
          {readOnly ? <Details ev={base} f={form} tz={tz} cal={cal} /> : (
            <form id={formId} className="stack ed" onSubmit={save} aria-busy={busy}>
              <fieldset disabled={busy} className="stack ed-fields">
                <Field label="Title" value={form.title} onChange={(e) => set('title', e.target.value)} autoFocus={editing.kind === 'new'} maxLength={1000} placeholder="Untitled event" />
                <When f={form} set={set} tz={tz} fresh={editing.kind === 'new'} />
                <Repeat f={form} set={set} error={repeatError} />
                <div className="ed-row">
                  <div className="field">
                    <label htmlFor="ed-cal">Calendar</label>
                    <CalendarPick id="ed-cal" value={form.calendarId} cals={writableCals} onChange={(v) => set('calendarId', v)} />
                  </div>
                  <div className="field">
                    <label htmlFor="ed-busy">Show as</label>
                    <select id="ed-busy" value={form.free ? 'free' : 'busy'} onChange={(e) => set('free', e.target.value === 'free')}>
                      <option value="busy">Busy</option>
                      <option value="free">Free</option>
                    </select>
                  </div>
                </div>
                <Field label="Location" value={form.location} onChange={(e) => set('location', e.target.value)} maxLength={2000} />
                {base.booking ? (
                  <div className="ed-booked">
                    <span className="muted">{base.talkMeeting ? 'This meeting link stays with the booking.' : 'The appointment type is set on the booking page.'}</span>
                    <BookedMeeting token={base.talkMeeting} url={base.url} end={endOf(base, tz)} />
                  </div>
                ) : <Meeting f={form} set={set} saved={base.talkMeeting ?? ''} series={series} owned={owned} services={services} />}
                {external && !owned && <span className="error-text" role="alert">Choose a calendar you own or remove the external meeting.</span>}
                <div className="field">
                  <div className="field-head">
                    <label htmlFor="ed-desc">Description</label>
                    <DictateButton small target={descBox} />
                  </div>
                  <textarea ref={descBox} id="ed-desc" rows={3} value={form.description} onChange={(e) => set('description', e.target.value)} maxLength={100000} />
                </div>
                <Reminders f={form} set={set} />
                <Attendees f={form} set={set} tz={tz} />
                <div className="ed-row ed-checks">
                  <label className="check"><input type="checkbox" checked={form.private} onChange={(e) => set('private', e.target.checked)} /> Private (others see only "Busy")</label>
                  <label className="check"><input type="checkbox" checked={form.status === 'TENTATIVE'} onChange={(e) => set('status', e.target.checked ? 'TENTATIVE' : '')} /> Tentative</label>
                  {editing.kind === 'open' && <label className="check"><input type="checkbox" checked={form.status === 'CANCELLED'} onChange={(e) => set('status', e.target.checked ? 'CANCELLED' : '')} /> Cancelled</label>}
                </div>
              </fieldset>
              {!!error && <div ref={saveError}>
                {moved && <p role="status">The event moved to “{cal?.name}”. Your other changes haven’t been saved.</p>}
                {conflict ? <div className="error-text" role="alert">This event changed elsewhere. Copy the edits you want to keep, then close and reopen the event.</div>
                  : meetingSplit ? <div className="error-text" role="alert">
                    This meeting link can’t belong to two series. Save again and choose “All events” to keep it.{' '}
                    {base.talkMeeting && form.meeting
                      ? 'To split the series, turn off “Keep meeting link” and choose “This and following”.'
                      : 'To split the series, remove the shared meeting link from the other occurrences first.'}
                  </div>
                  : <ErrorText error={error} />}
              </div>}
              <div className="actions ed-actions">
                {editing.kind === 'open' && <Button kind="danger" type="button" icon="trash" disabled={busy} onClick={() => void remove()}>Delete</Button>}
                <span className="spacer" />
                {/* On a phone Close and Save are in the bar on top. */}
                {!phone && <Button type="button" disabled={busy} onClick={async () => { if (await guard()) dismiss() }}>Cancel</Button>}
                {!phone && <Button kind="primary" type="submit" busy={busy} disabled={blocked}>Save</Button>}
              </div>
            </form>
          )}
          {readOnly && <ErrorText error={error} />}
          {copyTo && (
            <div className="actions ed-actions">
              <Button icon="calendarPlus" onClick={() => void copy()}>Copy to my calendar</Button>
            </div>
          )}
          {readOnly && invitedHere && cal?.writable && (
            <div className="actions ed-actions">
              <Button kind="danger" type="button" icon="trash" onClick={() => void remove()}>Remove from calendar</Button>
              <span className="spacer" />
              <Button onClick={() => close(false)}>Close</Button>
            </div>
          )}
        </>
      )}
    </Dialog>
  )
}

function Invite({ partStat, organizer, respond }: { partStat: string; organizer?: Attendee; respond: (p: string) => void }) {
  return (
    <div className="invite-bar" role="group" aria-label="Your answer">
      <span>{organizer ? <>Invitation from <Who a={organizer} strong /></> : 'Invitation'}
        {partStat !== 'NEEDS-ACTION' && <> · {partLabel[partStat] ?? partStat}</>}</span>
      <div className="invite-actions">
        <Button kind={partStat === 'ACCEPTED' ? 'primary' : 'secondary'} onClick={() => respond('ACCEPTED')}>Accept</Button>
        <Button kind={partStat === 'TENTATIVE' ? 'primary' : 'secondary'} onClick={() => respond('TENTATIVE')}>Maybe</Button>
        <Button kind={partStat === 'DECLINED' ? 'primary' : 'secondary'} onClick={() => respond('DECLINED')}>Decline</Button>
      </div>
    </div>
  )
}

// Details is a read-only event.
function Details({ ev, f, tz, cal }: { ev: Ev; f: Form; tz: string; cal?: Collection }) {
  const when = useMemo(() => {
    if (f.allDay) {
      const one = f.startDay === f.endDay
      const d = (x: string) => format(Date.UTC(+x.slice(0, 4), +x.slice(5, 7) - 1, +x.slice(8, 10), 12), 'UTC', { weekday: 'short', day: 'numeric', month: 'long', year: 'numeric' })
      return one ? `${d(f.startDay)}, all day` : `${d(f.startDay)} – ${d(f.endDay)}`
    }
    const z = zoneOrDisplay(ev.timeZone, tz)
    const s = instantOf(parseWall(ev.start), z), e = instantOf(parseWall(ev.end), zoneOrDisplay(ev.endTimeZone || ev.timeZone, tz))
    const [from, to] = [s, e].map((x) => format(x, tz, { weekday: 'short', day: 'numeric', month: 'long', year: 'numeric' }))
    return `${from}, ${time(s, tz)} – ${from === to ? '' : `${to}, `}${time(e, tz)}`
  }, [ev, f, tz])
  return (
    <div className="stack ed-details">
      <h3 className="ed-title">{ev.title}</h3>
      {ev.status === 'CANCELLED' && <p role="status"><strong>Cancelled</strong></p>}
      <p><Icon name="clock" size={16} /> {when}</p>
      {ev.rrule && <p><Icon name="restore" size={16} /> {describeRule(ev.rrule, ruleZone(f))}</p>}
      {ev.location && <p><Icon name="home" size={16} /> {ev.location}</p>}
      {ev.booking ? <BookedMeeting token={ev.talkMeeting} url={ev.url} end={endOf(ev, tz)} />
        : ev.talkMeeting && <p><JoinMeeting token={ev.talkMeeting} ev={ev} /></p>}
      {cal && <p><span className="cal-dot" style={{ background: cal.color || '#0082c9' }} aria-hidden /> {cal.name}{cal.owned ? '' : ` (${cal.owner})`}</p>}
      {ev.description && <p className="ed-desc">{ev.description}</p>}
      {(ev.attendees ?? []).length > 0 && (
        <ul className="att-list">
          {ev.organizer && <li><Who a={ev.organizer} /><Badge tone="accent">Organizer</Badge></li>}
          {(ev.attendees ?? []).filter((a) => a.email.toLowerCase() !== ev.organizer?.email.toLowerCase()).map((a) => <li key={a.email}><Who a={a} /><Badge>{partLabel[a.partStat ?? ''] ?? 'No answer yet'}</Badge></li>)}
        </ul>
      )}
    </div>
  )
}

type Set = <K extends keyof Form>(k: K, v: Form[K]) => void

// All services share one field. An existing token is opaque and can
// still be kept or removed when creating new meetings is unavailable.
function Meeting({ f, set, saved, series, owned, services }: {
  f: Form; set: Set; saved: string; series: boolean; owned: boolean; services: ReturnType<typeof useConferences>
}) {
  const restriction = !owned ? 'Your calendars only' : series ? 'Single events only' : ''
  const row = (label: string, value: string, disabled = false) => (
    <div className="ed-meeting">
      <span className="ed-meeting-label">{label}{disabled && <span className="muted"> ({restriction.toLowerCase()})</span>}</span>
      {saved && f.meeting === saved && <JoinMeeting token={saved} ev={f} />}
      <Switch label={label} checked={f.meeting === value} disabled={disabled} onChange={(on) => set('meeting', on ? value : '')} />
    </div>
  )
  // With any service set up that records, the list is asked for, whichever
  // of them the meeting was held with.
  const recorded = currentBoot()?.talkRecording === true || currentBoot()?.plugNmeet === true || services.options.some((o) => o.provider === 'bigbluebutton')
  if (saved) return (
    <>
      {row('Keep meeting link', saved)}
      {!f.meeting && <span className="muted" role="status">Saving removes the meeting link from this event.</span>}
      {owned && recorded && <MeetingRecordings token={saved} />}
    </>
  )
  const boot = currentBoot()
  const talk = boot?.talkMeetings === true
  const plug = boot?.plugNmeet === true
  const choices = <><ConferenceOptions services={services} />{plug && <option value={newPlugNmeet}>plugNmeet</option>}</>
  if (plug || services.options.length || services.provider) return (
    <div className="field">
      <label htmlFor="ed-provider">Video meeting</label>
      <select id="ed-provider" value={f.meeting} onChange={(e) => set('meeting', e.target.value)}>
        <option value="">None</option>
        {talk && <option value="new">Hearth Talk</option>}
        {restriction ? <optgroup label={restriction} disabled>{choices}</optgroup> : choices}
      </select>
      {services.unavailable && !services.loading && !services.replacement && <span className="muted" role="status">Choose another meeting service or None.</span>}
      <ConferenceStatus services={services} />
    </div>
  )
  return (
    <>
      {talk && row('Add Talk meeting', 'new')}
      <ConferenceStatus services={services} />
    </>
  )
}

// MeetingRecordings links the organiser's recordings of the event's
// plugNmeet or BigBlueButton meeting, saved in their Files. Nothing shows without one; the
// list is asked for only for an event that has a meeting.
function MeetingRecordings({ token }: { token: string }) {
  const [list, setList] = useState<Schemas['Saved'][]>([])
  useEffect(() => {
    let live = true
    api<Schemas['MeetRecordingsOutputBody']>('GET', `/talk/meet/${encodeURIComponent(token)}/recordings`)
      .then((r) => { if (live) setList(r.recordings ?? []) })
      .catch(() => undefined)
    return () => { live = false }
  }, [token])
  if (!list.length) return null
  return (
    <div className="field">
      <span className="ed-meeting-label">Recordings</span>
      <ul className="ed-recordings">
        {list.map((r) => (
          <li key={r.file}><a href={`/files/id/${r.file}`} target="_blank" rel="noopener"><Icon name="film" size={16} />{r.name}</a></li>
        ))}
      </ul>
    </div>
  )
}

// JoinMeeting opens a meeting's page in a tab of its own, so the call
// does not take the calendar's place. The event's own text says at which
// of its two addresses.
function JoinMeeting({ token, ev }: { token: string; ev: { url?: string; location?: string; description?: string } }) {
  const elsewhere = [ev.url, ev.location, ev.description].some((s) => s?.includes(`/join/${token}`))
  return (
    <a className="btn btn-secondary" href={`/${elsewhere ? 'join' : 'meet'}/${encodeURIComponent(token)}`} target="_blank" rel="noopener">
      <Icon name="video" size={18} /><span>Join</span>
    </a>
  )
}

// When holds the dates and times, all-day and the time zone. Moving the
// start keeps the length.
function When({ f, set, tz, fresh }: { f: Form; set: Set; tz: string; fresh: boolean }) {
  const [zones, setZones] = useState(false)
  const id = useId()
  const lengthMin = () => {
    const a = Date.parse(`${f.startDay}T${f.startTime}:00Z`), b = Date.parse(`${f.endDay}T${f.endTime}:00Z`)
    return Math.max(0, (b - a) / 60000)
  }
  const moveStart = (day: string, t: string) => {
    // A new event's "every week on Monday" follows its day (the server
    // moves the rule of an event that is there already).
    if (fresh && day !== f.startDay) set('rrule', presetOn(f.rrule, f.startDay, day))
    if (f.allDay) {
      const len = daysBetween(f.startDay, f.endDay)
      set('startDay', day)
      set('endDay', addDays(day, Math.max(0, len)))
      return
    }
    const len = lengthMin()
    const end = new Date(Date.parse(`${day}T${t}:00Z`) + len * 60000)
    set('startDay', day)
    set('startTime', t)
    set('endDay', end.toISOString().slice(0, 10))
    set('endTime', end.toISOString().slice(11, 16))
  }
  return (
    <div className="stack ed-when">
      <div className="field-pair ed-times">
        <div className="field">
          <label htmlFor={id + 's'}>Starts</label>
          <div className="dt">
            <input id={id + 's'} type="date" required value={f.startDay} onChange={(e) => e.target.value && moveStart(e.target.value, f.startTime)} />
            {!f.allDay && <input type="time" aria-label="Start time" required step={300} value={f.startTime} onChange={(e) => e.target.value && moveStart(f.startDay, e.target.value)} />}
          </div>
        </div>
        <div className="field">
          <label htmlFor={id + 'e'}>Ends</label>
          <div className="dt">
            <input id={id + 'e'} type="date" required min={f.startDay} value={f.endDay} onChange={(e) => e.target.value && set('endDay', e.target.value)} />
            {!f.allDay && <input type="time" aria-label="End time" required step={300} value={f.endTime} onChange={(e) => e.target.value && set('endTime', e.target.value)} />}
          </div>
        </div>
      </div>
      <div className="ed-row ed-checks">
        <label className="check"><input type="checkbox" checked={f.allDay} onChange={(e) => set('allDay', e.target.checked)} /> All day</label>
        {!f.allDay && (
          <button type="button" className="link ed-zone" onClick={() => setZones((z) => !z)} aria-expanded={zones}>
            <Icon name="clock" size={14} /> {f.timeZone ? f.timeZone.replace(/_/g, ' ') : 'Floating time'}{f.timeZone && f.timeZone !== tz ? ' (not yours)' : ''}
          </button>
        )}
      </div>
      {zones && !f.allDay && (
        <div className="field">
          <label htmlFor={id + 'z'}>Time zone</label>
          <select id={id + 'z'} value={f.timeZone} onChange={(e) => set('timeZone', e.target.value)}>
            <option value="">Floating (the same clock time everywhere)</option>
            {allZones().map((z) => <option key={z} value={z}>{z.replace(/_/g, ' ')}</option>)}
            {f.timeZone && !validZone(f.timeZone) && <option value={f.timeZone}>{f.timeZone}</option>}
          </select>
        </div>
      )}
    </div>
  )
}

// ruleZone is the zone the last day of an event's repeats is read in.
const ruleZone = (f: Form) => (f.allDay ? 'UTC' : zoneOrDisplay(f.timeZone, 'UTC'))

// Repeat chooses a rule: none, a common one, or a custom form.
function Repeat({ f, set, error }: { f: Form; set: Set; error?: string }) {
  const list = presets(f.startDay)
  const preset = list.find((p) => p.rule === f.rrule)
  const [chosen, setCustom] = useState(!!f.rrule && !preset)
  // A rule for another day than the start's is none of the choices.
  const custom = chosen || (!!f.rrule && !preset)
  const zone = ruleZone(f)
  const rule: Rule = parseRule(f.rrule, zone) ?? { freq: 'WEEKLY', interval: 1, byDay: [] }
  const editRule = (r: Partial<Rule>) => set('rrule', ruleString({ ...rule, ...r }, f.allDay ? null : f.timeZone && zone))
  const id = useId()
  const ends = rule.count ? 'count' : rule.until ? 'until' : 'never'
  return (
    <div className="stack ed-repeat">
      <div className="field">
        <label htmlFor={id}>Repeat</label>
        <select id={id} aria-invalid={error ? true : undefined} aria-describedby={error ? id + '-error' : undefined}
          value={custom ? 'custom' : f.rrule || 'none'} onChange={(e) => {
            const v = e.target.value
            if (v === 'custom') {
              setCustom(true)
              if (!f.rrule) set('rrule', `FREQ=WEEKLY;BYDAY=${DAYS[(new Date(f.startDay + 'T12:00:00Z').getUTCDay() + 6) % 7]}`)
            } else {
              setCustom(false)
              set('rrule', v === 'none' ? '' : v)
            }
          }}>
          <option value="none">Does not repeat</option>
          {list.map((p) => <option key={p.rule} value={p.rule}>{p.label}</option>)}
          <option value="custom">{custom ? describeRule(f.rrule, zone) : 'Custom…'}</option>
        </select>
        {error && <div id={id + '-error'} className="field-error" role="alert">{error}</div>}
      </div>
      {custom && parseRule(f.rrule) && (
        <div className="ed-custom">
          <div className="ed-row">
            <span>Every</span>
            <input type="number" min={1} max={999} aria-label="Interval" value={rule.interval} onChange={(e) => editRule({ interval: Math.max(1, +e.target.value || 1) })} />
            <select aria-label="Unit" value={rule.freq} onChange={(e) => editRule({ freq: e.target.value as Freq, byDay: e.target.value === 'WEEKLY' ? rule.byDay.filter((d) => d.length === 2) : [], byMonthDay: undefined })}>
              <option value="DAILY">{rule.interval > 1 ? 'days' : 'day'}</option>
              <option value="WEEKLY">{rule.interval > 1 ? 'weeks' : 'week'}</option>
              <option value="MONTHLY">{rule.interval > 1 ? 'months' : 'month'}</option>
              <option value="YEARLY">{rule.interval > 1 ? 'years' : 'year'}</option>
            </select>
          </div>
          {rule.freq === 'WEEKLY' && (
            <div className="weekdays" role="group" aria-label="On days">
              {DAYS.map((d) => (
                <button key={d} type="button" aria-pressed={rule.byDay.includes(d)} onClick={() => {
                  const next = rule.byDay.includes(d) ? rule.byDay.filter((x) => x !== d) : DAYS.filter((x) => x === d || rule.byDay.includes(x))
                  editRule({ byDay: next })
                }}>{d.slice(0, 2)}</button>
              ))}
            </div>
          )}
          {rule.freq === 'MONTHLY' && (
            <select aria-label="On" value={rule.byDay[0] ? 'weekday' : 'date'} onChange={(e) => editRule(e.target.value === 'weekday' ? { byDay: [nthWeekdayOf(f.startDay).code], byMonthDay: undefined } : { byDay: [] })}>
              <option value="date">On day {+f.startDay.slice(8, 10)}</option>
              <option value="weekday">On the same weekday ({describeRule(`FREQ=MONTHLY;BYDAY=${nthWeekdayOf(f.startDay).code}`).replace('Monthly on the ', '')})</option>
            </select>
          )}
          <div className="ed-row">
            <span>Ends</span>
            <select aria-label="Ends" value={ends} onChange={(e) => editRule(e.target.value === 'never' ? { count: undefined, until: undefined }
              : e.target.value === 'count' ? { count: 10, until: undefined } : { count: undefined, until: addDays(f.startDay, 30) })}>
              <option value="never">Never</option>
              <option value="until">On a date</option>
              <option value="count">After a number of times</option>
            </select>
            {ends === 'until' && <input type="date" aria-label="Last day" min={f.startDay} value={rule.until} onChange={(e) => e.target.value && editRule({ until: e.target.value })} />}
            {ends === 'count' && <input type="number" aria-label="Times" min={1} max={9999} value={rule.count} onChange={(e) => editRule({ count: Math.max(1, +e.target.value || 1) })} />}
          </div>
          <p className="muted">{describeRule(f.rrule, zone)}</p>
        </div>
      )}
    </div>
  )
}

function Reminders({ f, set }: { f: Form; set: Set }) {
  const id = useId()
  return (
    <div className="field">
      <span className="label" id={id}>Reminders</span>
      <ul className="rem-list" aria-labelledby={id}>
        {f.alarms.map((a, i) => (
          <li key={i}>
            <span>{describeTrigger(a.trigger)}{a.relatedEnd ? ' the end' : ''}</span>
            <select aria-label="How" value={a.action} onChange={(e) => set('alarms', f.alarms.map((x, j) => (j === i ? { ...x, action: e.target.value as Alarm['action'] } : x)))}>
              <option value="DISPLAY">Notification</option>
              <option value="EMAIL">Email</option>
              {a.action === 'AUDIO' && <option value="AUDIO">Sound</option>}
            </select>
            <IconButton icon="x" label="Remove reminder" onClick={() => set('alarms', f.alarms.filter((_, j) => j !== i))} />
          </li>
        ))}
      </ul>
      <select aria-label="Add a reminder" value="" onChange={(e) => e.target.value && set('alarms', [...f.alarms, { action: 'DISPLAY', trigger: e.target.value }])}>
        <option value="">Add a reminder…</option>
        {reminderChoices.map((c) => <option key={c.trigger} value={c.trigger}>{c.label}</option>)}
      </select>
    </div>
  )
}

// Attendees: people to invite (accounts here and contacts suggested), their
// answers, and their busy times beside the event's.
function Attendees({ f, set, tz }: { f: Form; set: Set; tz: string }) {
  const [q, setQ] = useState('')
  const [found, setFound] = useState<Suggestion[]>([])
  const [showBusy, setShowBusy] = useState(false)
  const id = useId()
  useEffect(() => {
    const term = q.trim()
    if (term.length < 2) return
    let active = true
    const t = setTimeout(() => {
      capi.suggest(term).then((people) => { if (active) setFound(people) }).catch(() => {})
    }, 150)
    return () => { active = false; clearTimeout(t) }
  }, [q])
  const address = /^[^@\s]+@[^@\s]+\.[^@\s]+$/
  const add = (email: string, name = '') => {
    email = email.trim()
    if (!address.test(email) || f.attendees.some((a) => a.email.toLowerCase() === email.toLowerCase())) return
    set('attendees', [...f.attendees, { email, name, role: 'REQ-PARTICIPANT', partStat: 'NEEDS-ACTION', rsvp: true }])
    setQ('')
    setFound([])
  }
  // A typed address takes precedence over a partial search match.
  const typed = q.trim()
  const addTyped = () => {
    const choice = address.test(typed) ? found.find((p) => p.email.toLowerCase() === typed.toLowerCase()) : found[0]
    add(choice?.email ?? typed, choice?.name)
  }
  return (
    <div className="field att">
      <label htmlFor={id}>Attendees</label>
      <div className="att-add">
        <input id={id} type="search" autoComplete="off" placeholder="Name or email" value={q} onChange={(e) => { setQ(e.target.value); setFound([]) }}
          onKeyDown={(e) => {
            if (e.key !== 'Enter' || e.nativeEvent.isComposing) return
            e.preventDefault()
            addTyped()
          }}
          // Left for Save, a whole address is invited too; not for the list under it.
          // Pressed with the mouse, Save would move away under it as the list
          // grows: then once the button is let go.
          onBlur={(e) => {
            if (!address.test(typed) || e.currentTarget.parentElement?.contains(e.relatedTarget)) return
            if (e.relatedTarget?.matches(':active')) window.addEventListener('mouseup', addTyped, { once: true, capture: true })
            else addTyped()
          }} />
        {found.length > 0 && (
          <ul className="share-found" role="listbox" onMouseDown={(e) => e.preventDefault()}>
            {found.map((s) => (
              <li key={s.email}><button type="button" onClick={() => add(s.email, s.name)}>
                <Icon name={s.from === 'user' ? 'user' : 'users'} size={18} /><span>{s.name || s.email}</span><span className="muted">{s.email}</span>
              </button></li>
            ))}
          </ul>
        )}
      </div>
      {f.attendees.length > 0 && (
        <>
          <ul className="att-list">
            {f.attendees.map((a) => (
              <li key={a.email}>
                <Who a={a} detail />
                <Badge tone={a.partStat === 'ACCEPTED' ? 'ok' : a.partStat === 'DECLINED' ? 'warn' : 'neutral'}>{partLabel[a.partStat ?? ''] ?? 'No answer yet'}</Badge>
                <label className="check small"><input type="checkbox" checked={a.role === 'OPT-PARTICIPANT'}
                  onChange={(e) => set('attendees', f.attendees.map((x) => (x === a ? { ...x, role: e.target.checked ? 'OPT-PARTICIPANT' : 'REQ-PARTICIPANT' } : x)))} /> Optional</label>
                <IconButton icon="x" label={`Remove ${a.name || a.email}`} onClick={() => set('attendees', f.attendees.filter((x) => x !== a))} />
              </li>
            ))}
          </ul>
          {!f.allDay && <button type="button" className="link" onClick={() => setShowBusy((b) => !b)} aria-expanded={showBusy}>{showBusy ? 'Hide busy times' : 'Show busy times'}</button>}
          {showBusy && !f.allDay && <FreeBusy f={f} set={set} tz={tz} />}
        </>
      )}
    </div>
  )
}

// FreeBusy shows each attendee's busy times on the event's day, 07:00 to
// 21:00, with the event's own slot; a click on a free spot moves it there.
function FreeBusy({ f, set, tz }: { f: Form; set: Set; tz: string }) {
  const zone = zoneOrDisplay(f.timeZone, tz)
  // Midnight and 07:00 can have different UTC offsets on the same day.
  const { from, to } = useMemo(() => {
    const day = parseWall(f.startDay)
    return { from: instantOf({ ...day, h: 7 }, zone), to: instantOf({ ...day, h: 21 }, zone) }
  }, [f.startDay, zone])
  const [rows, setRows] = useState<{ email: string; known: boolean; busy: Busy[] }[] | null | false>(null)
  const [attempt, setAttempt] = useState(0)
  const emails = f.attendees.map((a) => a.email).join(',')
  useEffect(() => {
    let active = true
    setRows(null)
    capi.freeBusy(emails.split(','), from, to).then(
      (result) => { if (active) setRows(result) },
      () => { if (active) setRows(false) },
    )
    return () => { active = false }
  }, [emails, from, to, attempt])
  const s = instantOf(parseWall(`${f.startDay}T${f.startTime}:00`), zone)
  const e = instantOf(parseWall(`${f.endDay}T${f.endTime}:00`), zone)
  const pct = (t: number) => `${Math.max(0, Math.min(100, ((t - from) / (to - from)) * 100))}%`
  const len = e - s
  const pick = (ev: React.MouseEvent<HTMLDivElement>) => {
    const r = ev.currentTarget.getBoundingClientRect()
    take(from + Math.round((((ev.clientX - r.left) / r.width) * (to - from)) / 900_000) * 900_000)
  }
  if (rows === false) return (
    <div role="alert">Couldn’t load busy times. <button className="link" type="button" onClick={() => setAttempt((n) => n + 1)}>Try again</button></div>
  )
  if (!rows) return <Loading />
  const known = rows.filter((r) => r.known)
  const free = suggest(known.flatMap((r) => r.busy), from + 3600_000, to - 3 * 3600_000, len, s)
  const take = (t: number) => {
    const ws = wallAt(t, zone), we = wallAt(t + len, zone)
    set('startDay', dayOf(ws)); set('startTime', hhmm(ws)); set('endDay', dayOf(we)); set('endTime', hhmm(we))
  }
  return (
    <div className="fb" aria-label="Busy times">
      {known.length > 0 && (
        <div className="fb-suggest">
          <span className="muted">{known.length < rows.length
            ? (free.length ? 'Free for attendees with known availability' : 'No shared time for attendees with known availability')
            : (free.length ? 'Free for everyone' : 'No time free for everyone this day')}</span>
          {free.map((t) => <button key={t} type="button" className="badge badge-accent fb-pick" onClick={() => take(t)}>{time(t, zone)}</button>)}
        </div>
      )}
      <div className="fb-scale" aria-hidden>
        {[7, 9, 11, 13, 15, 17, 19].map((h) => <span key={h} style={{ left: pct(from + (h - 7) * 3600_000) }}>{h}:00</span>)}
      </div>
      {rows.map((r) => (
        <div key={r.email} className="fb-row">
          <span className="fb-who" title={r.email}>{f.attendees.find((a) => a.email === r.email)?.name || r.email}</span>
          <div className="fb-track" onClick={pick} role="presentation">
            {!r.known && <span className="fb-unknown">Not on this server</span>}
            {r.busy.map((b, i) => <span key={i} className={`fb-busy${b.type !== 'BUSY' ? ' tentative' : ''}`} style={{ left: pct(Date.parse(b.start)), width: `calc(${pct(Date.parse(b.end))} - ${pct(Date.parse(b.start))})` }} />)}
            <span className="fb-slot" style={{ left: pct(s), width: `calc(${pct(e)} - ${pct(s)})` }} />
          </div>
        </div>
      ))}
    </div>
  )
}

function CalendarPick({ id, value, cals, onChange }: { id: string; value: number; cals: Collection[]; onChange: (v: number) => void }) {
  const c = cals.find((x) => x.id === value)
  return (
    <div className="cal-pick">
      <span className="cal-dot" style={{ background: c?.color || '#0082c9', color: textOn(c?.color || '#0082c9') }} aria-hidden />
      <select id={id} value={value} onChange={(e) => onChange(+e.target.value)}>
        {cals.map((x) => <option key={x.id} value={x.id}>{x.name}{x.owned ? '' : ` (${x.owner})`}</option>)}
      </select>
    </div>
  )
}

// personFor is the card of an attendee: their contact when there is one
// (photo, phone, organisation), else what the invitation says.
function personFor(a: Attendee): () => Promise<Person> {
  return async () => (await lookupPerson(a.email)) ?? { name: a.name || a.email, email: a.email }
}

// Who is an attendee's name with their person card on hover or focus.
function Who({ a, detail, strong }: { a: Attendee; detail?: boolean; strong?: boolean }) {
  const name = a.name || a.email
  return (
    <span className="att-name">
      <PersonHover person={personFor(a)}>
        <span tabIndex={0} className="att-who">{strong ? <strong>{name}</strong> : name}</span>
      </PersonHover>
      {detail && a.name && <span className="muted"> {a.email}</span>}
      {a.kind === 'ROOM' && <span className="muted"> (room)</span>}
      {a.kind === 'RESOURCE' && <span className="muted"> (resource)</span>}
    </span>
  )
}

// suggest finds up to three start times in [from, to) when no one is busy
// for len, on the quarter hour, nearest the current start first.
export function suggest(busy: Busy[], from: number, to: number, len: number, near: number): number[] {
  const spans = busy.map((b) => [Date.parse(b.start), Date.parse(b.end)])
  const free: number[] = []
  for (let t = Math.ceil(from / 900_000) * 900_000; t < to; t += 900_000) {
    if (!spans.some(([a, b]) => a < t + len && b > t)) free.push(t)
  }
  const picked: number[] = []
  for (const t of free.sort((a, b) => Math.abs(a - near) - Math.abs(b - near))) {
    if (picked.length < 3 && picked.every((x) => Math.abs(x - t) >= len)) picked.push(t)
  }
  return picked.sort((a, b) => a - b)
}
