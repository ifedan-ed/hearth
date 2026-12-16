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
import { api, type Schemas } from '../../../api/client'
import { currentBoot } from '../../../lib/boot'
import { on } from '../../../lib/events'
import * as talk from '../store'
import { call as crypt, csrf } from '../crypt'
import type { Call, TalkEvent } from '../store'

// RING_FOR: how long a call rings before it counts as unanswered here.
export const RING_FOR = 45_000

// Ringing is one call ringing for this person.
export type Ringing = { room: number; call: Call; name: string; video: boolean }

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

export function setState(p: Partial<State>) {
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

// sendCallNotice seals and sends a call's notice with a new media key
// made in the worker (call: a call's first, ref 0; callkey: the next,
// ref the first's seq), making the room's next key generation first when
// it must (a new chat, someone left): the key goes only to who is in the
// room now. Gives the notice's seq and client id, which the worker keeps
// the key under. Here, not in the store: only calls send it, and the
// chat's first use stays smaller.
async function sendCallNotice(id: number, ref: number, payload: { notice: 'call' | 'callkey'; video?: boolean; n?: number }) {
  await talk.startPromise
  const room = talk.state.rooms.find((r) => r.id === id)
  if (!room) throw new Error('That chat is not there')
  const gen = talk.sealGen(room)
  const generation = gen !== 0 && gen !== room.gen ? await talk.makeGeneration(id, gen) : undefined
  const sealed = await crypt('callSeal', { room: id, gen, ref, payload })
  const sent = await api<Schemas['TalkSent']>('POST', `/talk/rooms/${id}/messages`, { body: sealed.body, ...(generation ? { generation } : {}) })
  if (generation) {
    talk.setState({ rooms: talk.state.rooms.map((r) => (r.id === id ? { ...r, gen, rotate: false } : r)) })
    if (talk.joinable(room) && talk.sealedCopy) void crypt('putCopies', { room: id, gens: [gen], csrf: csrf() }).catch(() => {})
  }
  return { seq: sent.seq, client: sealed.client }
}

// ctl is what a chat's call is handed (live.ts Ctl): the layer, the
// ring's length and the store's functions it uses, named one by one so
// the bundler keeps no more of the store than before.
const ctl = { layer: setState, ringFor: RING_FOR, talk: { roomOf: talk.roomOf, callKey: talk.callKey, sendCallNotice, applyCall: talk.applyCall } }

// live is the call's chunk, fetched on the first start or answer.
let livePromise: Promise<typeof import('./live')> | null = null
export const loadLive = () => (livePromise ??= import('./live'))

// startCall starts a call in a chat, or joins the one going on there.
export async function startCall(room: number, video: boolean) {
  mount()
  setState({ live: true, full: true })
  const [live] = await Promise.all([loadLive(), ready()])
  await live.enter({ room, video }, ctl)
}

// joinCall joins a call going on in a chat (Join in the chat, Answer on a
// ring).
export async function joinCall(room: number, call: Call, video: boolean) {
  stopRinging(call.id)
  mount()
  setState({ live: true, full: true })
  const [live] = await Promise.all([loadLive(), ready()])
  await live.enter({ room, video, call }, ctl)
}

// resume comes back into the chat's call this tab was in when its page
// went (a reload: call/resume.ts); live.ts decides. The shell calls it as
// the page starts, only when the tab remembers a call.
export const resume = async () => (await loadLive()).resumeChat(ctl, async () => (await ready(), mount()))

// decline says no to a ringing call; the person's other tabs stop too.
export function decline(r: Ringing) {
  stopRinging(r.call.id)
  void api('POST', `/talk/rooms/${r.room}/calls/${r.call.id}/decline`).catch(() => {})
}

const timers = new Map<number, ReturnType<typeof setTimeout>>()

function stopRinging(call: number) {
  clearTimeout(timers.get(call))
  timers.delete(call)
  if (state.ringing.some((r) => r.call.id === call)) setState({ ringing: state.ringing.filter((r) => r.call.id !== call) })
}

// onEvent is one call event. The shell hands over the first ring before
// this chunk listens itself, so a repeat is harmless.
export async function onEvent(ev: TalkEvent) {
  const c = ev.call
  if (ev.t !== 'call' || !c) return
  // Over, answered here or elsewhere, or said no to by the person on
  // another tab: it stops ringing.
  if (c.endedAt || c.people.includes(me()) || ev.declined === me()) stopRinging(c.id)
  if (livePromise) void livePromise.then((l) => l.onEvent(ev))
  if (!ev.ring || c.startedBy === me() || c.endedAt || state.ringing.some((r) => r.call.id === c.id)) return
  if (Date.now() - new Date(c.startedAt).getTime() > RING_FOR) return
  await ready()
  const room = talk.roomOf(ev.room)
  if (!room) return
  const name = room.kind === 'direct' ? room.peer?.displayName || room.peer?.username || 'Call' : room.name
  mount()
  setState({ ringing: [...state.ringing, { room: ev.room, call: c, name, video: c.video }] })
  timers.set(c.id, setTimeout(() => stopRinging(c.id), RING_FOR))
}

// mount puts the call layer on the page once.
let mounted = false
function mount() {
  if (mounted) return
  mounted = true
  void import('./Layer').then((m) => m.mountLayer())
}

on('talk', (ev: TalkEvent) => void onEvent(ev))
