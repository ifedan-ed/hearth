// A call in the chat (Talk.tsx draws these, from a chunk of their own):
// the line each call leaves, and the strip of a call going on, with who is
// in it and Join.
import { useEffect, useState, useSyncExternalStore } from 'react'
import { api, type Schemas } from '../../../api/client'
import { Icon } from '../../../ui/icons'
import { Avatar, Button } from '../../../ui/ui'
import type { Call, Msg, Room } from '../store'
import { roomName } from '../Talk'
import { getState, subscribe } from './index'

// warm starts fetching a chunk the person is about to open (the pointer
// over its button, or the focus on it) as a hint only. A fetch cut off
// (the page left meanwhile, the network gone) is not the page's error:
// the real opening (lazy, or the click's own import) loads it again and
// reports its own failure. Left unhandled, a cut-off hint was a page
// error (the phone audit, leaving /talk while a hover's chunk loaded).
const warm = (load: () => Promise<unknown>) => () => { load().catch(() => {}) }
const loadCall = () => import('./index')

// useNames gives a group's members' names, for who is in its call.
function useNames(room: Room): Map<number, string> {
  const [names, setNames] = useState(new Map<number, string>())
  useEffect(() => {
    if (room.kind === 'direct') return
    let live = true
    void api<Schemas['TalkDetails']>('GET', `/talk/rooms/${room.id}`).then((d) => {
      if (live) setNames(new Map(d.members.map((x) => [x.user, x.displayName || x.username])))
    }).catch(() => {})
    return () => {
      live = false
    }
  }, [room.id, room.kind, room.members])
  return names
}

// CallStrip: a call going on in the chat, who is in it, and Join.
export function CallStrip({ room, me }: { room: Room; me: number }) {
  const c = room.call!
  const names = useNames(room)
  const nameOf = (u: number) => (u === me ? 'You' : room.kind === 'direct' ? roomName(room) : names.get(u) ?? '')
  // In it: on this tab (still connecting, before LiveKit says so) or on
  // another of the person's devices.
  const inCall = useSyncExternalStore(subscribe, () => getState().inCall)
  const inIt = inCall === c.id || c.people.includes(me)
  // Ringing here: the call layer's ring (Layer.tsx) already offers Answer
  // for this very call, and on a computer it stands over the strip's right
  // end, where Join sits (go-live check, 2026-12-04). The strip gives way
  // while it rings, so there is one way in and nothing pressable under
  // the ring; Join comes back once the ring is answered elsewhere,
  // declined or given up.
  const ringing = useSyncExternalStore(subscribe, () => getState().ringing)
  const ringsHere = ringing.some((r) => r.call.id === c.id)
  return (
    <div className="talk-call-strip" data-ring-above role="status" aria-label={c.video ? 'Video call going on' : 'Call going on'}>
      <Icon name={c.video ? 'video' : 'phone'} size={18} />
      <span className="talk-call-people">
        {c.people.slice(0, 5).map((u) => <Avatar key={u} name={nameOf(u) || '?'} size={24} />)}
        <span className="talk-call-count">{c.people.length ? c.people.map(nameOf).filter(Boolean).slice(0, 3).join(', ') + (c.people.length > 3 ? ` +${c.people.length - 3}` : '') : 'Calling'}</span>
      </span>
      {!inIt && !ringsHere && <Button kind="primary" onPointerEnter={warm(() => loadCall().then((m) => m.loadLive()))} onClick={() => void loadCall().then((m) => m.startCall(room.id, c.video, c))}>Join</Button>}
    </div>
  )
}

// CallLine is a call's line in the chat: what kind, whether it was
// answered and how long it lasted, or that it is going on.
export function CallLine({ m, call, mine, me }: { m: Msg; call?: Call; mine: boolean; me: number }) {
  const kind = m.video ? 'Video call' : 'Call'
  const time = new Date(m.at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  let what = kind
  if (call?.endedAt) {
    const answered = call.answeredAt && call.joined.some((u) => u !== call.startedBy)
    const missed = !answered || (!mine && !call.joined.includes(me))
    if (missed) what = mine ? `${kind}, no answer` : `Missed ${kind.toLowerCase()}`
    else what = `${kind}, ${length(new Date(call.endedAt).getTime() - new Date(call.answeredAt!).getTime())}`
  } else if (call) what = `${kind} going on`
  return (
    <div className={`talk-notice talk-call-line${call?.endedAt && what.startsWith('Missed') ? ' missed' : ''}`} role="note" data-anchor>
      <Icon name={m.video ? 'video' : 'phone'} size={14} />{what}<span className="talk-call-time">{time}</span>
    </div>
  )
}

// length is a call's length in words: "45 s", "12 min", "1 h 5 min".
function length(ms: number): string {
  const s = Math.max(1, Math.round(ms / 1000))
  if (s < 60) return `${s} s`
  const min = Math.round(s / 60)
  return min < 60 ? `${min} min` : `${Math.floor(min / 60)} h ${min % 60} min`
}

