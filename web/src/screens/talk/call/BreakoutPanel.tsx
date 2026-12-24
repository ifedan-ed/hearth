// A host's breakout rooms panel beside the call (breakouts.ts): before
// the split, how many rooms, at random or by hand, and a timer; while
// the rooms are open, each room with who is in it (a person moved by the
// room picker beside their name, someone who came late placed the same
// way), Join for a visit, a broadcast to every room, the timer, and Bring
// everyone back. A panel on the right on a computer, over the call on a
// phone (as the meeting's chat). In the extras' chunk (Extras.tsx).
import { guestMark } from './names'
import { useEffect, useState, useSyncExternalStore, type FormEvent } from 'react'
import { Button, ErrorText, Field, IconButton, useAction } from '../../../ui/ui'
import * as bo from './breakouts'
import * as live from './live'

export default function BreakoutPanel({ onClose }: { onClose: () => void }) {
  const { plan } = useSyncExternalStore(bo.subscribe, bo.getBreakouts)
  return (
    <section className="call-panel" aria-label="Breakout rooms" data-surface="panel">
      <header className="call-panel-head">
        <h2>Breakout rooms</h2>
        {plan?.open && plan.endsAt && <Clock at={Date.parse(plan.endsAt)} left />}
        <IconButton icon="x" label="Close" onClick={onClose} />
      </header>
      {!plan ? null : plan.open ? <Rooms plan={plan} /> : <Split plan={plan} />}
    </section>
  )
}

// Clock is a call's clock, ticking each second: the time since `at`
// (the call's length, in its top bar), or with `left` the time left until
// it (the rooms' timer), as m:ss or h:mm:ss.
export function Clock({ at, left }: { at: number; left?: boolean }) {
  const [, tick] = useState(0)
  useEffect(() => {
    const t = setInterval(() => tick((n) => n + 1), 1000)
    return () => clearInterval(t)
  }, [])
  const s = Math.max(0, Math.round((left ? at - Date.now() : Date.now() - at) / 1000))
  const text = `${Math.floor(s / 60) % 60}:${String(s % 60).padStart(2, '0')}`
  return (
    <time className="call-timer" aria-label={left ? `${Math.ceil(s / 60)} min left` : undefined}>
      {s >= 3600 ? `${Math.floor(s / 3600)}:${text.padStart(5, '0')}` : text}
    </time>
  )
}

// Split is the form that opens the rooms.
function Split({ plan }: { plan: bo.Breakouts }) {
  const others = plan.people.filter((p) => p.who !== plan.me).length
  const [rooms, setRooms] = useState(String(Math.max(2, Math.min(bo.MAX_ROOMS, Math.ceil(others / 3)))))
  const [random, setRandom] = useState(true)
  const [minutes, setMinutes] = useState('')
  const act = useAction((e: FormEvent) => {
    e.preventDefault()
    return bo.open({ rooms: Number(rooms), random, minutes: Number(minutes) || 0 })
  })
  return (
    <form className="call-panel-body stack" onSubmit={(e) => void act.run(e)}>
      <Field label="Rooms" type="number" inputMode="numeric" min={1} max={bo.MAX_ROOMS} required value={rooms} onChange={(e) => setRooms(e.target.value)} />
      <fieldset className="call-panel-choice">
        <legend>Assign</legend>
        <label><input type="radio" name="assign" checked={random} onChange={() => setRandom(true)} /> At random</label>
        <label><input type="radio" name="assign" checked={!random} onChange={() => setRandom(false)} /> By hand</label>
      </fieldset>
      <Field label="Timer (minutes)" type="number" inputMode="numeric" min={0} max={1440} placeholder="None" value={minutes} onChange={(e) => setMinutes(e.target.value)} />
      <ErrorText error={act.error} />
      <div className="actions"><Button kind="primary" type="submit" busy={act.busy}>Open rooms</Button></div>
    </form>
  )
}

// Rooms is the open rooms: who is where, and the host's controls.
function Rooms({ plan }: { plan: bo.Breakouts }) {
  const part = live.getLive()?.part ?? 0
  const act = useAction((f: () => Promise<unknown>) => f())
  const [say, setSay] = useState('')
  const [minutes, setMinutes] = useState('')
  const numbers = Array.from({ length: plan.rooms + 1 }, (_, i) => i)
  const send = (e: FormEvent) => {
    e.preventDefault()
    void act.run(async () => {
      await bo.broadcast(say)
      setSay('')
    })
  }
  return (
    <div className="call-panel-body">
      <ul className="call-rooms">
        {numbers.map((n) => {
          const here = plan.people.filter((p) => p.room === n)
          return (
            <li key={n} className="call-room" data-room={n}>
              <div className="call-room-head">
                <strong>{bo.roomName(n)}</strong>
                <span className="call-room-count">{here.length}</span>
                {part === n ? <span className="call-room-you">You</span>
                  : <Button onClick={() => void act.run(() => bo.visit(n))}>{n === 0 ? 'Return' : 'Join'}</Button>}
              </div>
              <ul className="call-room-people">
                {here.map((p) => (
                  <li key={p.who}>
                    <span className="call-room-name">{p.name}{guestMark(p.who)}{p.who === plan.me ? ' (you)' : ''}</span>
                    {p.who !== plan.me && (
                      <select aria-label={`Room for ${p.name}`} value={p.room} onChange={(e) => void act.run(() => bo.place([{ who: p.who, room: Number(e.target.value) }]))}>
                        {numbers.map((m) => <option key={m} value={m}>{bo.roomName(m)}</option>)}
                      </select>
                    )}
                  </li>
                ))}
              </ul>
            </li>
          )
        })}
      </ul>
      <form className="call-panel-row" onSubmit={send}>
        <Field label="Message to every room" maxLength={bo.MAX_SAY} value={say} onChange={(e) => setSay(e.target.value)} />
        <Button type="submit" icon="send" disabled={!say.trim()}>Send</Button>
      </form>
      <form className="call-panel-row" onSubmit={(e) => (e.preventDefault(), void act.run(() => bo.setTimer(Number(minutes) || 0)))}>
        <Field label="Timer (minutes)" type="number" inputMode="numeric" min={0} max={1440} placeholder="None" value={minutes} onChange={(e) => setMinutes(e.target.value)} />
        <Button type="submit" icon="timer">Set</Button>
      </form>
      <ErrorText error={act.error} />
      <div className="actions"><Button kind="primary" onClick={() => void act.run(bo.close)}>Bring everyone back</Button></div>
    </div>
  )
}
