// Date polls: the list, the editor (the proposed times as rows of a date
// and a start, one length for all), and a poll's answers with the button
// that schedules a time for those who answered yes or maybe.
import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { ApiError } from '../../api/client'
import { useData } from '../../lib/data'
import { Link, navigate, useSearch } from '../../lib/router'
import { holdPage } from '../../lib/stale'
import { useUsable } from '../../lib/usable'
import { DictateButton } from '../../ui/dictate/Dictate'
import { useLeaveGuard } from '../../ui/leave'
import { NoAccess } from '../../shell/noaccess'
import { Copy } from '../../ui/copy'
import { ask, Badge, Button, Empty, ErrorText, Field, IconButton, Loading, Page, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { BackButton } from '../../ui/BackButton'
import { allZones, dayOf, format, instantOf, wallAt } from '../calendar/tz'
import { aapi, minutesText, type Collection, type Poll, type PollInput } from './aapi'
import { timeSpan, zoneLabel, type DisplayZone } from './time'

export function PollList({ zone, fallback }: DisplayZone) {
  const { data, error, reload } = useData(() => aapi.polls(), [], 'appointments:polls')
  useUsable(data !== null || !!error)
  return (
    <Page title="Polls" action={<Button kind="primary" icon="plus" onClick={() => navigate('/appointments/polls/new')}>New poll</Button>}>
      {zone && fallback && !!data?.length && <p className="muted">{zoneLabel(zone, true)}</p>}
      {error ? <NotNow error={error} retry={reload} /> : !data ? <Loading /> : data.length === 0 ? <Empty icon="checklist" text="No polls" /> : (
        <ul className="list">
          {data.map((p) => (
            <li key={p.id}>
              <Link className="list-main" href={`/appointments/polls/${p.id}`}>
                <span className="list-text">
                  <span className="list-title">{p.title}</span>
                  <span className="muted">{p.votes === 1 ? '1 answer' : `${p.votes} answers`}{zone && ' · ' + format(Date.parse(p.created), zone, { day: 'numeric', month: 'short' })}</span>
                </span>
              </Link>
              {p.closed && <Badge tone="ok">Scheduled</Badge>}
            </li>
          ))}
        </ul>
      )}
    </Page>
  )
}

type Row = { day: string; time: string; source?: number }
type EditorProps = DisplayZone & { poll?: Poll; onSaved?: (p: Poll) => void }

// PollEditor makes a poll, or changes an open one (poll given).
export function PollEditor(props: EditorProps) {
  const { data: calendars, error, reload } = useData(() => aapi.calendars())
  useUsable((!!props.zone && calendars !== null) || !!error)
  if (error) return <Page title="New poll"><NotNow error={error} retry={reload} /></Page>
  if (!calendars || !props.zone) return <Page title="New poll"><Loading /></Page>
  return <PollForm key={props.poll?.id} {...props} zone={props.zone} writable={calendars.filter((c) => c.owned && c.writable)} />
}

function PollForm({ zone, fallback, poll, onSaved, writable }: EditorProps & { zone: string; writable: Collection[] }) {
  const desc = useRef<HTMLTextAreaElement>(null)
  const pz = poll?.zone ?? zone
  const [opened] = useState(() => ({
    title: poll?.title ?? '', description: poll?.description ?? '', location: poll?.location ?? '', zone: pz,
    calendarId: poll?.calendarId || (writable.find((c) => c.uri === 'personal') ?? writable[0])?.id || 0,
    minutes: poll?.options[0] ? Math.round((Date.parse(poll.options[0].end) - Date.parse(poll.options[0].start)) / 60000) : 60,
    rows: poll ? poll.options.map((o, source) => ({ ...rowOf(o.start, pz), source })) : [rowOf(new Date(Date.now() + 86400000).toISOString(), pz, true)],
  }))
  const [form, setForm] = useState(opened)
  const rows = form.rows
  const setRows = (rows: Row[]) => setForm({ ...form, rows })
  const [saveError, setSaveError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const dirty = form !== opened && JSON.stringify(form) !== JSON.stringify(opened)
  const leave = useLeaveGuard(dirty, poll ? `/appointments/polls/${poll.id}` : '/appointments/polls', 'Discard your changes to this poll?')
  useEffect(() => (dirty ? holdPage(() => true, true) : undefined), [dirty])
  const save = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    if (busy) return
    const editor = e.currentTarget
    setBusy(true)
    setSaveError(null)
    try {
      const options = rows.filter((r) => r.day && r.time).map((r) => {
        // Answers belong to an exact interval. The API accepts different
        // lengths and a repeated hour can mean two different instants.
        // Preserve untouched times even after a row above was removed.
        if (poll && r.source !== undefined && form.zone === opened.zone && form.minutes === opened.minutes) {
          const before = opened.rows[r.source]
          if (r.day === before.day && r.time === before.time) {
            const { start, end } = poll.options[r.source]
            return { start, end }
          }
        }
        const [y, m, d] = r.day.split('-').map(Number)
        const [h, mi] = r.time.split(':').map(Number)
        const start = instantOf({ y, m, d, h, mi, s: 0 }, form.zone)
        const actual = wallAt(start, form.zone)
        if (actual.h !== h || actual.mi !== mi || dayOf(actual) !== r.day) {
          throw new ApiError(422, 'time', `${r.time} on ${r.day} doesn’t exist in ${form.zone} because the clocks change. Choose another time.`)
        }
        return { start: new Date(start).toISOString(), end: new Date(start + form.minutes * 60000).toISOString() }
      })
      const body: PollInput = { title: form.title, description: form.description, location: form.location, zone: form.zone, calendarId: form.calendarId, options }
      const saved = poll ? await aapi.updatePoll(poll.id, body) : await aapi.createPoll(body)
      if (!editor.isConnected) return
      toast('Saved')
      onSaved?.(saved)
      leave.go(`/appointments/polls/${saved.id}`)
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
    <form className="stack appt-form" onSubmit={save} aria-busy={busy}>
      <fieldset disabled={busy} className="card stack" aria-label="Poll" data-surface="card">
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
        {fallback && form.zone === zone && <span className="muted" role="status">{zoneLabel(zone, true)}</span>}
      </fieldset>
      <fieldset disabled={busy} className="card stack appt-hours-card" aria-label="Times" data-surface="card">
        <div className="appt-card-head">
          <h2 className="section-title">Times</h2>
          <span className="grow" />
          <Button type="button" icon="plus" disabled={rows.length >= 60 || (rows.length > 0 && !rows[rows.length - 1].day)} onClick={addRow}>Add time</Button>
        </div>
        {rows.map((r, i) => (
          <div key={i} className="appt-option-row">
            <Field label="Date" type="date" value={r.day} required onChange={(e) => setRows(rows.map((x, j) => (j === i ? { ...x, day: e.target.value } : x)))} />
            <Field label="Start" type="time" value={r.time} required step={300} onChange={(e) => setRows(rows.map((x, j) => (j === i ? { ...x, time: e.target.value } : x)))} />
            <IconButton type="button" icon="trash" label="Remove time" disabled={rows.length === 1} onClick={() => setRows(rows.filter((_, j) => j !== i))} />
          </div>
        ))}
      </fieldset>
      {saveError ? <ErrorText error={saveError} /> : null}
      <div className="actions appt-save">
        <Button type="button" disabled={busy} onClick={() => void leave.cancel()}>Cancel</Button>
        <Button kind="primary" type="submit" busy={busy}>Save</Button>
      </div>
    </form>
  )
  return poll ? body : <Page title="New poll">{body}</Page>
}

// rowOf is a time as the editor's date and start fields, in zone; round
// puts it on the next full hour.
function rowOf(iso: string, zone: string, round = false): Row {
  const at = Date.parse(iso)
  let w = wallAt(at, zone)
  if (round && (w.mi || w.s)) w = wallAt(at + (60 - w.mi) * 60000, zone)
  return { day: dayOf(w), time: `${String(w.h).padStart(2, '0')}:${String(w.mi).padStart(2, '0')}` }
}

const marks: Record<string, string> = { yes: 'Yes', maybe: 'Maybe', no: 'No', unanswered: 'No answer' }

// PollDetail is a poll's link, its times with everyone's answers, and the
// owner's choices: schedule a time, change it, delete it.
export function PollDetail({ id, zone, fallback, me }: DisplayZone & { id: number; me: string }) {
  const { data: poll, error, reload, setData } = useData(() => aapi.poll(id), [id])
  const editing = new URLSearchParams(useSearch()).get('edit') === '1'
  const body = useRef<HTMLDivElement>(null)
  const act = useAction(async (fn: () => Promise<void>) => {
    try {
      await fn()
    } catch (err) {
      if (err instanceof ApiError && (err.code === 'poll_changed' || err.code === 'poll_closed')) await reload()
      throw err
    }
  })
  useEffect(() => {
    if (act.error) body.current?.querySelector('[role="alert"]')?.scrollIntoView({ block: 'center' })
  }, [act.error])
  useUsable((!!poll && !!zone) || !!error)
  const best = useMemo(() => {
    if (!poll) return 0
    let top = -1, at = 0
    for (const o of poll.options) {
      const score = o.yes * 2 + o.maybe
      if (score > top) { top = score; at = o.id }
    }
    return top > 0 ? at : 0
  }, [poll])
  if (error) return <NoAccess what="poll" error={error} />
  if (!poll) return <Page title="Poll"><Loading /></Page>
  if (editing && !poll.closed) return <Page title={poll.title}><PollEditor zone={poll.zone} poll={poll} onSaved={setData} /></Page>
  if (!zone) return <Page title={poll.title}><Loading /></Page>
  const schedule = (optionId: number, label: string) => act.run(async () => {
    const addresses = new Set<string>()
    for (const p of poll.people) {
      const answer = p.answers[String(optionId)]
      if (p.email && (answer === 'yes' || answer === 'maybe')) addresses.add(p.email.toLowerCase())
    }
    addresses.delete(me.toLowerCase())
    const invited = addresses.size
    const who = invited ? `and invite ${invited === 1 ? '1 person' : `${invited} people`}` : 'without sending invitations'
    if (!(await ask(`Schedule ${label} (${zone}) ${who}?`, 'Schedule', false))) return
    setData(await aapi.schedule(poll.id, optionId, poll.revision))
    toast('Scheduled')
  })
  const remove = () => act.run(async () => {
    if (!(await ask(`Delete “${poll.title}”?`, 'Delete'))) return
    await aapi.deletePoll(poll.id)
    toast('Deleted')
    if (body.current) navigate('/appointments/polls', true)
  })
  const removeVote = (vote: number, name: string) => act.run(async () => {
    if (!(await ask(`Remove ${name}'s answers?`, 'Remove'))) return
    await aapi.removeVote(poll.id, vote)
    await reload()
  })
  return (
    <Page title={poll.title} back={<BackButton parent="/appointments/polls" />} action={
      <div className="toolbar">
        {!poll.closed && <IconButton icon="pencil" disabled={act.busy} label="Edit poll" onClick={() => { act.setError(null); navigate(`/appointments/polls/${poll.id}?edit=1`) }} />}
        <IconButton icon="trash" disabled={act.busy} label="Delete poll" onClick={() => void remove()} />
      </div>
    }>
      <div className="stack" ref={body}>
        <ErrorText error={act.error} />
        <Copy value={poll.url} label="Link" />
        {poll.location && <p className="muted">{poll.location}</p>}
        <p className="muted">{zoneLabel(zone, fallback)}</p>
        <ol className="appt-options">
          {poll.options.map((o) => {
            const label = timeSpan(o.start, o.end, zone)
            const chosen = poll.chosen === o.id
            return (
              <li key={o.id} className={`card appt-option${chosen ? ' chosen' : ''}${!poll.closed && best === o.id ? ' best' : ''}`} data-surface="card">
                <div className="appt-card-head">
                  <b>{label}</b>
                  <span className="grow" />
                  <span className="muted appt-tally">{o.yes} yes · {o.maybe} maybe</span>
                  {chosen && <Badge tone="ok">Scheduled</Badge>}
                  {!poll.closed && <Button disabled={act.busy} kind={best === o.id ? 'primary' : 'secondary'} onClick={() => void schedule(o.id, label)}>Schedule</Button>}
                </div>
                <div className="appt-marks">
                  {poll.people.map((p) => {
                    const a = p.answers[String(o.id)] ?? 'unanswered'
                    return <span key={p.id} className={`appt-mark ${a}`} title={`${p.name}: ${marks[a]}`}>{p.name}<span className={a === 'unanswered' ? 'muted' : 'sr-only'}>: {marks[a]}</span></span>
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
                  <IconButton icon="trash" disabled={act.busy} label={`Remove ${p.name}`} onClick={() => void removeVote(p.id, p.name)} />
                </li>
              ))}
            </ul>
          </section>
        )}
      </div>
    </Page>
  )
}
