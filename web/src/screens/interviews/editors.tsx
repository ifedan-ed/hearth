// The editors of an interview day, each a dialog (a page on a phone):
// applicants added and changed, a room with its interviewers, what everybody
// does together, and one place in the timetable.
import { useRef, useState, type FormEvent, type ReactNode } from 'react'
import { wordsOf } from '../../api/client'
import { usePhone } from '../../lib/media'
import { ask, Button, Dialog, ErrorText, Field, IconButton, Switch, toast, useAction } from '../../ui/ui'
import { Application } from './Application'
import { counted } from './Days'
import { sentText, useJoin, type Edit } from './DayPage'
import { clock, iapi, itemOf, minutesOf, parsePeople, settingsOf, wall, writePeople, type Day, type Event, type Named, type Person, type Room } from './iapi'

// Editor is one form over the day: Save changes it, and typed words are not
// lost to Close without a question. more stands left of Save.
export function Editor({ title, dirty, valid = true, save, word = 'Save', close, more, children }: {
  title: string; dirty: boolean; valid?: boolean; save: () => Promise<unknown>; word?: string; close: () => void; more?: ReactNode; children: ReactNode
}) {
  const act = useAction(async () => {
    await save()
    close()
  })
  // On a phone Save is in the page's bar.
  const phone = usePhone()
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (valid) void act.run()
  }
  return (
    <Dialog open title={title} page="close" onClose={close} guard={() => (dirty ? ask('Discard your changes?', 'Discard') : true)}
      action={<Button kind="primary" busy={act.busy} disabled={!valid} onClick={() => void act.run()}>{word}</Button>}>
      <form className="stack" onSubmit={submit}>
        {children}
        <ErrorText error={act.error} />
        {(more || !phone) && <div className="actions">{more}{!phone && <Button type="submit" kind="primary" busy={act.busy} disabled={!valid}>{word}</Button>}</div>}
      </form>
    </Dialog>
  )
}

// kept shows the day an editor saved; its failure is the editor's to say.
export const kept = async ({ set }: Edit, f: () => Promise<Day>) => set(await f())

// AddApplicants types, pastes or imports people, for a day or a season's list.
export function AddApplicants({ most, add, close }: { most: number; add: (people: Named[]) => Promise<unknown>; close: () => void }) {
  const [text, setText] = useState('')
  const people = parsePeople(text)
  const file = useRef<HTMLInputElement>(null)
  const read = useAction(async (f: File) => {
    const found = await iapi.read(f)
    setText((t) => [t.trim(), writePeople(found)].filter(Boolean).join('\n'))
  })
  return (
    <Editor title="Add applicants" dirty={!!text.trim()} valid={people.length > 0 && people.length <= most} word={people.length ? `Add ${people.length}` : 'Add'}
      save={() => add(people)} close={close}
      more={<><input ref={file} type="file" hidden accept=".csv,.tsv,.txt,.xlsx" aria-label="File with applicants"
        onChange={(e) => { const f = e.target.files?.[0]; e.target.value = ''; if (f) void read.run(f) }} />
        <Button type="button" icon="importIn" busy={read.busy} onClick={() => file.current?.click()}>Import a file</Button></>}>
      <div className="field">
        <label htmlFor="iv-names">Name, email (one person a line)</label>
        <textarea id="iv-names" className="iv-names" rows={10} autoFocus value={text} placeholder="Amara Osei, amara@example.org" onChange={(e) => setText(e.target.value)} />
      </div>
      <ErrorText error={read.error} />
    </Editor>
  )
}

// TheirLink is somebody's own link: copied, mailed again (mail absent: it
// cannot be), or made anew.
export function TheirLink({ p, sent, mail, renew }: { p: Pick<Person, 'name' | 'link'>; sent: boolean; mail?: () => Promise<unknown>; renew: () => Promise<unknown> }) {
  const send = useAction(async () => { await mail?.() })
  const fresh = useAction(async () => {
    if (!(await ask(`Give ${p.name} a new link? The old one stops working.`, 'New link', false))) return
    await renew()
    toast('New link made')
  })
  return (
    <div className="iv-link">
      <Button type="button" icon="link" onClick={() => void navigator.clipboard?.writeText(p.link).then(() => toast('Link copied'), () => {})}>Copy link</Button>
      {mail && <Button type="button" icon="send" busy={send.busy} onClick={() => void send.run()}>{sent ? 'Send again' : 'Send link'}</Button>}
      <Button type="button" kind="ghost" busy={fresh.busy} onClick={() => void fresh.run()}>New link</Button>
      <ErrorText error={send.error ?? fresh.error} />
    </div>
  )
}

// DayLink is somebody's link to their part of a day.
function DayLink({ edit, p }: { edit: Edit; p: Person }) {
  const { day } = edit
  const mail = () => kept(edit, async () => {
    const r = await iapi.send(day.id, p.id)
    toast(sentText(r))
    return r.day
  })
  return <TheirLink p={p} sent={!!p.sentAt} mail={day.mail && p.email && day.places.length > 0 ? mail : undefined} renew={() => kept(edit, () => iapi.newLink(day.id, p.id))} />
}

export function ApplicantEditor({ one, ...edit }: Edit & { one: Person }) {
  const { day, open } = edit
  const [was] = useState(() => ({ name: one.name, email: one.email, out: one.out, apart: one.apart }))
  const [form, setForm] = useState(was)
  const remove = async () => {
    if (!(await ask(`Delete ${one.name}? Their link stops working.`, 'Delete'))) return
    if (await edit.change(() => iapi.removeApplicant(day.id, one.id))) open(null)
  }
  return (
    <Editor title={one.name} dirty={JSON.stringify(form) !== JSON.stringify(was)} valid={!!form.name.trim()} close={() => open(null)}
      save={() => kept(edit, () => iapi.saveApplicant(day.id, one.id, { ...form, name: form.name.trim(), email: form.email.trim() }))}
      more={<Button type="button" kind="ghost" icon="trash" onClick={() => void remove()}>Delete</Button>}>
      <Field label="Name" value={form.name} required maxLength={100} onChange={(e) => setForm({ ...form, name: e.target.value })} />
      <Field label="Email" type="email" value={form.email} maxLength={254} onChange={(e) => setForm({ ...form, email: e.target.value })} />
      <DayLink edit={edit} p={one} />
      <Application edit={edit} p={one} />
      {day.rooms.some((r) => r.people.length > 0) && (
        <fieldset className="iv-apart">
          <legend>Never with</legend>
          {day.rooms.flatMap((r) => r.people).map((p) => (
            <label key={p.id}><input type="checkbox" checked={form.apart.includes(p.id)}
              onChange={(e) => setForm({ ...form, apart: e.target.checked ? [...form.apart, p.id] : form.apart.filter((x) => x !== p.id) })} />{p.name}</label>
          ))}
        </fieldset>
      )}
      <div className="iv-switch"><span>Does not come</span><Switch label="Does not come" checked={form.out} onChange={(out) => setForm({ ...form, out })} /></div>
    </Editor>
  )
}

const nobody: Named = { name: '', email: '' }

export function RoomEditor({ room, ...edit }: Edit & { room?: Room }) {
  const { day, open } = edit
  const [was] = useState(() => ({
    name: room?.name ?? `Room ${day.rooms.length + 1}`,
    people: room?.people.length ? room.people.map(({ id, name, email }): Named => ({ id, name, email })) : [nobody],
  }))
  const [form, setForm] = useState(was)
  const put = (i: number, p: Partial<Named>) => setForm({ ...form, people: form.people.map((x, j) => (j === i ? { ...x, ...p } : x)) })
  const people = form.people.map((p) => ({ ...p, name: p.name.trim(), email: p.email?.trim() ?? '' })).filter((p) => p.name || p.email)
  const remove = async () => {
    if (!room || !(await ask(`Delete ${room.name} with its interviewers and their interviews?`, 'Delete'))) return
    if (await edit.change(() => iapi.removeRoom(day.id, room.id))) open(null)
  }
  return (
    <Editor title={room?.name ?? 'New room'} dirty={JSON.stringify(form) !== JSON.stringify(was)} valid={!!form.name.trim() && people.every((p) => p.name)} close={() => open(null)}
      save={() => kept(edit, () => iapi.saveRoom(day.id, room?.id ?? 0, { name: form.name.trim(), people }))}
      more={room && <Button type="button" kind="ghost" icon="trash" onClick={() => void remove()}>Delete</Button>}>
      <Field label="Room" value={form.name} required maxLength={80} onChange={(e) => setForm({ ...form, name: e.target.value })} />
      {form.people.map((p, i) => {
        const saved = room?.people.find((x) => x.id === p.id)
        return (
          <fieldset key={p.id ?? `new${i}`} className="iv-one">
            <legend className="sr-only">{`Interviewer ${i + 1}`}</legend>
            <div className="iv-one-row">
              <Field label="Interviewer" value={p.name} maxLength={100} autoFocus={!room && i === 0} onChange={(e) => put(i, { name: e.target.value })} />
              {form.people.length > 1 && <IconButton type="button" icon="x" label={`Remove ${p.name || 'interviewer'}`} onClick={() => setForm({ ...form, people: form.people.filter((_, j) => j !== i) })} />}
            </div>
            <Field label="Email" type="email" value={p.email} maxLength={254} onChange={(e) => put(i, { email: e.target.value })} />
            {saved && <DayLink edit={edit} p={saved} />}
          </fieldset>
        )
      })}
      {form.people.length < 8 && <div><Button type="button" kind="ghost" icon="plus" onClick={() => setForm({ ...form, people: [...form.people, nobody] })}>Add interviewer</Button></div>}
    </Editor>
  )
}

export function EventEditor({ event, ...edit }: Edit & { event?: Event }) {
  const { day, open } = edit
  const [was] = useState(() => ({
    title: event?.title ?? '', starts: wall(event?.starts ?? day.starts), length: String(event?.length ?? 30), who: event?.who ?? 'everyone' as Event['who'], video: event?.video ?? false, quiet: event?.quiet ?? false,
  }))
  const [form, setForm] = useState(was)
  const starts = minutesOf(form.starts)
  const withEvents = (events: Event[]) => kept(edit, () => iapi.save(day.id, { ...settingsOf(day), events }))
  const next: Event = { id: event?.id ?? 0, title: form.title.trim(), starts, length: Number(form.length), who: form.who, video: form.video, quiet: form.video && form.quiet }
  const others = day.events.filter((e) => e.id !== event?.id)
  return (
    <Editor title={event?.title ?? 'Add to the day'} dirty={JSON.stringify(form) !== JSON.stringify(was)} valid={!!next.title && Number.isInteger(starts) && next.length >= 5} close={() => open(null)}
      save={() => withEvents([...others, next])}
      more={event && <Button type="button" kind="ghost" icon="trash" onClick={() => void withEvents(others).then(() => open(null), (e) => toast(wordsOf(e)))}>Delete</Button>}>
      <Field label="Name" value={form.title} required maxLength={120} autoFocus={!event} list="iv-usual" onChange={(e) => setForm({ ...form, title: e.target.value })} />
      <datalist id="iv-usual">{['Welcome', 'Break', 'Lunch', 'Tour', 'Social hour'].map((x) => <option key={x} value={x} />)}</datalist>
      <div className="iv-pair">
        <Field label="Starts" type="time" step={300} value={form.starts} required onChange={(e) => setForm({ ...form, starts: e.target.value })} />
        <Field label="Minutes" type="number" inputMode="numeric" min={5} max={720} value={form.length} required onChange={(e) => setForm({ ...form, length: e.target.value })} />
      </div>
      <div className="field"><label htmlFor="iv-who">For</label>
        <select id="iv-who" value={form.who} onChange={(e) => setForm({ ...form, who: e.target.value as Event['who'] })}>
          <option value="everyone">Everyone</option><option value="applicants">Applicants</option><option value="interviewers">Interviewers</option>
        </select>
      </div>
      <div className="iv-switch"><span>Video call</span><Switch label="Video call" checked={form.video} onChange={(video) => setForm({ ...form, video })} /></div>
      {form.video && <div className="iv-switch"><span>Come in with camera and microphone off</span><Switch label="Come in with camera and microphone off" checked={form.quiet} onChange={(quiet) => setForm({ ...form, quiet })} /></div>}
    </Editor>
  )
}

// PlacePicker is one place in the timetable: who comes, with what each one
// has at that time, and the way into its call.
export function PlacePicker({ room, round, ...edit }: Edit & { room: number; round: number }) {
  const { day, change, open, error } = edit
  const join = useJoin(day)
  const here = day.places.find((p) => p.room === room && p.round === round)
  const r = day.rooms.find((x) => x.id === room)
  if (!r) return null
  const put = async (applicant: number, fixed = true) => {
    if (await change(() => iapi.place(day.id, room, round, applicant, fixed))) open(null)
  }
  const line = (a: Person): string => {
    const now = day.places.find((p) => p.round === round && p.applicant === a.id && p.room !== room)
    if (now) return `In ${day.rooms.find((x) => x.id === now.room)?.name} at this time`
    if (r.people.some((p) => a.apart.includes(p.id))) return 'Kept apart from this room'
    const then = day.places.find((p) => p.room === room && p.applicant === a.id && p.round !== round)
    if (then) return `Here at ${clock(day.rounds[then.round])}`
    return a.has < a.wants ? `${a.has} of ${counted(a.wants, 'interview')}` : ''
  }
  const row = (id: number, name: string, words: string) => (
    <li key={id} className="iv-press">
      <button type="button" className="iv-what" aria-pressed={(here?.applicant ?? 0) === id} onClick={() => void put(id)}><b>{name}</b>{words && <span>{words}</span>}</button>
    </li>
  )
  return (
    <Dialog open title={`${clock(day.rounds[round])}, ${r.name}`} page="back" onClose={() => open(null)}>
      <div className="stack">
        <ErrorText error={error} />
        {(!!here?.applicant && day.calls || here?.fixed) && (
          <div className="iv-link">
            {!!here?.applicant && day.calls && <Button icon="video" busy={join.busy} onClick={() => void join.run(itemOf({ room, round }))}>Join the call</Button>}
            {here?.fixed && <Button kind="ghost" onClick={() => void put(here.applicant, false)}>No longer set by hand</Button>}
          </div>
        )}
        <ul className="iv-list iv-choose">
          {row(0, 'Free', '')}
          {day.applicants.filter((a) => !a.out).map((a) => row(a.id, a.name, line(a)))}
        </ul>
      </div>
    </Dialog>
  )
}
