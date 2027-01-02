// A meeting's chat (docs/decisions.md, "Talk meetings: the lobby and the
// chat"): text between the browsers in the meeting's call, over LiveKit's
// reliable data channel (topic hearth.chat). The server never sees it and
// keeps nothing: the chat lasts as long as someone is in the call, and is
// gone from this tab when the call ends here.
//
// Someone coming in late gets what was said so far from the one in the
// call longest (the keeper), sent to them alone. A history is taken only
// from someone who was in the call before this tab, and every message is
// kept once by its id, so a history arriving after one's own first words
// merges with them.
//
// Loaded by live.ts before a meeting's call connects (so a history sent
// the moment this tab arrives is heard), never for a chat's call: a chat
// has its own messages.
import { RoomEvent, type Participant, type RemoteParticipant, type Room } from 'livekit-client'

// TOPIC is the data channel topic of the chat.
export const TOPIC = 'hearth.chat'

// MAX_TEXT bounds one message (a data packet stays well under LiveKit's
// reliable limit); KEEP bounds what a tab holds and hands a newcomer.
export const MAX_TEXT = 2000
const KEEP = 300
// LIMIT: how much of a history goes in one packet.
const LIMIT = 14_000

export type Msg = { id: string; from: string; name: string; text: string; at: number; mine: boolean }

type State = { msgs: Msg[]; unread: number; open: boolean; version: number }

let state: State = { msgs: [], unread: 0, open: false, version: 0 }
let room: Room | null = null
// told: the call's view hears the unread count (live.ts keeps it in the
// call's state, so the view needs nothing of this chunk to show it).
let told: (unread: number) => void = () => {}
// since: when this tab came into the call (a history from someone who
// came in later is not taken).
let since = 0
// heard: this tab was given the history.
let heard = false
const listeners = new Set<() => void>()

export const getChat = () => state

export function subscribe(l: () => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

function set(p: Partial<State>) {
  const was = state.unread
  state = { ...state, ...p, version: state.version + 1 }
  for (const l of listeners) l()
  if (state.unread !== was) told(state.unread)
}

const enc = new TextEncoder()
const dec = new TextDecoder()

// attach listens to a call's room (again after a rejoin, which is a new
// Room: the messages so far stay); unread hears the count of messages not
// seen yet.
export function attach(r: Room, unread: (n: number) => void) {
  room = r
  told = unread
  if (!since) since = Date.now()
  heard = false
  // A browser may hear only some time after the call says it is in: it
  // asks for the history until it has come.
  const ask = () => {
    if (room === r && !heard && r.remoteParticipants.size) void r.localParticipant.publishData(enc.encode('{"t":"a"}'), { reliable: true, topic: TOPIC }).catch(() => {})
  }
  r.on(RoomEvent.Connected, () => [1000, 3000, 8000].forEach((ms) => setTimeout(ask, ms)))
  r.on(RoomEvent.DataReceived, (payload: Uint8Array, p?: RemoteParticipant, _kind?: unknown, topic?: string) => {
    if (topic !== TOPIC || !p || room !== r) return
    received(payload, p, () => came(p))
  })
  // Once they can hear: what is sent before a newcomer's data channel is
  // open is dropped (Firefox and Safari open it after they are in).
  // ParticipantActive says so, before isActive does.
  const came = (p: Participant) => { if (room === r && keeper(r, p)) void handOver(r, p) }
  r.on(RoomEvent.ParticipantConnected, (p: RemoteParticipant) => { if (p.isActive) came(p) })
  r.on(RoomEvent.ParticipantActive, came)
}

// received takes one packet: a message, a history for this tab, or a
// newcomer's asking for one.
function received(payload: Uint8Array, p: Participant, asked: () => void) {
  let m: { t?: string; id?: string; text?: string; msgs?: Msg[] }
  try {
    m = JSON.parse(dec.decode(payload))
  } catch {
    return
  }
  if (m.t === 'a') asked()
  else if (m.t === 'm' && typeof m.id === 'string' && typeof m.text === 'string') {
    keep([{ id: m.id, from: p.identity, name: p.name || p.identity, text: m.text.slice(0, MAX_TEXT), at: Date.now(), mine: false }], true)
  } else if (m.t === 'h' && Array.isArray(m.msgs) && (p.joinedAt?.getTime() ?? Infinity) <= (room?.localParticipant.joinedAt?.getTime() ?? since)) {
    const me = room?.localParticipant.identity
    heard = true
    keep(m.msgs.filter(ok).map((x) => ({ ...x, text: x.text.slice(0, MAX_TEXT), mine: x.from === me })), false)
  }
}

// ok: a history's entry has the shape of a message.
const ok = (x: Msg) => !!x && typeof x.id === 'string' && typeof x.from === 'string' && typeof x.name === 'string' && typeof x.text === 'string' && typeof x.at === 'number'

// keep adds messages not held yet, in time order; new ones count as unread
// while the chat is closed.
function keep(add: Msg[], fresh: boolean) {
  const have = new Set(state.msgs.map((m) => m.id))
  const news = add.filter((m) => !have.has(m.id))
  if (!news.length) return
  const msgs = [...state.msgs, ...news].sort((a, b) => a.at - b.at).slice(-KEEP)
  set({ msgs, unread: state.open || !fresh ? state.unread : state.unread + news.filter((m) => !m.mine).length })
}

// keeper: of those in the call before the newcomer, this tab came first
// (ties by identity), so it is the one that hands over the chat.
function keeper(r: Room, newcomer: Participant): boolean {
  const mine = r.localParticipant.joinedAt?.getTime() ?? Date.now()
  const me = r.localParticipant.identity
  for (const p of r.remoteParticipants.values()) {
    if (p === newcomer) continue
    const t = p.joinedAt?.getTime() ?? Infinity
    if (t < mine || (t === mine && p.identity < me)) return false
  }
  return true
}

async function handOver(r: Room, p: Participant) {
  let part: string[] = []
  let size = 0
  const go = () => r.localParticipant.publishData(enc.encode(`{"t":"h","msgs":[${part.join(',')}]}`), { reliable: true, topic: TOPIC, destinationIdentities: [p.identity] })
    .catch(() => {})
  for (const { mine: _, ...m } of state.msgs) {
    const s = JSON.stringify(m)
    const n = enc.encode(s).length + 1
    if (part.length && size + n > LIMIT) {
      await go()
      part = []
      size = 0
    }
    part.push(s)
    size += n
  }
  if (part.length) await go()
}

// send says something to everyone in the call. False when it could not
// go (no call, or the data channel refused it).
export async function send(text: string): Promise<boolean> {
  const t = text.trim().slice(0, MAX_TEXT)
  const r = room
  if (!t || !r) return false
  const id = crypto.randomUUID()
  try {
    await r.localParticipant.publishData(enc.encode(JSON.stringify({ t: 'm', id, text: t })), { reliable: true, topic: TOPIC })
  } catch {
    return false
  }
  keep([{ id, from: r.localParticipant.identity, name: r.localParticipant.name || r.localParticipant.identity, text: t, at: Date.now(), mine: true }], true)
  return true
}

// setOpen: the chat's panel is open (its messages read) or closed.
export function setOpen(open: boolean) {
  set({ open, unread: open ? 0 : state.unread })
}

// reset forgets the chat: the call ended in this tab.
export function reset() {
  room = null
  since = 0
  set({ msgs: [], unread: 0, open: false })
  told = () => {}
}
