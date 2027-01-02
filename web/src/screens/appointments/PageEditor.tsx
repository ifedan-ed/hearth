// A booking page's settings, as one form in the content: what is booked
// (name, address, lengths, the ways to meet, questions), when (the calendars
// that make one busy, the weekly hours, dates with their own hours) and
// the limits (buffers, notice, a day's most, how far ahead, start times,
// the reminder). Saved whole; the server checks it whole. Beside it on a
// wide screen, and in a dialog elsewhere, the page as visitors will see it.
import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { useData } from '../../lib/data'
import { holdPage } from '../../lib/stale'
import { useUsable } from '../../lib/usable'
import { DictateButton } from '../../ui/dictate/Dictate'
import { useLeaveGuard } from '../../ui/leave'
import { NoAccess } from '../../shell/noaccess'
import { Button, Dialog, ErrorText, Field, IconButton, Loading, Page, Switch, toast } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { addDays, allZones, today } from '../calendar/tz'
import { useConferences } from '../shared/ConferenceChoices'
import { conferenceValue } from '../shared/conferences'
import { aapi, dayName, minutesText, newRules, weekOrder, type Collection, type PageInput, type Rules, type Span } from './aapi'
import { Preview } from './Preview'
import { zoneLabel, type DisplayZone } from './time'
import { Ways } from './Ways'
import { draft, holds, readWays, rowKey, rowsOf, wayName, withServices, writeWays, type Row } from './ways'

const lengths = [15, 20, 30, 45, 60, 90, 120]
const buffers = [0, 5, 10, 15, 20, 30, 45, 60]
const notices = [0, 30, 60, 120, 240, 720, 1440, 2880, 10080]
const steps = [5, 10, 15, 20, 30, 45, 60, 90, 120]
const reminders = [0, 15, 30, 60, 120, 1440, 2880]

export function PageEditor({ id, zone: preference, fallback }: { id: number } & DisplayZone) {
  const { data, error, reload } = useData(async () => {
    const [result, calendars] = await Promise.all([aapi.pages(), aapi.calendars()])
    return {
      id, page: result.pages?.find((p) => p.id === id) ?? null, calendars,
      talkOn: 'talkMeetings' in result && result.talkMeetings === true,
      plugOn: 'plugNmeet' in result && result.plugNmeet === true,
      recordOn: 'plugNmeetRecording' in result && result.plugNmeetRecording === true,
      blueRecordOn: 'bigBlueButtonRecording' in result && result.bigBlueButtonRecording === true,
    }
  }, [id])
  const zone = data?.page?.rules.zone || preference
  useUsable((!!zone && data?.id === id) || !!error)
  if (error) return <Page title="Booking page"><NotNow error={error} retry={reload} /></Page>
  if (!data || data.id !== id || !zone) return <Page title="Booking page"><Loading /></Page>
  if (id && !data.page) return <NoAccess what="bookingPage" />
  return <BookingForm key={id} {...data} zone={zone} fallback={!id && fallback} />
}

// wide: there is room for the preview beside the form (appointments.css
// has the same width).
const WIDE = '(min-width: 1500px)'
function useWide() {
  const [wide, setWide] = useState(() => matchMedia(WIDE).matches)
  useEffect(() => {
    const m = matchMedia(WIDE)
    const on = () => setWide(m.matches)
    m.addEventListener('change', on)
    return () => m.removeEventListener('change', on)
  }, [])
  return wide
}

// Keep the initial form independent of subsequent edits.
function BookingForm({ id, page, zone, fallback, calendars, talkOn, plugOn, recordOn, blueRecordOn }: {
  id: number; page: PageInput | null; zone: string; fallback?: boolean; calendars: Collection[]; talkOn: boolean; plugOn: boolean; recordOn: boolean; blueRecordOn: boolean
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
  // The ways are edited as rows (ways.ts) and written into the rules on
  // saving. Services arrive with their answer; the rows made so far stay.
  const [openedRows] = useState(() => rowsOf(opened.rules))
  const [edited, setRows] = useState(openedRows)
  const connected = edited.find((r) => r.on && r.way.kind === 'conference')?.way
  const services = useConferences(conferenceValue(connected?.provider, connected?.connectionId))
  const rows = useMemo(() => withServices(edited, services.options), [edited, services.options])
  const optionOf = (r: Row) => services.options.find((o) => o.provider === r.way.provider)
  const same = (r: Row) => r.way.kind !== 'conference' || optionOf(r)?.value === conferenceValue(r.way.provider, r.way.connectionId)
  const offered = (r: Row) => r.way.kind === 'talk' ? talkOn : r.way.kind === 'plugnmeet' ? plugOn : r.way.kind !== 'conference' || !!optionOf(r)
  const usable = (r: Row) => offered(r) && !optionOf(r)?.disabled && same(r)
  const problem = (r: Row) => {
    const name = wayName(r.way)
    if (usable(r) || (r.way.kind === 'conference' && services.loading)) return ''
    if (optionOf(r) && !optionOf(r)!.disabled) return `The ${name} ${r.way.provider === 'bigbluebutton' || r.way.provider === 'jitsi' ? 'server' : 'account'} has changed.`
    return `${name} is unavailable.`
  }
  const saved = writeWays(rules, rows)
  const dirty = JSON.stringify({ ...form, rules: saved }) !== JSON.stringify({ ...opened, rules: writeWays(opened.rules, openedRows) })
  const leave = useLeaveGuard(dirty, '/appointments', 'Discard your changes to this booking page?')
  useEffect(() => (dirty ? holdPage(() => true, true) : undefined), [dirty])
  // Only an unchanged binding may be retained when pausing a page.
  const had = (r: Row) => readWays(opened.rules).some((w) => w.kind === r.way.kind && w.provider === r.way.provider && w.connectionId === r.way.connectionId)
  const unavailable = rows.some((r) => r.on && !usable(r) && (form.active || !had(r)))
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
      const input = { ...form, rules: saved }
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
  const wide = useWide()
  const [look, setLook] = useState(false)
  const preview = <Preview draft={draft(form.title, rules, rows)} />
  return (
    <Page title={id ? form.title || 'Booking page' : 'New booking page'} action={!wide && <Button icon="eye" onClick={() => setLook(true)}>Preview</Button>}>
      <div className="appt-edit">
      <form ref={formEl} className="stack appt-form" onSubmit={save} aria-busy={busy} onFocus={(e) => {
        if (!e.target.matches(':focus-visible') || !e.target.closest('fieldset')) return
        e.target.scrollIntoView({ block: 'nearest' })
      }}>
        <fieldset disabled={busy} className="card stack" aria-label="Page" data-surface="card">
          <div className="field-pair">
            <Field label="Name" value={form.title} onChange={(e) => set({ title: e.target.value })} required maxLength={200} autoFocus={!id} />
            <Field label="End of the link" value={form.slug ?? ''} onChange={(e) => set({ slug: e.target.value.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-/, '') })} maxLength={63}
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
            <label htmlFor="appt-desc">Description</label>
            <textarea id="appt-desc" ref={desc} className="appt-textarea" value={rules.description} maxLength={5000} rows={3}
              onChange={(e) => setRules({ description: e.target.value })} />
            <div className="actions"><DictateButton target={desc} small /></div>
          </div>
        </fieldset>

        <fieldset disabled={busy} className="card stack" aria-label="How to meet" data-surface="card">
          <h2 className="section-title">How to meet</h2>
          <Ways rows={rows} onChange={setRows} services={services} problem={problem} offered={offered} recorder={(w) => (w.kind === 'plugnmeet' ? recordOn : blueRecordOn)} had={(r) => openedRows.some((x) => x.on && rowKey(x.way) === rowKey(r.way))} />
          {rows.some((r) => r.on && holds(r.way)) && (
            <label className="check-row"><Switch checked={!!rules.visitorsWait} onChange={(v) => setRules({ visitorsWait: v || undefined })} label="Visitors wait until I let them in" /> Visitors wait until I let them in</label>
          )}
          {unavailable && !services.loading && <p className="muted" role="status">Untick what is unavailable, or turn off Taking bookings, to save this page.</p>}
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
            <Field label="Days ahead" type="number" inputMode="numeric" min={1} max={365} value={rules.horizon || ''} required
              onChange={(e) => setRules({ horizon: Math.max(0, Math.min(365, Number(e.target.value) || 0)) })} />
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
          <label className="check-row"><input type="checkbox" checked={!!rules.splitName} onChange={(e) => setRules({ splitName: e.target.checked || undefined })} /> Ask for first and last name in two fields</label>
        </fieldset>

        {saveError ? <ErrorText error={saveError} /> : null}
        <div className="actions appt-save">
          <Button type="button" disabled={busy} onClick={() => void leave.cancel()}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy} disabled={unavailable}>Save</Button>
        </div>
      </form>
      {wide && <aside aria-label="Preview">{preview}</aside>}
      </div>
      <Dialog open={look} title="Preview" page="close" wide="full" onClose={() => setLook(false)}>{preview}</Dialog>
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
