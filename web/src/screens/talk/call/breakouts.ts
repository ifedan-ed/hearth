// Breakout rooms in a call (docs/decisions.md, "Talk's breakout rooms";
// internal/talk breakouts.go): the plan as this tab knows it, following
// it (moving into the room Hearth places this person in, and back), a
// host's changes and visits, broadcasts, and the timer.
//
// Hearth says "the plan changed" on the data channel of every room of the
// call (topic hearth.breakouts, a version only); this tab then reads the
// plan and, when the room it belongs in is not the one it is in, asks
// Hearth for a token for that room and moves (live.moveTo). A host
// stays where they are (the main room, or a room they visit) until the
// rooms close, when everyone comes back to the main room.
//
// A broadcast is the host's own words, so in a chat's call (end-to-end
// encrypted) Hearth never carries them: it gives the host's device a
// hidden, data-only ticket for each room, and the device sends the words
// into every room itself under the call's key (live.relay, topic
// hearth.say). A message on that topic counts only from a host's relay,
// whose identity LiveKit's server stamps ("relay-<host>").
//
// Its own chunk, loaded by the call's extras (Extras.tsx) for a call that
// can be split.
import { api, type Schemas } from '../../../api/client'
import * as live from './live'

export type Breakouts = Schemas['TalkBreakouts']
type Joining = Schemas['TalkJoining']
type Relay = Schemas['TalkBreakoutRelay']
export type Seat = Schemas['TalkBreakoutSeat']

// Topics: Hearth's word that the plan changed; a host's broadcast.
const CHANGED = 'hearth.breakouts'
const SAY = 'hearth.say'

// MAX_SAY bounds a broadcast (a data packet stays well under LiveKit's
// reliable limit).
export const MAX_SAY = 500

// MAX_ROOMS: as Hearth's (talk.MaxBreakoutRooms).
export const MAX_ROOMS = 50

// Said is a broadcast as shown: its words, who said it, when.
export type Said = { text: string; name: string; at: number }

type State = { plan: Breakouts | null; said: Said[]; version: number }

let state: State = { plan: null, said: [], version: 0 }
const listeners = new Set<() => void>()
let call = 0
let offs: (() => void)[] = []
let timer: ReturnType<typeof setTimeout> | undefined
// moving: a move under way (a second plan waits for it).
let moving: Promise<void> | null = null
// lastPart: the room this tab was in at the call's last change.
let lastPart = 0

export const getBreakouts = () => state

export function subscribe(l: () => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

function set(p: Partial<State>) {
  state = { ...state, ...p, version: state.version + 1 }
  for (const l of listeners) l()
}

// way is where this call's plan is asked (live.ts Way.breakouts).
function way() {
  const w = live.breakoutWay()
  const c = live.getLive()?.call
  return w && c ? { base: w.base(c), headers: w.headers() } : null
}

// A response belongs to the attempt and connection that requested it.
// The same call id can come back in a fresh tab connection.
function currentRoom() {
  const by = live.breakoutWay()
  const room = live.lkRoom()
  return () => !!by && by === live.breakoutWay() && room === live.lkRoom()
}

// ask asks the call's breakout rooms (path under them); askCall asks
// the call itself (End for everyone, its moderation: people.ts).
const ask = <T>(method: string, path: string, body?: unknown) => askCall<T>(method, '/breakouts' + path, body)

export function askCall<T>(method: string, path: string, body?: unknown): Promise<T> {
  const w = way()
  if (!w) return Promise.reject(new Error('Not in a call'))
  return api<T>(method, w.base + path, body, { headers: w.headers })
}

// follow starts following the plan of the call this tab is in (again
// after a new call); it reads it at once, since the rooms may be open.
export function follow() {
  const c = live.getLive()?.call?.id ?? 0
  if (c === call) return
  stop()
  call = c
  if (!c) return
  offs = [
    live.onData(CHANGED, () => void refresh()),
    live.onData(SAY, (payload, from) => heard(payload, from)),
    // Back in the main room by a rejoin (a lost connection): the plan
    // is read again and followed from there.
    live.subscribe(() => {
      const part = live.getLive()?.part ?? 0
      if ((live.getLive()?.call?.id ?? 0) !== call) return stop()
      if (part === 0 && lastPart !== 0 && !moving) void refresh()
      lastPart = part
    }),
  ]
  void refresh()
}

// stop forgets the call: it ended in this tab.
function stop() {
  for (const off of offs) off()
  offs = []
  call = 0
  clearTimeout(timer)
  if (state.plan || state.said.length) set({ plan: null, said: [] })
}

// refresh reads the plan and moves this tab where it belongs. Only the last
// one asked for counts: the lock and who draws change without a new version.
let asked = 0
export async function refresh() {
  const n = ++asked
  let plan: Breakouts
  try {
    plan = await ask<Breakouts>('GET', '')
  } catch {
    return
  }
  if (n === asked) apply(plan)
}

// apply takes a plan (read, or a host's change's answer): newer ones
// only, then the move it asks for and the timer's end.
function apply(plan: Breakouts) {
  if (state.plan && plan.version < state.plan.version) return
  set({ plan })
  live.setSplit(plan.open)
  clearTimeout(timer)
  // At the timer's end the plan is read again: Hearth closes the rooms for
  // the first device that asks after it.
  if (plan.open && plan.endsAt) timer = setTimeout(() => void refresh(), Math.max(0, Date.parse(plan.endsAt) - Date.now()) + 500)
  void go(() => target(state.plan ?? plan))
}

// target is the room this tab should be in: a person's own; for a host,
// where they are while the rooms are open (the main room once closed).
function target(plan: Breakouts): number {
  const here = live.getLive()?.part ?? 0
  if (plan.host) return plan.open && here <= plan.rooms ? here : 0
  return plan.room
}

// go moves this tab into a room of the call, unless it is there. A plan's
// room is worked out once the move under way is over: before, a host on the
// way back would still be in the room they left, and be taken there again.
async function go(to: number | (() => number)) {
  const by = live.breakoutWay()
  while (moving) await moving
  const n = typeof to === 'number' ? to : to()
  if (by !== live.breakoutWay() || (live.getLive()?.part ?? 0) === n || !live.getLive()) return
  const current = currentRoom()
  moving = (async () => {
    try {
      const j = await ask<Joining>('POST', '/join', { room: n })
      if (current()) await live.moveTo(j, n)
    } catch {
      // The plan moved on meanwhile: its own change brings the next move.
    }
  })()
  await moving
  moving = null
}

// The host's changes: each answers with the plan, taken at once.

export const open = async (p: { rooms: number; random: boolean; seats?: Seat[]; minutes: number }) =>
  apply(await ask<Breakouts>('POST', '', { rooms: p.rooms, random: p.random, seats: p.seats ?? [], minutes: p.minutes }))

export const place = async (seats: Seat[]) => apply(await ask<Breakouts>('PUT', '/seats', { seats }))

export const setTimer = async (minutes: number) => apply(await ask<Breakouts>('PUT', '/timer', { minutes }))

export const close = async () => apply(await ask<Breakouts>('POST', '/close'))

// endForAll is the host ending the call for everyone (every room): the
// others hear it as the call over and say Call ended; here it ends at
// once. Over already (another host was first) ends it here too.
export async function endForAll() {
  const current = currentRoom()
  await askCall('POST', '/end').catch(() => {})
  if (current()) await live.hangUp()
}

// visit takes a host into room n (0: back to the main room).
export const visit = (n: number) => go(n)

const enc = new TextEncoder()
const dec = new TextDecoder()

// broadcast says text in every room of the call (the host's own room
// too), by the host's tickets.
export async function broadcast(text: string) {
  const t = text.trim().slice(0, MAX_SAY)
  if (!t) return
  const current = currentRoom()
  const r = await ask<Relay>('POST', '/relay')
  if (!current()) return
  await live.relay(r.url, r.tickets.map((x) => x.token), SAY, enc.encode(JSON.stringify({ text: t, at: Date.now() })))
}

// heard takes a broadcast from a host's relay; anything else on the topic
// is dropped.
function heard(payload: Uint8Array, from: string) {
  const hosts = state.plan?.hosts ?? []
  const host = Number(from.startsWith('relay-') ? from.slice(6) : NaN)
  if (!hosts.includes(host)) return
  let m: { text?: unknown; at?: unknown }
  try {
    m = JSON.parse(dec.decode(payload))
  } catch {
    return
  }
  if (typeof m.text !== 'string' || !m.text) return
  const name = state.plan?.people.find((p) => p.who === host)?.name ?? ''
  set({ said: [...state.said, { text: m.text.slice(0, MAX_SAY), name, at: Date.now() }].slice(-5) })
}

// dismiss takes a broadcast off the screen.
export const dismiss = (s: Said) => set({ said: state.said.filter((x) => x !== s) })

// mayDraw: whether someone may draw on the whiteboard, which a host may keep
// to the hosts.
export const mayDraw = (identity: string) => state.plan?.board !== false || state.plan.hosts.includes(Number(identity))

// roomName is how a room is named on screen.
export const roomName = (n: number) => (n === 0 ? 'Main room' : `Room ${n}`)
