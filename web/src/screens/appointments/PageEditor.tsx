// A booking page's settings, as one form in the content: what is booked
// (name, address, lengths, place, link, questions), when (the calendars
// that make one busy, the weekly hours, dates with their own hours) and
// the limits (buffers, notice, a day's most, how far ahead, start times,
// the reminder). Saved whole; the server checks it whole.
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useData } from '../../lib/data'
import { holdPage } from '../../lib/stale'
import { useUsable } from '../../lib/usable'
import { DictateButton } from '../../ui/dictate/Dictate'
import { useLeaveGuard } from '../../ui/leave'
import { Button, ErrorText, Field, IconButton, Loading, Page, Switch, toast } from '../../ui/ui'
import { addDays, allZones, today } from '../calendar/tz'
import { ConferenceOptions, ConferenceStatus, useConferences } from '../shared/ConferenceChoices'
import { conferenceBinding, conferenceValue } from '../shared/conferences'
import { aapi, dayName, minutesText, newRules, weekOrder, type Collection, type PageInput, type Rules, type Span } from './aapi'
import { zoneLabel, type DisplayZone } from './time'

const lengths = [15, 20, 30, 45, 60, 90, 120]
const buffers = [0, 5, 10, 15, 20, 30, 45, 60]
const notices = [0, 30, 60, 120, 240, 720, 1440, 2880, 10080]
const steps = [5, 10, 15, 20, 30, 45, 60, 90, 120]
const reminders = [0, 15, 30, 60, 120, 1440, 2880]

export function PageEditor({ id, zone: preference, fallback }: { id: number } & DisplayZone) {
  const { data, error } = useData(async () => {
    const [result, calendars] = await Promise.all([aapi.pages(), aapi.calendars()])
    return {
      id, page: result.pages?.find((p) => p.id === id) ?? null, calendars,
      talkOn: 'talkMeetings' in result && result.talkMeetings === true,
      plugOn: 'plugNmeet' in result && result.plugNmeet === true,
      recordOn: 'plugNmeetRecording' in result && result.plugNmeetRecording === true,
    }
  }, [id])
  const zone = data?.page?.rules.zone || preference
  useUsable((!!zone && data?.id === id) || !!error)
  if (error) return <Page title="Booking page"><ErrorText error={error} /></Page>
  if (!data || data.id !== id || !zone) return <Page title="Booking page"><Loading /></Page>
  if (id && !data.page) return <Page title="Booking page"><ErrorText error={new Error('Not found')} /></Page>
  return <BookingForm key={id} {...data} zone={zone} fallback={!id && fallback} />
}

// Keep the initial form independent of subsequent edits, including a
// change of meeting type that has not changed any of the text fields.
function BookingForm({ id, page, zone, fallback, calendars, talkOn, plugOn, recordOn }: {
  id: number; page: PageInput | null; zone: string; fallback?: boolean; calendars: Collection[]; talkOn: boolean; plugOn: boolean; recordOn: boolean
}) {
  const [opened] = useState<PageInput>(() => {
    if (page) return { slug: page.slug, title: page.title, active: page.active, calendarId: page.calendarId, rules: page.rules }
    const own = calendars.filter((c) => c.owned)
    const target = own.find((c) => c.uri === 'personal') ?? own[0]
    return { slug: '', title: '', active: true, calendarId: target?.id ?? 0, rules: newRules(zone, own.map((c) => c.id)) }
  })
  const [form, setForm] = useState(opened)
  const [saveError, setSaveError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const desc = useRef<HTMLTextAreaElement>(null)
  const formEl = useRef<HTMLFormElement>(null)
  // Save stays in reach even several screens away from its feedback.
  useEffect(() => {
    if (saveError) formEl.current?.querySelector(':scope > [role="alert"]')?.scrollIntoView({ block: 'nearest' })
  }, [saveError])
  const rules = form.rules
  const initial = opened.rules
  const plug = 'plugNmeet' in initial && initial.plugNmeet === true
  const conference = conferenceValue(initial.conferenceProvider, initial.conferenceConnectionId)
  const initialMode = conference || (initial.callback ? 'phone' : plug ? 'plugnmeet' : initial.talkMeeting ? 'talk' : initial.link ? 'link' : 'place')
  const [mode, setChoice] = useState<string>(initialMode)
  const services = useConferences(mode)
  const dirty = mode !== initialMode || (form !== opened && JSON.stringify(form) !== JSON.stringify(opened))
  const leave = useLeaveGuard(dirty, '/appointments', 'Discard your changes to this booking page?')
  useEffect(() => (dirty ? holdPage(() => true, true) : undefined), [dirty])
  // Only an unchanged binding may be retained when pausing a page.
  const unavailable = (services.unavailable && (form.active || mode !== initialMode))
    || (form.active && ((mode === 'talk' && !talkOn) || (mode === 'plugnmeet' && !plugOn)))
  const set = (p: Partial<PageInput>) => setForm({ ...form, ...p })
  const setRules = (p: Partial<Rules>) => setForm({ ...form, rules: { ...rules, ...p } })
  const writable = calendars.filter((c) => c.writable && c.owned)
  const save = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    if (busy || unavailable) return
    const editor = e.currentTarget
    setBusy(true)
    setSaveError(null)
    try {
      // Keep typed values while switching, but save only the chosen mode.
      const binding = mode === conference ? {} : conferenceBinding(mode)
      const input = { ...form, rules: { ...rules, ...binding, callback: mode === 'phone', talkMeeting: mode === 'talk', plugNmeet: mode === 'plugnmeet',
        plugNmeetRecording: mode === 'plugnmeet' && !!rules.plugNmeetRecording,
        location: mode === 'phone' ? '' : rules.location, link: mode === 'link' ? rules.link : '' } }
      if (id) await aapi.updatePage(id, input)
      else await aapi.createPage(input)
      if (!editor.isConnected) return
      toast('Saved')
      leave.go('/appointments')
    } catch (err) {
      if (editor.isConnected) setSaveError(services.saveError(err))
    } finally {
      setBusy(false)
    }
  }
  const toggleLength = (m: number) => {
    const has = rules.durations.includes(m)
    const next = has ? rules.durations.filter((x) => x !== m) : [...rules.durations, m].sort((a, b) => a - b)
    if (next.length) setRules({ durations: next })
  }
  const toggleBusy = (c: Collection) => {
    const on = rules.busyCalendars.includes(c.id)
    setRules({ busyCalendars: on ? rules.busyCalendars.filter((x) => x !== c.id) : [...rules.busyCalendars, c.id] })
  }
  return (
    <Page title={id ? form.title || 'Booking page' : 'New booking page'}>
      <form ref={formEl} className="stack appt-form" onSubmit={save} aria-busy={busy} onFocus={(e) => {
        if (!e.target.matches(':focus-visible') || !e.target.closest('fieldset')) return
        // Keep the selected account with its picker when tabbing.
        const row = e.target.id === 'appt-type' ? e.target.closest('.field') : e.target
        row?.scrollIntoView({ block: 'nearest' })
      }}>
        <fieldset disabled={busy} className="card stack" aria-label="Page" data-surface="card">
          <div className="field-pair">
            <Field label="Name" value={form.title} onChange={(e) => set({ title: e.target.value })} required maxLength={200} autoFocus={!id} />
            <Field label="Address" value={form.slug ?? ''} onChange={(e) => set({ slug: e.target.value.toLowerCase() })} maxLength={63}
              pattern="[a-z0-9][a-z0-9\-]{2,62}" placeholder="Made from the name" />
          </div>
          <label className="check-row"><Switch checked={form.active} onChange={(v) => set({ active: v })} label="Taking bookings" /> Taking bookings</label>
          <div className="field">
            <span className="appt-label" id="appt-lengths">Lengths</span>
            <div className="appt-chips" role="group" aria-labelledby="appt-lengths">
              {[...new Set([...lengths, ...rules.durations])].sort((a, b) => a - b).map((m) => (
                <button key={m} type="button" className="appt-chip" aria-pressed={rules.durations.includes(m)} onClick={() => toggleLength(m)}>{minutesText(m)}</button>
              ))}
            </div>
          </div>
          <div className="field">
            <label htmlFor="appt-type">Appointment type</label>
            <select id="appt-type" value={mode} onChange={(e) => setChoice(e.target.value)}>
              <option value="place">In person or no meeting link</option>
              <option value="phone">Phone call — I’ll call the customer</option>
              {talkOn && <option value="talk">Hearth Talk</option>}
              {!talkOn && mode === 'talk' && <option disabled value="talk">Hearth Talk (unavailable)</option>}
              {plugOn && <option value="plugnmeet">plugNmeet</option>}
              {!plugOn && mode === 'plugnmeet' && <option disabled value="plugnmeet">Meeting service unavailable</option>}
              <ConferenceOptions services={services} />
              <option value="link">Custom video link</option>
            </select>
            <ConferenceStatus services={services} />
            {mode === 'plugnmeet' && (recordOn || rules.plugNmeetRecording) && (
              <label className="check-row">
                <Switch checked={!!rules.plugNmeetRecording}
                  onChange={(v) => setRules({ plugNmeetRecording: v })} label="Allow recording" /> Allow recording
              </label>
            )}
            {unavailable && !(services.provider && services.loading) && (
              <p className="muted" role="status">{services.provider && mode !== initialMode
                ? 'Choose an available appointment type to save this page.'
                : 'Choose another appointment type or turn off bookings to save this page.'}</p>
            )}
          </div>
          <div className="field-pair">
            {mode !== 'phone' && <Field label="Location" value={rules.location} onChange={(e) => setRules({ location: e.target.value })} maxLength={2000} />}
            {mode === 'link' && (
              <Field label="Video link" type="url" required value={rules.link} onChange={(e) => setRules({ link: e.target.value })} maxLength={2000} placeholder="https://" />
            )}
          </div>
          <div className="field">
            <label htmlFor="appt-desc">Description</label>
            <textarea id="appt-desc" ref={desc} className="appt-textarea" value={rules.description} maxLength={5000} rows={3}
              onChange={(e) => setRules({ description: e.target.value })} />
            <div className="actions"><DictateButton target={desc} small /></div>
          </div>
        </fieldset>

        <fieldset disabled={busy} className="card stack" aria-label="Calendars" data-surface="card">
          <h2 className="section-title">Calendars</h2>
          <div className="field">
            <label htmlFor="appt-cal">Bookings go to</label>
            <select id="appt-cal" value={form.calendarId} onChange={(e) => set({ calendarId: Number(e.target.value) })}>
              {!writable.some((c) => c.id === form.calendarId) && <option value={0}>Choose a calendar</option>}
              {writable.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
            </select>
          </div>
          <fieldset className="appt-fieldset">
            <legend className="appt-label">Busy from</legend>
            {calendars.map((c) => (
              <label key={c.id} className="check-row"><input type="checkbox" checked={rules.busyCalendars.includes(c.id)} onChange={() => toggleBusy(c)} /> {c.name}</label>
            ))}
          </fieldset>
          <div className="field">
            <label htmlFor="appt-zone">Time zone</label>
            <select id="appt-zone" value={rules.zone} onChange={(e) => setRules({ zone: e.target.value })}>
              {[...new Set([rules.zone, ...allZones()])].map((z) => <option key={z} value={z}>{z.replaceAll('_', ' ')}</option>)}
            </select>
            {fallback && rules.zone === zone && <span className="muted" role="status">{zoneLabel(zone, true)}</span>}
          </div>
          <label className="check-row"><input type="checkbox" checked={!rules.ownerMailOff} onChange={(e) => setRules({ ownerMailOff: !e.target.checked })} /> Email me about bookings</label>
        </fieldset>

        <fieldset disabled={busy} className="card stack appt-hours-card" aria-label="Weekly hours" data-surface="card">
          <h2 className="section-title">Weekly hours</h2>
          {weekOrder.map((d) => (
            <DayHours key={d} label={dayName(d)} spans={rules.weekly[d] ?? []} onChange={(spans) => {
              const weekly = rules.weekly.map((w, i) => (i === d ? spans : w ?? []))
              setRules({ weekly })
            }} />
          ))}
        </fieldset>

        <fieldset disabled={busy} className="card stack appt-hours-card" aria-label="Date overrides" data-surface="card">
          <div className="appt-card-head">
            <h2 className="section-title">Dates</h2>
            <span className="grow" />
            <Button type="button" icon="plus" onClick={() => setRules({ overrides: [...rules.overrides, { date: nextFreeDate(rules), hours: [] }] })}>Add date</Button>
          </div>
          {rules.overrides.map((o, i) => (
            <div key={i} className="appt-override">
              <Field label="Date" type="date" value={o.date} required onChange={(e) => setRules({ overrides: rules.overrides.map((x, j) => (j === i ? { ...x, date: e.target.value } : x)) })} />
              <DayHours label="Hours" spans={o.hours} onChange={(hours) => setRules({ overrides: rules.overrides.map((x, j) => (j === i ? { ...x, hours } : x)) })} />
              <IconButton type="button" icon="trash" label="Remove date" onClick={() => setRules({ overrides: rules.overrides.filter((_, j) => j !== i) })} />
            </div>
          ))}
        </fieldset>

        <fieldset disabled={busy} className="card stack" aria-label="Limits" data-surface="card">
          <h2 className="section-title">Limits</h2>
          <div className="appt-limits">
            <Choice label="Buffer before" value={rules.bufferBefore} options={buffers} onChange={(v) => setRules({ bufferBefore: v })} />
            <Choice label="Buffer after" value={rules.bufferAfter} options={buffers} onChange={(v) => setRules({ bufferAfter: v })} />
            <Choice label="Minimum notice" value={rules.minNotice} options={notices} onChange={(v) => setRules({ minNotice: v })} />
            <Choice label="Start times every" value={rules.step} options={steps} onChange={(v) => setRules({ step: v })} />
            <Choice label="Reminder" value={rules.reminder} options={reminders} onChange={(v) => setRules({ reminder: v })} />
            <Field label="Most a day" type="number" inputMode="numeric" min={0} max={100} value={rules.maxPerDay || ''} placeholder="No limit"
              onChange={(e) => setRules({ maxPerDay: Math.max(0, Math.min(100, Number(e.target.value) || 0)) })} />
            <Field label="Days ahead" type="number" inputMode="numeric" min={1} max={365} value={rules.horizon} required
              onChange={(e) => setRules({ horizon: Math.max(1, Math.min(365, Number(e.target.value) || 1)) })} />
          </div>
        </fieldset>

        <fieldset disabled={busy} className="card stack" aria-label="Questions" data-surface="card">
          <div className="appt-card-head">
            <h2 className="section-title">Questions</h2>
            <span className="grow" />
            <Button type="button" icon="plus" disabled={rules.questions.length >= 10} onClick={() => setRules({ questions: [...rules.questions, { label: '', required: false }] })}>Add question</Button>
          </div>
          {rules.questions.map((q, i) => (
            <div key={i} className="appt-question">
              <Field label={`Question ${i + 1}`} value={q.label} required maxLength={200}
                onChange={(e) => setRules({ questions: rules.questions.map((x, j) => (j === i ? { ...x, label: e.target.value } : x)) })} />
              <label className="check-row"><input type="checkbox" checked={q.required}
                onChange={(e) => setRules({ questions: rules.questions.map((x, j) => (j === i ? { ...x, required: e.target.checked } : x)) })} /> Required</label>
              <IconButton type="button" icon="trash" label="Remove question" onClick={() => setRules({ questions: rules.questions.filter((_, j) => j !== i) })} />
            </div>
          ))}
        </fieldset>

        {saveError ? <ErrorText error={saveError} /> : null}
        <div className="actions appt-save">
          <Button type="button" disabled={busy} onClick={() => void leave.cancel()}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy} disabled={unavailable}>Save</Button>
        </div>
      </form>
    </Page>
  )
}

// Choice is a select of minutes, named in words.
function Choice({ label, value, options, onChange }: { label: string; value: number; options: number[]; onChange: (v: number) => void }) {
  const all = options.includes(value) ? options : [...options, value].sort((a, b) => a - b)
  return (
    <div className="field">
      <label>{label}
        <select value={value} onChange={(e) => onChange(Number(e.target.value))}>
          {all.map((m) => <option key={m} value={m}>{minutesText(m)}</option>)}
        </select>
      </label>
    </div>
  )
}

// DayHours is one day's stretches: on or off, and each stretch's times.
function DayHours({ label, spans, onChange }: { label: string; spans: Span[]; onChange: (s: Span[]) => void }) {
  const on = spans.length > 0
  const from = spans[spans.length - 1]?.to
  const add = () => {
    if (!from || from === '24:00') return
    onChange([...spans, { from, to: from < '23:00' ? `${String(Number(from.slice(0, 2)) + 1).padStart(2, '0')}:${from.slice(3)}` : '24:00' }])
  }
  return (
    <div className="appt-day-hours" role="group" aria-label={label}>
      <label className="check-row appt-day-name">
        <Switch checked={on} label={label} onChange={(v) => onChange(v ? [{ from: '09:00', to: '17:00' }] : [])} /> {label}
      </label>
      <div className="appt-spans">
        {spans.map((s, i) => (
          <div key={i} className="appt-span">
            <input type="time" aria-label={`${label} from`} value={s.from} required
              onChange={(e) => onChange(spans.map((x, j) => (j === i ? { ...x, from: e.target.value } : x)))} />
            <span aria-hidden>–</span>
            <input type="time" aria-label={`${label} to`} value={s.to === '24:00' ? '23:59' : s.to} required
              onChange={(e) => onChange(spans.map((x, j) => (j === i ? { ...x, to: e.target.value === '23:59' ? '24:00' : e.target.value } : x)))} />
            <IconButton type="button" icon="x" label={`Remove ${s.from}–${s.to}`} onClick={() => onChange(spans.filter((_, j) => j !== i))} />
          </div>
        ))}
        {on && spans.length < 6 && <IconButton type="button" icon="plus" label={`Add hours to ${label}`} disabled={!from || from === '24:00'} onClick={add} />}
      </div>
    </div>
  )
}

// The first unused date from tomorrow in the booking page's own zone.
function nextFreeDate(r: Rules): string {
  const taken = new Set(r.overrides.map((o) => o.date))
  const day = today(r.zone)
  for (let i = 1; i < 400; i++) {
    const s = addDays(day, i)
    if (!taken.has(s)) return s
  }
  return ''
}
