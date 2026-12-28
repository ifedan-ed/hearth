// Talk's calls in the tab (docs/plans/talk.md, section 6): the small part.
// It hears the call events, rings for a call someone starts, and mounts
// the call layer (Layer.tsx) on the page's body, outside every screen, so
// a call goes on while the person reads other chats or other apps. The
// call itself, with LiveKit's client, is live.ts: its own chunk, fetched
// only when a call is started or answered (never with Talk, never on the
// first page).
//
// Loaded by Talk's call buttons and by the shell when a call rings
// (Shell.tsx); its own listener hears every call event after that.
import { api } from '../../../api/client'
import { currentBoot } from '../../../lib/boot'
import { on } from '../../../lib/events'
import * as talk from '../store'
import type { Call, Room, TalkEvent } from '../store'

// RING_FOR: how long a call rings before it counts as unanswered here.
export const RING_FOR = 45_000

// Ringing is one call ringing for this person.
export type Ringing = { room: Room; call: Call }

type State = {
  // ringing: the calls ringing here; a chat's strip offers no Join for
  // one of them while it rings (lines.tsx), the ring's Answer is the way in.
  ringing: Ringing[]
  // live: a call is starting or going on in this tab (live.ts owns it).
  live: boolean
  // full: the call fills the screen; otherwise it is the small one.
  full: boolean
  // inCall: the call this tab is in or connecting to (live.ts), 0 for
  // none: its chat's strip offers no Join meanwhile (lines.tsx).
  inCall: number
  version: number
}

let state: State = { ringing: [], live: false, full: true, inCall: 0, version: 0 }
const listeners = new Set<() => void>()

export function getState() {
  return state
}

export function subscribe(l: () => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

function setState(p: Partial<State>) {
  // The call layer puts itself on the page, once, as it loads.
  if (p.live || p.ringing?.length) void import('./Layer')
  state = { ...state, ...p, version: state.version + 1 }
  for (const l of listeners) l()
}

const me = () => currentBoot()?.user?.id ?? 0

// ready opens Talk's keys and list in this tab (as Talk's screen does),
// once: a ring on another screen needs the chat's name, and a call needs
// the room's keys.
function ready(): Promise<void> {
  talk.wire()
  return talk.open(me())
}

// The media client, with the code to send a call notice, comes ahead of
// the press: as a call rings, or as the pointer reaches Call. A fetch cut
// off is tried again by the next.
let livePromise: Promise<typeof import('./roomCall')> | null = null
export const loadLive = () => (livePromise ??= import('./roomCall').catch((e) => {
  livePromise = null
  throw e
}))
const quiet = () => {}
const controls = (talk: import('./live').Talk) => ({ layer: setState, ringFor: RING_FOR, talk })

// Before live.ts takes ownership, a newer press or the page going away
// must still be able to cancel the wait for Talk and the call chunk.
let preparing = 0
// A start, a Join in a chat and an Answer on a ring share that wait.
export async function startCall(room: number, video: boolean, call?: Call) {
  if (call) stopRinging(call.id)
  const turn = ++preparing
  setState({ live: true, full: true })
  const [live] = await Promise.all([loadLive(), ready()])
  if (turn === preparing) await live.enter({ room, video, call }, controls(live.chat))
}

// resume comes back into the chat's call this tab was in when its page
// went (a reload: call/resume.ts); live.ts decides. The shell calls it as
// the page starts, only when the tab remembers a call.
export async function resume() {
  const turn = preparing
  const live = await loadLive()
  await live.resumeChat(controls(live.chat), ready, () => turn === preparing && !state.live)
}

// decline says no to a ringing call; the person's other tabs stop too.
export function decline(c: Call) {
  stopRinging(c.id)
  void api('POST', `/talk/rooms/${c.room}/calls/${c.id}/decline`).catch(quiet)
}

const timers = new Map<number, ReturnType<typeof setTimeout>>()

function stopRinging(call: number) {
  clearTimeout(timers.get(call))
  if (timers.delete(call)) setState({ ringing: state.ringing.filter((r) => r.call.id !== call) })
}

addEventListener('pagehide', () => {
  preparing++
  for (const id of timers.keys()) stopRinging(id)
  if (state.live && !state.inCall) setState({ live: false })
})

// onEvent is one call event. The shell hands over the first ring before
// this chunk listens itself, so a repeat is harmless.
export async function onEvent(ev: TalkEvent) {
  const c = ev.call
  if (ev.t !== 'call' || !c) return
  // Over, answered here or elsewhere, or said no to by the person on
  // another tab: it stops ringing.
  const stopped = c.endedAt || c.people.includes(me()) || ev.declined === me()
  if (stopped) stopRinging(c.id)
  livePromise?.then((l) => l.onEvent(ev)).catch(quiet)
  if (!ev.ring || stopped || c.startedBy === me() || timers.has(c.id)) return
  const until = Date.parse(c.startedAt) + RING_FOR
  const left = Math.min(RING_FOR, until - Date.now())
  if (!(left > 0)) return
  // Reserve the ring before opening Talk. A second delivery from the
  // shell shares the wait and a hang-up or answer can cancel it.
  const timer = setTimeout(() => stopRinging(c.id), left)
  timers.set(c.id, timer)
  loadLive().catch(quiet)
  const freshList = talk.state.status === 'idle' || talk.state.status === 'error'
  await ready()
  if (timers.get(c.id) !== timer) return
  const room = talk.roomOf(ev.room)
  // On a cold page a call may have ended while this chunk was loading.
  // The list we just requested then has no such call. A list already
  // being fetched when the ring came may predate the call.
  if (!room || talk.hasCallEnded(c.id) || Date.now() >= until || (freshList && !room.call) ||
      (room.call && (room.call.id !== c.id || room.call.people.includes(me())))) return stopRinging(c.id)
  setState({ ringing: [...state.ringing, { room, call: c }] })
}

on('talk', (ev: TalkEvent) => void onEvent(ev))
