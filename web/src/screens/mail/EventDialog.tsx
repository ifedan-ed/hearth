// "Add to calendar": an event the message describes (core/eventHints.ts),
// checked and saved by the person into Hearth Calendar through its own
// API. Nothing is added by itself. A deadline ("expires on ...") is saved
// as a task due then, or as a reminder (a moment in the calendar with a
// notification), as the person picks; never as a one-hour event.
import { useEffect, useState, type FormEvent } from 'react'
import { capi, type Collection } from '../calendar/capi'
import { instantOf, parseWall } from '../calendar/tz'
import { tapi } from '../tasks/tapi'
import { Button, Dialog, ErrorText, Field } from '../../ui/ui'
import type { EventHint } from './core/eventHints'
import { showSuccess } from './core/toast'

/** The day after a YYYY-MM-DD date: the last day is in the event, and all-day ends are stored as the day after it. */
function nextDay(day: string): string {
  const d = new Date(`${day}T12:00:00Z`)
  d.setUTCDate(d.getUTCDate() + 1)
  return d.toISOString().slice(0, 10)
}

type As = 'event' | 'task' | 'reminder'
type List = { id: number, name: string, writable: boolean }

export default function EventDialog({ hint, onClose, onSaved }: { hint: EventHint, onClose: () => void, onSaved?: () => void }) {
  const deadline = hint.kind === 'deadline'
  const [as, setAs] = useState<As>(deadline ? 'task' : 'event')
  const [title, setTitle] = useState(hint.title)
  const [allDay, setAllDay] = useState(hint.allDay)
  const [start, setStart] = useState(hint.start)
  const [end, setEnd] = useState(hint.end)
  // A meeting link goes in as the place when the message names none.
  const [location, setLocation] = useState(hint.location || hint.url || '')
  const [calendars, setCalendars] = useState<Collection[]>([])
  const [calendar, setCalendar] = useState(0)
  const [lists, setLists] = useState<List[]>([])
  const [list, setList] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    capi.collections().then((all) => {
      const cals = all.filter((c) => c.kind === 'calendar' && c.writable && c.components.includes('VEVENT'))
      setCalendars(cals)
      setCalendar(cals[0]?.id ?? 0)
    }, setError)
    if (deadline) {
      tapi.lists().then((all) => {
        const ls = all.filter((c) => c.writable)
        setLists(ls)
        setList(ls[0]?.id ?? 0)
      }, setError)
    }
  }, [deadline])
  const toggleAllDay = () => {
    const next = !allDay
    setAllDay(next)
    setStart(next ? start.slice(0, 10) : `${start.slice(0, 10)}T09:00`)
    setEnd(next ? end.slice(0, 10) : `${end.slice(0, 10)}T10:00`)
  }
  const save = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      let where: string | undefined
      if (as === 'task') {
        // Due at that moment: the wall time in the message's zone, as an instant.
        const due = new Date(instantOf(parseWall(`${start}:00`), hint.timezone)).toISOString().replace(/\.000Z$/, 'Z')
        await tapi.create(list, { summary: title, due, ...(hint.url ? { description: hint.url } : {}) })
        where = lists.find((l) => l.id === list)?.name
      } else {
        const base = { title, location, ...(hint.uid ? { uid: hint.uid } : {}), ...(hint.url ? { url: hint.url } : {}) }
        const at = `${start}:00`
        await capi.create(calendar, as === 'reminder'
          ? { ...base, start: at, end: at, timeZone: hint.timezone, alarms: [{ action: 'DISPLAY', trigger: 'PT0S' }] }
          : allDay
            ? { ...base, allDay: true, start: start.slice(0, 10), end: nextDay((end > start ? end : start).slice(0, 10)) }
            : { ...base, start: at, end: `${end}:00`, timeZone: hint.timezone })
        where = calendars.find((c) => c.id === calendar)?.name
      }
      showSuccess(where ? `Added to ${where}` : 'Added')
      onSaved?.()
      onClose()
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  const kind = allDay ? 'date' : 'datetime-local'
  return (
    <Dialog open title={deadline ? 'Remind me' : 'Add to calendar'} onClose={onClose}>
      <form className="stack" onSubmit={save}>
        {deadline && (
          <fieldset className="choice">
            <legend className="sr-only">Save as</legend>
            <label><input type="radio" name="mail-event-as" checked={as === 'task'} onChange={() => setAs('task')} /> Task</label>
            <label><input type="radio" name="mail-event-as" checked={as === 'reminder'} onChange={() => setAs('reminder')} /> Reminder</label>
          </fieldset>
        )}
        <Field label="Title" value={title} required onChange={(e) => setTitle(e.target.value)} />
        {!deadline && <label className="mail-check"><input type="checkbox" checked={allDay} onChange={toggleAllDay} /> All day</label>}
        {deadline
          ? <Field label={as === 'task' ? 'Due' : 'When'} type="datetime-local" value={start} required onChange={(e) => { setStart(e.target.value); setEnd(e.target.value) }} />
          : (
            <div className="field-pair">
              <Field label="Starts" type={kind} value={start} required onChange={(e) => setStart(e.target.value)} />
              <Field label="Ends" type={kind} value={end} required onChange={(e) => setEnd(e.target.value)} />
            </div>
          )}
        {as !== 'task' && <Field label="Place" value={location} onChange={(e) => setLocation(e.target.value)} />}
        {as !== 'task' && calendars.length > 1 && (
          <div className="field"><label htmlFor="mail-event-cal">Calendar</label>
            <select id="mail-event-cal" value={calendar} onChange={(e) => setCalendar(Number(e.target.value))}>
              {calendars.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
            </select>
          </div>
        )}
        {as === 'task' && lists.length > 1 && (
          <div className="field"><label htmlFor="mail-event-list">List</label>
            <select id="mail-event-list" value={list} onChange={(e) => setList(Number(e.target.value))}>
              {lists.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
            </select>
          </div>
        )}
        <ErrorText error={error} />
        <div className="actions">
          <Button kind="ghost" type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy} disabled={!title.trim() || (as === 'task' ? !list : !calendar)}>Save</Button>
        </div>
      </form>
    </Dialog>
  )
}
