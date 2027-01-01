// Polls in a call (docs/decisions.md, "Talk's calls: lock, polls, who
// draws"): a host asks a question with choices, one or several to pick,
// named or anonymous; everyone in the room votes; the host sees the votes
// come in and closes the poll, which shows everyone the results and writes
// them in the chat.
//
// It goes between the devices over the room's data channel (topic
// hearth.poll), under the call's key in a chat's call, so Hearth never sees
// a question or a vote:
//   {"t":"p","poll":{...}}         a host's poll, taken from a host alone;
//   {"t":"v","id":..,"pick":[..]}  a vote, to the host who asked alone;
//   {"t":"r","id":..,"counts":[..],"voters":n,"names":[[..]]}
//                                  the results, as the poll closes;
//   {"t":"q"}                      someone came in and asks for the polls.
// The host who asked counts: a later vote of the same person replaces
// theirs, and the results of an anonymous poll carry numbers only. That
// host's tab holds the poll, also over a reload; while they are in another
// room or gone, nobody can vote. Part of the call's extras, for a call
// whose hosts every device knows (breakouts.ts).
import * as bo from './breakouts'
import * as live from './live'
import { eachRoom } from './rooms'

const TOPIC = 'hearth.poll'
const KEPT = 'hearth-call-polls'
export const MAX_QUESTION = 300
export const MAX_CHOICE = 120
export const MAX_CHOICES = 10
// LiveKit's reliable limit is 15 KB: names that do not fit stay out.
const LIMIT = 14_000

export type Poll = {
  id: string
  q: string
  choices: string[]
  multi: boolean
  anon: boolean
  // by: the host who asked; mine: in this tab.
  by: string
  byName: string
  mine: boolean
  pick: number[]
  // The results: for the one who asked as they come in, else once closed.
  counts: number[]
  voters: number
  names: string[][]
  closed: boolean
}
type Vote = { name: string; pick: number[] }
type State = { polls: Poll[]; fresh: string[]; open: boolean }

// fresh: what this person has not seen: a poll asked, or its results.
let state: State = { polls: [], fresh: [], open: false }
// votes: of the polls asked here, each voter's by identity.
let votes: Record<string, Record<string, Vote>> = {}
let call = 0
const listeners = new Set<() => void>()
const enc = new TextEncoder()
const dec = new TextDecoder()

export const getPolls = () => state
export function subscribe(l: () => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

function set(p: Partial<State>) {
  state = { ...state, ...p }
  const polls = state.polls.filter((x) => x.mine)
  if (call && polls.length) sessionStorage.setItem(KEPT, JSON.stringify({ call, polls, votes }))
  for (const l of listeners) l()
}

function put(p: Poll, fresh = false) {
  const had = state.polls.some((x) => x.id === p.id)
  set({
    polls: had ? state.polls.map((x) => (x.id === p.id ? p : x)) : [...state.polls, p],
    fresh: fresh && !state.open && !state.fresh.includes(p.id) ? [...state.fresh, p.id] : state.fresh,
  })
}

async function publish(m: object, to?: string) {
  const r = live.lkRoom()
  if (!r) throw new Error('Not in a call')
  await r.localParticipant.publishData(enc.encode(JSON.stringify(m)), { reliable: true, topic: TOPIC, destinationIdentities: to ? [to] : undefined })
}

/** setOpen: the panel is open (nothing unseen) or closed. */
export const setOpen = (open: boolean) => set({ open, fresh: open ? [] : state.fresh })
/** seen takes a poll's notice away. */
export const seen = (id: string) => set({ fresh: state.fresh.filter((x) => x !== id) })
/** reachable: the one who counts the poll is in this room. */
export const reachable = (p: Poll) => p.mine || !!live.lkRoom()?.remoteParticipants.has(p.by)

// follow starts with the call this tab is in, once for each.
export function follow() {
  const c = live.getLive()?.call?.id ?? 0
  if (!c || c === call) return
  call = c
  votes = {}
  let polls: Poll[] = []
  try {
    const kept = JSON.parse(sessionStorage.getItem(KEPT) ?? 'null')
    if (kept?.call === c) ({ polls, votes } = kept)
  } catch { /* nothing kept */ }
  set({ polls, fresh: [] })
  const off = live.onData(TOPIC, heard)
  eachRoom(() => {
    // In the room and knowing its hosts: ask for their polls, give ours.
    // Never before the room is fully there: LiveKit's client keeps the
    // failure of a first message sent too early, and sends nothing after.
    let met = false
    const meet = () => {
      const l = live.getLive()
      if (met || !bo.getBreakouts().plan || l?.phase !== 'in' || l.reconnecting) return
      met = true
      void publish({ t: 'q' }).catch(() => {})
      for (const p of state.polls) if (p.mine) void give(p).catch(() => {})
    }
    const stops = [bo.subscribe(meet), live.subscribe(meet)]
    meet()
    return () => stops.forEach((stop) => stop())
  }, () => {
    off()
    if (call !== c) return
    call = 0
    votes = {}
    sessionStorage.removeItem(KEPT)
    set({ polls: [], fresh: [], open: false })
  })
}

// give tells a room, or someone new in it, of a poll asked here.
async function give(p: Poll, to?: string) {
  const { id, q, choices, multi, anon, byName } = p
  await publish({ t: 'p', poll: { id, q, choices, multi, anon, byName } }, to)
  if (p.closed) await publish(resultsOf(p), to)
}

const texts = (x: unknown, n: number, max: number): string[] => Array.isArray(x)
  ? x.slice(0, n).map((s) => typeof s === 'string' ? s.slice(0, max) : '') : []

function heard(payload: Uint8Array, from: string) {
  let m: Record<string, unknown>
  try {
    m = JSON.parse(dec.decode(payload))
  } catch {
    return
  }
  const host = !!bo.getBreakouts().plan?.hosts.includes(Number(from))
  if (m.t === 'q' && from) {
    for (const p of state.polls) if (p.mine) void give(p, from).catch(() => {})
  } else if (m.t === 'v') {
    const p = state.polls.find((x) => x.id === m.id && x.mine && !x.closed)
    const pick = p && Array.isArray(m.pick) ? p.choices.map((_, i) => i).filter((i) => (m.pick as unknown[]).includes(i)) : []
    if (!p || !pick.length || (!p.multi && pick.length > 1)) return
    count(p, from, live.lkRoom()?.remoteParticipants.get(from)?.name || 'Someone', pick)
  } else if (m.t === 'p' && host) {
    const x = m.poll as Partial<Poll> | null
    const choices = texts(x?.choices, MAX_CHOICES, MAX_CHOICE)
    if (!x || typeof x.id !== 'string' || typeof x.q !== 'string' || choices.length < 2 || state.polls.some((p) => p.id === x.id)) return
    put({ id: x.id, q: x.q.slice(0, MAX_QUESTION), choices, multi: x.multi === true, anon: x.anon === true, by: from,
      byName: typeof x.byName === 'string' ? x.byName : '', mine: false, pick: [], counts: [], voters: 0, names: [], closed: false }, true)
  } else if (m.t === 'r') {
    const p = state.polls.find((x) => x.id === m.id && x.by === from && !x.mine && !x.closed)
    if (!p) return
    const counts = Array.isArray(m.counts) ? m.counts : []
    const names = Array.isArray(m.names) ? m.names : []
    put({ ...p, closed: true, voters: Number(m.voters) || 0, counts: p.choices.map((_, i) => Number(counts[i]) || 0),
      names: p.anon ? [] : p.choices.map((_, i) => texts(names[i], 5000, 200)) }, true)
  }
}

// count takes one person's vote into a poll asked here.
function count(p: Poll, who: string, name: string, pick: number[]) {
  const held = { ...votes[p.id], [who]: { name, pick } }
  votes = { ...votes, [p.id]: held }
  const all = Object.values(held)
  const of = p.choices.map((_, i) => all.filter((v) => v.pick.includes(i)))
  put({ ...p, counts: of.map((v) => v.length), voters: all.length, names: p.anon ? [] : of.map((v) => v.map((x) => x.name)),
    pick: who === p.by ? pick : p.pick })
}

function resultsOf(p: Poll) {
  const m = { t: 'r', id: p.id, counts: p.counts, voters: p.voters, names: p.names }
  return enc.encode(JSON.stringify(m)).length > LIMIT ? { ...m, names: [] } : m
}

/** ask puts a new poll to everyone in the room. */
export async function ask(q: string, choices: string[], multi: boolean, anon: boolean) {
  const me = live.lkRoom()?.localParticipant
  if (!me) throw new Error('Not in a call')
  const clean = choices.map((c) => c.trim()).filter(Boolean)
  const p: Poll = { id: crypto.randomUUID(), q: q.trim(), choices: clean, multi, anon, by: me.identity, byName: me.name || '', mine: true,
    pick: [], counts: clean.map(() => 0), voters: 0, names: [], closed: false }
  await give(p)
  put(p)
}

/** vote sends this person's pick; another one replaces it. */
export async function vote(p: Poll, pick: number[]) {
  const me = live.lkRoom()?.localParticipant
  if (!me) return
  if (p.mine) return count(p, me.identity, me.name || 'Host', pick)
  await publish({ t: 'v', id: p.id, pick }, p.by)
  put({ ...p, pick })
}

/** close ends a poll asked here: its results to everyone, and the chat. */
export async function close(p: Poll) {
  const done = { ...p, closed: true }
  await publish(resultsOf(done))
  put(done)
  const room = live.getLive()?.room
  if (room) await (await import('../store')).send(room, textOf(done))
  else await (await import('./chat')).send(textOf(done))
}

/** share is a choice's part of those who voted, in percent. */
export const share = (p: Poll, i: number) => Math.round(((p.counts[i] ?? 0) / Math.max(1, p.voters)) * 100)
export const votersOf = (p: Poll) => `${p.voters} ${p.voters === 1 ? 'person' : 'people'} voted`

/** textOf is a closed poll as a message. */
export const textOf = (p: Poll) => [`Poll: ${p.q}`,
  ...p.choices.map((c, i) => `- ${c}: ${p.counts[i]} (${share(p, i)}%)${p.names[i]?.length ? `, ${p.names[i].join(', ')}` : ''}`),
  '', votersOf(p)].join('\n')
