// Date polls: the list, the editor (the proposed times as rows of a date
// and a start, one length for all), and a poll's answers with the button
// that turns a time into an event inviting everyone.
import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { useData } from '../../lib/data'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { DictateButton } from '../../ui/dictate/Dictate'
import { ask, Badge, Button, Copy, Empty, ErrorText, Field, IconButton, Loading, Page, toast } from '../../ui/ui'
import { allZones, instantOf, wallAt } from '../calendar/tz'
import { aapi, minutesText, type Poll, type PollInput } from './aapi'

const fmt = (iso: string, zone: string, o: Intl.DateTimeFormatOptions) => new Intl.DateTimeFormat(undefined, { ...o, timeZone: zone }).format(new Date(iso))

// span says a time: "Wed 2 Dec, 10:00 – 11:00".
function span(start: string, end: string, zone: string): string {
  return `${fmt(start, zone, { weekday: 'short', day: 'numeric', month: 'short' })}, ${fmt(start, zone, { hour: '2-digit', minute: '2-digit' })} – ${fmt(end, zone, { hour: '2-digit', minute: '2-digit' })}`
}

export function PollList({ zone }: { zone: string }) {
  const { data, error } = useData(() => aapi.polls())
  useUsable(data !== null || !!error)
  return (
    <Page title="Polls" action={<Button kind="primary" icon="plus" onClick={() => navigate('/appointments/polls/new')}>New poll</Button>}>
      {error ? <ErrorText error={error} /> : !data ? <Loading /> : data.length === 0 ? <Empty icon="checklist" text="No polls" /> : (
        <ul className="list">
          {data.map((p) => (
            <li key={p.id}>
              <a className="list-main" href={`/appointments/polls/${p.id}`} onClick={(e) => { e.preventDefault(); navigate(`/appointments/polls/${p.id}`) }}>
                <span className="list-text">
                  <span className="list-title">{p.title}</span>
                  <span className="muted">{p.votes === 1 ? '1 answer' : `${p.votes} answers`} · {fmt(p.created, zone, { day: 'numeric', month: 'short' })}</span>
                </span>
              </a>
              {p.closed && <Badge tone="ok">Scheduled</Badge>}
            </li>
          ))}
        </ul>
      )}
    </Page>
  )
}

type Row = { day: string; time: string }

// PollEditor makes a poll, or changes an open one (poll given).
export function PollEditor({ zone, poll, onSaved }: { zone: string; poll?: Poll; onSaved?: (p: Poll) => void }) {
  const { data: calendars, error } = useData(() => aapi.calendars())
  const desc = useRef<HTMLTextAreaElement>(null)
  const pz = poll?.zone ?? zone
  const [form, setForm] = useState(() => ({
    title: poll?.title ?? '', description: poll?.description ?? '', location: poll?.location ?? '', zone: pz, calendarId: poll?.calendarId ?? 0,
    minutes: poll?.options[0] ? Math.round((Date.parse(poll.options[0].end) - Date.parse(poll.options[0].start)) / 60000) : 60,
  }))
  const [rows, setRows] = useState<Row[]>(() => poll ? poll.options.map((o) => rowOf(o.start, pz)) : [rowOf(new Date(Date.now() + 86400000).toISOString(), pz, true)])
  const [saveError, setSaveError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  useUsable(calendars !== null || !!error)
  useEffect(() => {
    if (!calendars || form.calendarId) return
    const own = calendars.filter((c) => c.owned && c.writable)
    setForm((f) => ({ ...f, calendarId: (own.find((c) => c.uri === 'personal') ?? own[0])?.id ?? 0 }))
  }, [calendars, form.calendarId])
  if (error) return <Page title="New poll"><ErrorText error={error} /></Page>
  if (!calendars) return <Page title="New poll"><Loading /></Page>
  const writable = calendars.filter((c) => c.owned && c.writable)
  const save = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setSaveError(null)
    const options = rows.filter((r) => r.day && r.time).map((r) => {
      const [y, m, d] = r.day.split('-').map(Number)
      const [h, mi] = r.time.split(':').map(Number)
      const start = instantOf({ y, m, d, h, mi, s: 0 }, form.zone)
      return { start: new Date(start).toISOString(), end: new Date(start + form.minutes * 60000).toISOString() }
    })
    const body: PollInput = { title: form.title, description: form.description, location: form.location, zone: form.zone, calendarId: form.calendarId, options }
    try {
      const saved = poll ? await aapi.updatePoll(poll.id, body) : await aapi.createPoll(body)
      toast('Saved')
      if (onSaved) onSaved(saved)
      else navigate(`/appointments/polls/${saved.id}`, true)
    } catch (err) {
      setSaveError(err)
    } finally {
      setBusy(false)
    }
  }
  const addRow = () => {
    const last = rows[rows.length - 1]
    if (!last) { setRows([rowOf(new Date().toISOString(), form.zone, true)]); return }
    const [y, m, d] = last.day.split('-').map(Number)
    const next = new Date(Date.UTC(y, m - 1, d + 1))
    setRows([...rows, { day: next.toISOString().slice(0, 10), time: last.time }])
  }
  const body = (
    <form className="stack appt-form" onSubmit={save}>
      <section className="card stack" aria-label="Poll" data-surface="card">
        <Field label="Name" value={form.title} required maxLength={200} autoFocus={!poll} onChange={(e) => setForm({ ...form, title: e.target.value })} />
        <Field label="Location" value={form.location} maxLength={2000} onChange={(e) => setForm({ ...form, location: e.target.value })} />
        <div className="field">
          <label htmlFor="poll-desc">Description</label>
          <textarea id="poll-desc" ref={desc} className="appt-textarea" rows={3} value={form.description} maxLength={5000} onChange={(e) => setForm({ ...form, description: e.target.value })} />
          <div className="actions"><DictateButton target={desc} small /></div>
        </div>
        <div className="appt-limits">
          <div className="field"><label>Calendar
            <select value={form.calendarId} onChange={(e) => setForm({ ...form, calendarId: Number(e.target.value) })}>
              {!writable.some((c) => c.id === form.calendarId) && <option value={0}>Choose a calendar</option>}
              {writable.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
            </select></label></div>
          <div className="field"><label>Length
            <select value={form.minutes} onChange={(e) => setForm({ ...form, minutes: Number(e.target.value) })}>
              {[...new Set([15, 30, 45, 60, 90, 120, 180, 240, form.minutes])].sort((a, b) => a - b).map((m) => <option key={m} value={m}>{minutesText(m)}</option>)}
            </select></label></div>
          <div className="field"><label>Time zone
            <select value={form.zone} onChange={(e) => setForm({ ...form, zone: e.target.value })}>
              {[...new Set([form.zone, ...allZones()])].map((z) => <option key={z} value={z}>{z.replaceAll('_', ' ')}</option>)}
            </select></label></div>
        </div>
      </section>
      <section className="card stack" aria-label="Times" data-surface="card">
        <div className="appt-card-head">
          <h2 className="section-title">Times</h2>
          <span className="grow" />
          <Button type="button" icon="plus" disabled={rows.length >= 60} onClick={addRow}>Add time</Button>
        </div>
        {rows.map((r, i) => (
          <div key={i} className="appt-option-row">
            <Field label="Date" type="date" value={r.day} required onChange={(e) => setRows(rows.map((x, j) => (j === i ? { ...x, day: e.target.value } : x)))} />
            <Field label="Start" type="time" value={r.time} required step={300} onChange={(e) => setRows(rows.map((x, j) => (j === i ? { ...x, time: e.target.value } : x)))} />
            <IconButton type="button" icon="trash" label="Remove time" disabled={rows.length === 1} onClick={() => setRows(rows.filter((_, j) => j !== i))} />
          </div>
        ))}
      </section>
      {saveError ? <ErrorText error={saveError} /> : null}
      <div className="actions appt-save">
        <Button type="button" onClick={() => (onSaved && poll ? onSaved(poll) : navigate('/appointments/polls'))}>Cancel</Button>
        <Button kind="primary" type="submit" busy={busy}>Save</Button>
      </div>
    </form>
  )
  return poll ? body : <Page title="New poll">{body}</Page>
}

// rowOf is a time as the editor's date and start fields, in zone; round
// puts it on the next full hour.
function rowOf(iso: string, zone: string, round = false): Row {
  const w = wallAt(Date.parse(iso), zone)
  const h = round ? Math.min(23, w.h + (w.mi > 0 ? 1 : 0)) : w.h
  const mi = round ? 0 : w.mi
  return { day: `${w.y}-${String(w.m).padStart(2, '0')}-${String(w.d).padStart(2, '0')}`, time: `${String(h).padStart(2, '0')}:${String(mi).padStart(2, '0')}` }
}

const marks: Record<string, string> = { yes: 'Yes', maybe: 'Maybe', no: 'No' }

// PollDetail is a poll's link, its times with everyone's answers, and the
// owner's choices: schedule a time, change it, delete it.
export function PollDetail({ id, zone }: { id: number; zone: string }) {
  const { data: poll, error, reload, setData } = useData(() => aapi.poll(id), [id])
  const [editing, setEditing] = useState(false)
  useUsable(poll !== null || !!error)
  const best = useMemo(() => {
    if (!poll) return 0
    let top = -1, at = 0
    for (const o of poll.options) {
      const score = o.yes * 2 + o.maybe
      if (score > top) { top = score; at = o.id }
    }
    return top > 0 ? at : 0
  }, [poll])
  if (error) return <Page title="Poll"><ErrorText error={error} /></Page>
  if (!poll) return <Page title="Poll"><Loading /></Page>
  if (editing) return <Page title={poll.title}><PollEditor zone={zone} poll={poll} onSaved={(p) => { setData(p); setEditing(false) }} /></Page>
  const schedule = async (optionId: number, label: string) => {
    const invited = poll.people.filter((p) => p.email && p.answers[String(optionId)] !== 'no').length
    if (!(await ask(`Schedule ${label}${invited ? ` and invite ${invited === 1 ? '1 person' : `${invited} people`}` : ''}?`, 'Schedule', false))) return
    setData(await aapi.schedule(poll.id, optionId))
    toast('Scheduled')
  }
  const remove = async () => {
    if (!(await ask(`Delete “${poll.title}”?`, 'Delete'))) return
    await aapi.deletePoll(poll.id)
    toast('Deleted')
    navigate('/appointments/polls')
  }
  const removeVote = async (vote: number, name: string) => {
    if (!(await ask(`Remove ${name}'s answers?`, 'Remove'))) return
    await aapi.removeVote(poll.id, vote)
    void reload()
  }
  return (
    <Page title={poll.title} action={
      <div className="toolbar">
        {!poll.closed && <IconButton icon="pencil" label="Edit poll" onClick={() => setEditing(true)} />}
        <IconButton icon="trash" label="Delete poll" onClick={() => void remove()} />
      </div>
    }>
      <div className="stack">
        <Copy value={poll.url} label="Link" />
        {poll.location && <p className="muted">{poll.location}</p>}
        <ol className="appt-options">
          {poll.options.map((o) => {
            const label = span(o.start, o.end, zone)
            const chosen = poll.chosen === o.id
            return (
              <li key={o.id} className={`card appt-option${chosen ? ' chosen' : ''}${!poll.closed && best === o.id ? ' best' : ''}`} data-surface="card">
                <div className="appt-card-head">
                  <b>{label}</b>
                  <span className="grow" />
                  <span className="muted appt-tally">{o.yes} yes · {o.maybe} maybe</span>
                  {chosen && <Badge tone="ok">Scheduled</Badge>}
                  {!poll.closed && <Button kind={best === o.id ? 'primary' : 'secondary'} onClick={() => void schedule(o.id, label)}>Schedule</Button>}
                </div>
                <div className="appt-marks">
                  {poll.people.map((p) => {
                    const a = p.answers[String(o.id)] ?? 'no'
                    return <span key={p.id} className={`appt-mark ${a}`} title={`${p.name}: ${marks[a]}`}>{p.name}<span className="sr-only">: {marks[a]}</span></span>
                  })}
                </div>
              </li>
            )
          })}
        </ol>
        {poll.people.length > 0 && (
          <section aria-label="People">
            <h2 className="section-title">People</h2>
            <ul className="list compact">
              {poll.people.map((p) => (
                <li key={p.id}>
                  <span className="list-main"><span className="list-text"><span className="list-title">{p.name}</span>{p.email && <span className="muted">{p.email}</span>}</span></span>
                  <IconButton icon="trash" label={`Remove ${p.name}`} onClick={() => void removeVote(p.id, p.name)} />
                </li>
              ))}
            </ul>
          </section>
        )}
      </div>
    </Page>
  )
}
