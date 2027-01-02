// An interview day while it is held, for its organiser (/meetings/interviews/
// <id>/today): every room with whom it has and who is missing, the applicants
// between interviews, and what people wrote. It asks every few seconds. Join,
// a message, the end of a round and bringing somebody in are one press each.
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { NoAccess } from '../../shell/noaccess'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { ask, Avatar, Badge, Button, Dialog, ErrorText, Field, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { format } from '../calendar/tz'
import { Head, useJoin, type Edit } from './DayPage'
import { iapi, type RoomNow, type Whereabouts } from './iapi'
import { bareName } from './names'

const ASK = 5_000

type To = { name: string; person?: number; room?: number }

export default function Today(edit: Edit) {
  const { day, set, open } = edit
  const { data, error, reload } = useData(() => iapi.now(day.id), [day.id])
  useUsable(!!data || !!error)
  // The server's clock decides; this one counts between its answers.
  const [ahead, setAhead] = useState(0)
  const [, tick] = useState(0)
  useEffect(() => { if (data) setAhead(Date.parse(data.now) - Date.now()) }, [data])
  useEffect(() => {
    const seen = () => { if (document.visibilityState === 'visible') void reload() }
    const poll = setInterval(seen, ASK), second = setInterval(() => tick((n) => n + 1), 1000)
    document.addEventListener('visibilitychange', seen)
    return () => { clearInterval(poll); clearInterval(second); document.removeEventListener('visibilitychange', seen) }
  }, [reload])
  // Something new from somebody is said wherever the organiser looks.
  const last = useRef<number | null>(null)
  useEffect(() => {
    if (!data) return
    const newest = data.words[0]
    if (last.current !== null && newest && newest.id > last.current) toast(`${newest.name}: ${newest.text}`)
    last.current = newest?.id ?? 0
  }, [data])
  const [to, setTo] = useState<To | null>(null)
  const [menu, setMenu] = useState<{ x: number; y: number; actions: MenuAction[] } | null>(null)
  const join = useJoin(day)
  const act = useAction(async (f: () => Promise<typeof day>) => {
    set(await f())
    await reload()
  })
  if (error && !data) return <NoAccess what="interview" error={error} />
  if (!data) return <Loading />
  const now = Date.now() + ahead
  const clock = (t: string) => format(Date.parse(t), day.zone, { hour: 'numeric', minute: '2-digit' })
  const on = data.rooms.filter((r) => r.on)
  const left = on.length ? Math.max(...on.map((r) => Date.parse(r.end))) - now : 0
  const next = data.nextRound
  const people = [...data.rooms.flatMap((r) => (r.on && r.applicant ? [r.applicant] : [])), ...data.between]
  const here = (list: Whereabouts[]) => `${list.filter((p) => p.state === 'call' || p.state === 'here').length} of ${list.length}`
  const end = async (r: RoomNow) => {
    if (!(await ask(`End the interview with ${r.applicant?.name ?? 'nobody'} in ${r.name}?`, 'End interview', false))) return
    // The server ends whatever goes on in the room: not the next one, if
    // the round was over before the answer.
    if (Date.now() + ahead >= Date.parse(r.end)) return toast('That round is over')
    await act.run(() => iapi.endRoom(day.id, r.room))
  }
  const move = (p: Whereabouts, r: RoomNow) => act.run(async () => {
    const d = await iapi.move(day.id, r.room, p.id)
    toast(`${p.name} is brought to ${r.name}`)
    return d
  })
  const more = (e: { currentTarget: HTMLElement }, p: Whereabouts) => {
    const b = e.currentTarget.getBoundingClientRect()
    setMenu({ x: b.left, y: b.bottom, actions: [
      { label: `Message ${p.name}`, icon: 'send', run: () => setTo({ name: p.name, person: p.id }) },
      ...on.filter((r) => r.applicant?.id !== p.id).map((r): MenuAction => ({ label: `Move to ${r.name}`, icon: 'forward', run: () => void move(p, r) })),
      'sep',
      { label: 'Open', icon: 'account', run: () => open({ what: 'applicant', id: p.id }) },
    ] })
  }
  // The first room waiting for somebody who is not there.
  const empty = on.find((r) => !r.applicant || r.applicant.state === 'missing' || r.applicant.state === 'away')
  return (
    <div className="iv-col">
      <section className="card iv-strip" data-surface="card" aria-label="Now">
        <div><span className="muted">{data.together ? data.together : data.round >= 0 ? `Round ${data.round + 1} of ${data.rounds}` : next ? 'Between rounds' : 'No more interviews'}</span>
          <b>{on.length ? `${span(left)} left` : next ? `Next at ${clock(next)}` : 'Over'}</b></div>
        {on.length > 0 && next && <div><span className="muted">Next round</span><b>{clock(next)}</b></div>}
        <div><span className="muted">Applicants here</span><b>{here(people)}</b></div>
        <div><span className="muted">Interviewers here</span><b>{here(data.rooms.flatMap((r) => r.interviewers))}</b></div>
      </section>
      <ErrorText error={act.error} />
      <div className="iv-two">
        <section aria-label="Rooms">
          <Head name="Rooms"><Button icon="send" onClick={() => setTo({ name: 'everyone' })}>Message everyone</Button></Head>
          <ul className="iv-cards">
            {data.rooms.map((r) => (
              <li key={r.room} className="card" data-surface="card">
                <div className="iv-card-head"><h3>{r.name}</h3><RoomBadge r={r} now={now} clock={clock} /></div>
                <ul className="iv-in">
                  {r.applicant && (
                    <li><Avatar name={r.applicant.name} size={28} /><b>{r.applicant.name}</b>{r.on && <State p={r.applicant} />}
                      <IconButton icon="more" label={`${r.applicant.name}: more`} onClick={(e) => more(e, r.applicant!)} /></li>
                  )}
                  {r.interviewers.map((p) => <li key={p.id}><Avatar name={bareName(p.name)} size={28} /><span>{p.name}</span><State p={p} /></li>)}
                </ul>
                <div className="iv-acts">
                  {r.on && day.calls && <Button icon="video" busy={join.busy} onClick={() => void join.run(r.item)}>Join</Button>}
                  <Button icon="send" onClick={() => setTo({ name: r.name, room: r.room })}>Message</Button>
                  {r.on && <Button busy={act.busy} onClick={() => void end(r)}>End round</Button>}
                </div>
              </li>
            ))}
          </ul>
        </section>
        <div className="iv-col">
          <section aria-label="Without an interview now">
            <Head name="Without an interview now" count={data.between.length} />
            {data.between.length > 0 && (
              <ul className="card iv-list" data-surface="card">
                {data.between.map((p) => (
                  <li key={p.id}>
                    <Avatar name={p.name} size={32} />
                    <span className="iv-what"><b>{p.name}</b><span>{p.next ? `${clock(p.next)} · ${p.nextRoom}` : 'Nothing more today'}</span></span>
                    {p.state === 'here' && empty ? <Button busy={act.busy} onClick={() => void move(p, empty)}>{`Bring to ${empty.name}`}</Button> : <State p={p} />}
                    <IconButton icon="more" label={`${p.name}: more`} onClick={(e) => more(e, p)} />
                  </li>
                ))}
              </ul>
            )}
          </section>
          {data.words.length > 0 && (
            <section aria-label="Messages">
              <Head name="Messages" />
              <ul className="card iv-list" data-surface="card">
                {data.words.map((w) => (
                  <li key={w.id}><span className="iv-what"><b>{w.name}</b><span>{clock(w.at)}</span>{w.text}</span>
                    <Button icon="reply" onClick={() => setTo({ name: w.name, person: w.person })}>Reply</Button></li>
                ))}
              </ul>
            </section>
          )}
        </div>
      </div>
      {to && <Tell day={day.id} to={to} onClose={() => setTo(null)} />}
      {menu && <RowMenu at={menu} actions={menu.actions} close={() => setMenu(null)} />}
    </div>
  )
}

// span is a time left as 14:12.
function span(ms: number): string {
  const s = Math.max(0, Math.ceil(ms / 1000))
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
}

const STATES: Record<Whereabouts['state'], [string, 'ok' | 'warn' | 'neutral']> = {
  call: ['In the call', 'ok'], here: ['Here', 'ok'], away: ['Page closed', 'warn'], missing: ['Not here yet', 'neutral'],
}

const State = ({ p }: { p: Whereabouts }) => <Badge tone={STATES[p.state][1]}>{STATES[p.state][0]}</Badge>

// RoomBadge says how a room stands in a word or two.
function RoomBadge({ r, now, clock }: { r: RoomNow; now: number; clock: (t: string) => string }) {
  // Without them since the start, or since they were last in the call.
  const last = useRef(0)
  if (r.applicant?.state === 'call') last.current = now
  if (!r.item) return <Badge>Done</Badge>
  if (!r.on) return <Badge>Next at {clock(r.start)}</Badge>
  if (r.applicant?.state !== 'call') return <Badge tone="warn">{`${Math.max(1, Math.ceil((now - Math.max(Date.parse(r.start), last.current)) / 60_000))} min without applicant`}</Badge>
  if (!r.interviewers.some((p) => p.state === 'call')) return <Badge tone="warn">No interviewer</Badge>
  return <Badge tone="ok">{`${span(Date.parse(r.end) - now)} left`}</Badge>
}

function Tell({ day, to, onClose }: { day: number; to: To; onClose: () => void }) {
  const [text, setText] = useState('')
  const send = useAction(async () => {
    await iapi.tell(day, { person: to.person, room: to.room }, text.trim())
    toast('Message sent')
    onClose()
  })
  return (
    <Dialog open title={`Message ${to.name}`} onClose={onClose}>
      <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void send.run() }}>
        <Field label="Message" value={text} maxLength={500} autoFocus onChange={(e) => setText(e.target.value)} />
        <ErrorText error={send.error} />
        <div className="actions"><Button type="button" onClick={onClose}>Cancel</Button><Button type="submit" kind="primary" busy={send.busy} disabled={!text.trim()}>Send</Button></div>
      </form>
    </Dialog>
  )
}
