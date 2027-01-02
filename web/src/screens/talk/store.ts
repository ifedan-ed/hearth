// Talk's state in the tab: the person's rooms, the messages of the rooms
// opened, the outbox, typing and presence, kept in step with the server
// through the one event stream (lib/events, event "talk") and caught up
// from the API whenever the stream (re)connects ("hello").
//
// Order is the server's sequence number per room, the only order; a
// message being sent shows at the end until the server numbers it. Sends
// are sealed in the worker and kept in its outbox until the server takes
// them, so a lost connection or a reload sends them later, and a resend is
// stored once (the client id).
//
// Reactions are messages too (kind 4, about the message their ref names),
// but they are folded into the messages they are about (reacts) rather
// than shown: per person, emoji and message the one with the highest
// sequence number says whether it is on, so pages arriving in any order
// (a newer page first, then older ones) fold to the same state.
//
// Deletions are messages too (kind 3, naming the sender's own message by
// its ref; the server keeps the message and refuses a deletion of anyone
// else's): the message named leaves the room and its thread, at once on
// the sender's device and by the stream on every other. Pages load newest
// first, so a deletion can come before the message it names: each room's
// deletions are kept (removed) and every page loaded after is cleared of
// what they name.
//
// Threads (docs/plans/talk.md, "Threads and send later"): a reply in a
// thread is a written message whose ref names its root. The chat's pages
// leave replies out; the root carries its thread's count (thread), and a
// thread's own messages are loaded when it is opened (openThread) into
// threadStates, with their reactions folded into the room's reacts like
// any other.
//
// Components read slices through useRooms / useRoom (useSyncExternalStore),
// so a message in one room redraws that room and the list's one row, and
// typing in the composer redraws nothing here.
import { useSyncExternalStore } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { on } from '../../lib/events'
import { delivery, fromList, receipt } from './counts'
import { toast } from '../../ui/ui'
import { call, TalkCryptError } from './crypt'
import type { Marks, Rich } from './media/types'
import { pollOf, type PollData } from './bots/poll'
import { sayTyping, typingSent } from './typing'
import type { Opened, Payload } from './worker'

type RoomView = Schemas['TalkRoomView']
type List = Schemas['TalkList']
type Wire = Schemas['TalkMessage']
type Presence = Schemas['TalkPresenceState']

// Msg is one message as the room shows it.
export type Msg = {
  seq: number
  sender: number
  at: string
  kind: number
  client: string
  text: string
  // ok: false when it did not open (shown as such, never hidden).
  ok: boolean
  // edited: its writer changed its words since (an edit, kind 2).
  edited?: boolean
  // pending: in the outbox, not yet numbered; failed: refused for good.
  pending?: boolean
  failed?: string
  // bot: "copilot" for the Copilot's answer, sealed and sent by the
  // device of the member who asked (shown as the Copilot's, asked by
  // them); notice: a line about the room ("copilot", with on).
  bot?: string
  // botName: the name of what the server wrote it as (a bot, the
  // Copilot in a Standard room; sender 0); from: the writer's name when no
  // member wrote it (a guest, someone in an imported chat); guest: a
  // guest by link wrote it; refused: the Copilot could not answer.
  botName?: string
  from?: string
  guest?: boolean
  refused?: boolean
  // poll: a /poll's question and options, voted on by reactions
  // (bots/poll.ts).
  poll?: PollData
  notice?: string
  on?: boolean
  // secs: how long messages stay, on the line that says it changed.
  secs?: number
  // rich: a GIF, a sealed picture or a comic (media/types.ts).
  rich?: Rich
  // video: a call's line ("call"), a video call.
  video?: boolean
  // ref: the thread's root a reply is in (0 in the chat); thread: a
  // root's count, last reply and unread; title: a thread started with a
  // title ("Create a thread").
  ref?: number
  thread?: Thread
  title?: string
  // reply: the message this one quotes (its number, writer and words).
  reply?: { seq: number; from: string; text: string }
  // fwd: forwarded, from whoever wrote it first (docs/talk-format.md).
  fwd?: string
}

// Thread is what a root shows of its thread.
export type Thread = Schemas['TalkThreadInfo']

// Call is a call as the server tells it (internal/talk calls.go).
export type Call = Schemas['TalkCall']

// Room is a room in the list, with its last line opened.
export type Room = RoomView & { preview: string; previewMine: boolean; typing: number[]; readMsgs?: number }

// Reaction is one emoji on a message and who gave it, in the order given.
export type Reaction = { emoji: string; users: number[] }

// KIND_MESSAGE is a written message, KIND_EDIT new words for one (the
// apps' Edit), KIND_DELETE a deletion of one, KIND_REACTION a reaction
// (docs/talk-format.md); only written messages are listed.
export const KIND_MESSAGE = 1
const KIND_EDIT = 2
export const KIND_DELETE = 3
export const KIND_REACTION = 4
const KIND_NOTICE = 5

// RoomState: the written messages loaded, the reactions on them by
// message, and the lowest and highest sequence numbers loaded of any kind
// (paging goes by those, not by the messages shown). upTo: everything up
// to this number is here. maxSeq can be past it: a message of the stream
// says nothing of those before it, which a lost connection may have kept
// back, so catching up goes by upTo.
type RoomState = {
  messages: Msg[]; reacts: Map<number, Reaction[]>; more: boolean; loading: boolean; error?: string; version: number
  minSeq: number; maxSeq: number; upTo: number
  // calls: the calls the loaded call lines start, by their notice's seq.
  calls: Map<number, Call>
}

type State = {
  status: 'idle' | 'opening' | 'ready' | 'error'
  error?: string
  me: number
  rooms: Room[]
  // calls: this server has calls (the Call buttons show).
  calls: boolean
  // asking: people of other servers who ask to chat (far.tsx).
  asking: Schemas['TalkAsking'][]
  version: number
}

const listeners = new Set<() => void>()
export let state: State = { status: 'idle', me: 0, rooms: [], calls: false, asking: [], version: 0 }
export const roomStates = new Map<number, RoomState>()
// endedCalls: calls known to be over; a later word of one as going on is
// an older state (applyCall).
const endedCalls = new Set<number>()
// A decline or hang-up can get here before a successful join response.
// The call layer checks the same history the chat uses, once per ticket.
export const hasCallEnded = (id: number) => endedCalls.has(id)
const typingTimers = new Map<string, ReturnType<typeof setTimeout>>()
let keysTo = 0
export let opened: number | null = null
// sealedCopy: the person keeps Hearth's sealed copy of their unlock key,
// so their device may make an open conversation's sealed copy too (the
// server could open those keys already; docs/plans/talk.md, section 4a).
let sealedCopy = false
export const keepsSealedCopy = () => sealedCopy

function emit() {
  for (const l of listeners) l()
}

function setState(p: Partial<State>) {
  state = { ...state, ...p, version: state.version + 1 }
  emit()
}

// Keep other room objects stable, so their memoised rows stay put.
export function updateRoom(id: number, change: (room: Room) => Room) {
  setState({ rooms: state.rooms.map((r) => r.id === id ? change(r) : r) })
}

export function roomState(id: number): RoomState {
  let r = roomStates.get(id)
  if (!r) {
    r = { messages: [], reacts: new Map(), more: true, loading: false, version: 0, minSeq: 0, maxSeq: 0, upTo: 0, calls: new Map() }
    roomStates.set(id, r)
  }
  return r
}

export function setRoom(id: number, p: Partial<RoomState>) {
  roomStates.set(id, { ...roomState(id), ...p, version: roomState(id).version + 1 })
  emit()
}

export const subscribe = (l: () => void) => {
  listeners.add(l)
  return () => listeners.delete(l)
}

// useTalk is the list's state.
export function useTalk(): State {
  return useSyncExternalStore(subscribe, () => state)
}

const empty: RoomState = { messages: [], reacts: new Map(), more: true, loading: true, version: -1, minSeq: 0, maxSeq: 0, upTo: 0, calls: new Map() }

// useRoomMessages is one room's messages.
export function useRoomMessages(id: number | null): RoomState {
  return useSyncExternalStore(subscribe, () => (id === null ? empty : roomStates.get(id) ?? empty))
}

// words is a payload's field read as text. What a member sent may be made by
// hand, so a field can be anything: one of another type is left out, or
// drawing it would take the whole screen away from everyone in the chat.
const words = (v: unknown) => (typeof v === 'string' ? v : '')

// toMsg is a message as shown: what it says, or that it did not open.
export function toMsg(w: { seq: number; sender: number; at: string; kind: number; thread?: Thread }, o: Opened | undefined): Msg {
  const p = o?.ok ? o.payload : undefined
  const m: Msg = { seq: w.seq, sender: w.sender, at: w.at, kind: w.kind, client: o?.client ?? '', text: words(p?.text), ok: !!o?.ok }
  if (o?.ref) m.ref = o.ref
  if (w.thread) m.thread = w.thread
  if (words(p?.title)) m.title = p!.title
  if (p?.reply && typeof p.reply.seq === 'number') m.reply = { seq: p.reply.seq, from: words(p.reply.from), text: words(p.reply.text) }
  if (typeof p?.bot === 'string') m.bot = p.bot
  // A name in the payload counts only on a message no member sent (the
  // server's: a bot, a guest); a member is named by their account.
  if (w.sender <= 0) {
    if (typeof p?.botName === 'string') m.botName = p.botName
    if (typeof p?.from === 'string') m.from = p.from
    if (p?.guest === true) m.guest = true
  }
  if (p?.failed === true && m.bot) m.refused = true
  if (w.sender === 0 && p?.poll) m.poll = pollOf(p.poll)
  if (p) m.rich = carried(p)
  // Forwarded: whose message it was where it came from.
  if (typeof p?.fwd?.from === 'string') m.fwd = p.fwd.from
  if (w.kind === KIND_NOTICE && p?.notice) {
    m.notice = p.notice
    m.on = p.on === true
    if (typeof p.seconds === 'number') m.secs = p.seconds
    if (p.notice === 'call') m.video = p.video === true
  }
  return m
}

// sound: what a part says in words is text, and its numbers are no objects.
const WORDS = /^(name|mime|title|alt|sub|url|text|site|webp|kind)$/
const sound = (p: object): boolean => Object.entries(p).every(([k, v]) => v == null || typeof v === 'string' ||
  (!WORDS.test(k) && (typeof v !== 'object' || !/^(id|num|w|h|size|dur|wave|key)$/.test(k)) && (k !== 'pic' || sound(v))))
// part is a payload's part when it is sound and has the texts it needs.
const part = <T extends object>(p: T | undefined, ...needs: Array<keyof T>) =>
  (p && sound(p) && needs.every((k) => typeof p[k] === 'string') ? p : undefined)

// richOf is what of a payload is media, each part only as it can be drawn.
// carried is the same for a message that may carry none.
const carried = (p: Rich) => (p.gif || p.pic || p.file || p.voice || p.card || p.preview ? richOf(p) : undefined)
export const richOf = (p: Rich): Rich => ({
  gif: part(p.gif), pic: part(p.pic), xkcd: part(p.xkcd), sticker: typeof p.sticker === 'object' ? part(p.sticker) : p.sticker,
  file: part(p.file, 'name', 'mime'), voice: part(p.voice), card: part(p.card, 'title', 'url'), preview: part(p.preview),
})

// Opened messages as a room takes them: the written ones to list, the
// reactions to fold, and the range of sequence numbers they cover.
// replies: written messages in a thread (the chat's pages have none; a
// thread's page and the stream do).
// deletes: the deletions, each with the message it names and its sender;
// edits: new words for a message, with its sender and the edit's number.
type Batch = {
  msgs: Msg[]; replies: Msg[]; reactions: Array<{ seq: number; sender: number; ref: number; emoji: string; on: boolean }>
  deletes: Array<{ sender: number; ref: number }>; edits: Array<{ seq: number; sender: number; ref: number; text?: string }>
  min: number; max: number
}

type WireLike = { seq: number; sender: number; at: string; kind: number; ref?: number; thread?: Thread }

function batch(ws: WireLike[], os: Array<Opened | undefined>): Batch {
  const out: Batch = { msgs: [], replies: [], reactions: [], deletes: [], edits: [], min: 0, max: 0 }
  ws.forEach((w, i) => {
    const o = os[i]
    if (w.seq) {
      out.min = out.min ? Math.min(out.min, w.seq) : w.seq
      out.max = Math.max(out.max, w.seq)
    }
    if (w.kind === KIND_REACTION) {
      // A reaction that did not open, or names no emoji, changes nothing.
      const emoji = o?.ok ? words(o.payload?.emoji) : ''
      if (emoji && o!.ref > 0) out.reactions.push({ seq: w.seq, sender: w.sender, ref: o!.ref, emoji, on: o!.payload?.on !== false })
    } else if (w.kind === KIND_EDIT) {
      // New words count from the opened (signed) header, and only for the
      // writer's own message (./edits checks).
      if (o?.ok && o.ref > 0) out.edits.push({ seq: w.seq, sender: w.sender, ref: o.ref, text: o.payload?.text })
    } else if (w.kind === KIND_DELETE) {
      // The message it names is read from the opened (signed, in an
      // Encrypted room) header; one that did not open removes nothing.
      if (o?.ok && o.ref > 0) out.deletes.push({ sender: w.sender, ref: o.ref })
    } else if (w.kind === KIND_MESSAGE || w.kind === KIND_NOTICE) {
      // A call's new key is no line of its own.
      const m = toMsg(w, o)
      if (w.kind === KIND_MESSAGE && (w.ref ?? o?.ref ?? 0) > 0) out.replies.push({ ...m, ref: w.ref || o?.ref })
      else if (m.notice !== 'callkey') out.msgs.push(m)
    }
  })
  return out
}

// The reactions as given, per room: message, then emoji, then person, to
// the latest reaction's sequence number and whether it is on.
const given = new Map<number, Map<number, Map<string, Map<number, { seq: number; on: boolean }>>>>()

// fold applies reactions to a room's reacts, making a new array only for
// the messages they change (their rows redraw; the others keep theirs).
export function fold(id: number, reactions: Batch['reactions'], into: Map<number, Reaction[]>): Map<number, Reaction[]> {
  if (!reactions.length) return into
  let room = given.get(id)
  if (!room) given.set(id, (room = new Map()))
  const touched = new Set<number>()
  for (const r of reactions) {
    let msg = room.get(r.ref)
    if (!msg) room.set(r.ref, (msg = new Map()))
    let emoji = msg.get(r.emoji)
    if (!emoji) msg.set(r.emoji, (emoji = new Map()))
    const had = emoji.get(r.sender)
    if (had && had.seq >= r.seq) continue
    emoji.set(r.sender, { seq: r.seq, on: r.on })
    touched.add(r.ref)
  }
  if (!touched.size) return into
  const out = new Map(into)
  for (const ref of touched) {
    // Emoji in the order first given, people likewise.
    const list: Array<Reaction & { first: number }> = []
    for (const [emoji, by] of room.get(ref)!) {
      const on = [...by].filter(([, v]) => v.on).sort((a, b) => a[1].seq - b[1].seq)
      if (on.length) list.push({ emoji, users: on.map(([u]) => u), first: on[0][1].seq })
    }
    list.sort((a, b) => a.first - b.first)
    if (list.length) out.set(ref, list.map(({ emoji, users }) => ({ emoji, users })))
    else out.delete(ref)
  }
  return out
}

// removed: each room's deletions known, by the message named, to the
// person who deleted it (only a message of theirs is taken away; the
// server refuses any other, and the device checks it again here), or
// ANYONE for one the person removed for themselves (./removing).
export const ANYONE = Infinity
export const removed = new Map<number, Map<number, number>>()

// hooks.edited gives messages their writers' edits (kind 2: the apps'
// Edit). Set by ./edits, which is loaded with the first edit read: edits
// are rare and the chat's first use stays small. (The web read no edits
// before, so words changed on a phone stayed the old ones here.)
// card puts the card of a link into what is sent, and gives what seals the
// card's picture into the room when the message's turn comes (./previews,
// loaded with the first link written).
// threads applies kept to a room's loaded threads (./threadload, without
// which none is loaded).
export const hooks: {
  threads?: (id: number) => void
  edited?: (id: number, msgs: Msg[]) => Msg[]
  card?: (id: number, thread: number, text: string, extra: Rich) => ((shown: Msg) => Promise<void>) | undefined
} = {}

// kept is msgs without the ones deleted or the quotes of them, with their
// edits (the same array when the room has neither).
export function kept(id: number, msgs: Msg[]): Msg[] {
  const r = removed.get(id)
  const out = r?.size ? msgs.flatMap((m) => {
    const by = r.get(m.seq)
    return by === ANYONE || by === m.sender ? [] : r.has(m.reply?.seq ?? 0) ? { ...m, reply: undefined } : m
  }) : msgs
  return hooks.edited ? hooks.edited(id, out) : out
}

// applyDeletes keeps a room's deletions and takes the messages they name
// out of the room and its loaded threads; edits go to ./edits.
export function applyDeletes(id: number, ds: Batch['deletes'], es: Batch['edits'] = []) {
  if (es.length) void import('./edits').then((m) => m.applyEdits(id, es))
  if (!ds.length) return
  let r = removed.get(id)
  if (!r) removed.set(id, (r = new Map()))
  for (const d of ds) r.set(d.ref, d.sender)
  rekeep(id)
}

// rekeep applies kept to a room and its loaded threads.
export function rekeep(id: number) {
  const rs = roomStates.get(id)
  if (rs) {
    const ms = kept(id, rs.messages)
    if (ms !== rs.messages) setRoom(id, { messages: ms })
  }
  hooks.threads?.(id)
}

// take puts a batch into a room: written messages in order (merge), the
// reactions folded, the deletions applied, the loaded range widened.
function take1(id: number, b: Batch) {
  applyDeletes(id, b.deletes, b.edits)
  const rs = roomState(id)
  const p: Partial<RoomState> = {}
  if (b.reactions.length) p.reacts = fold(id, b.reactions, rs.reacts)
  if (b.min) p.minSeq = rs.minSeq ? Math.min(rs.minSeq, b.min) : b.min
  if (b.max) p.maxSeq = Math.max(rs.maxSeq, b.max)
  if (Object.keys(p).length) setRoom(id, p)
  if (b.msgs.length) merge(id, b.msgs)
  void callsOf(id, b.msgs)
}

// callsOf fetches the calls of call lines just loaded that the room does
// not know yet: a request only in a chat that has had calls.
async function callsOf(id: number, msgs: Msg[]) {
  const known = roomState(id).calls
  await fetchCalls(id, msgs.filter((m) => m.notice === 'call' && m.seq && !known.has(m.seq)).map((m) => m.seq))
}

// staleCalls fetches again the calls a chat's lines hold as going on that
// the list no longer has going on: they ended while this tab missed the
// event (asleep, offline, the stream reconnecting), and a line must not
// stay "going on" after a call is over.
function staleCalls(rooms: RoomView[]) {
  for (const r of rooms) {
    const rs = roomStates.get(r.id)
    if (!rs) continue
    const seqs = [...rs.calls.values()].filter((c) => !c.endedAt && c.id !== r.call?.id).map((c) => c.startSeq)
    void fetchCalls(r.id, seqs)
  }
}

async function fetchCalls(id: number, seqs: number[]) {
  if (!seqs.length) return
  const got = await api<Schemas['TalkCallsOutputBody']>('GET', `/talk/rooms/${id}/calls?seqs=${seqs}`).catch(() => null)
  if (!got?.calls.length) return
  const calls = new Map(roomState(id).calls)
  for (const c of got.calls) calls.set(c.startSeq, c)
  setRoom(id, { calls })
}

// ------------------------------------------------------------- opening --

let boot: { user: number } | null = null
let startPromise: Promise<void> | null = null

// open starts Talk in this tab: the device's keys (kept, or opened from
// the server's sealed copy, or made for a first visit), then the list.
export function open(user: number): Promise<void> {
  if (startPromise && boot?.user === user) return startPromise
  boot = { user }
  setState({ status: 'opening', me: user })
  startPromise = (async () => {
    try {
      // The keystore opens in the worker while the list is fetched, with
      // the number of keys this browser held last time as the guess; a
      // wrong guess (another tab took keys since) costs one more request.
      const guess = readHint(user)
      // Marks for the speed test (talk.spec.ts): where opening spends its time.
      performance.mark('talk-open')
      const [kept, first] = await Promise.all([
        call('start', { user }).finally(() => performance.mark('talk-keystore')),
        api<List>('GET', `/talk/rooms?keysAfter=${guess}`).then((l) => {
          performance.mark('talk-list')
          // The chats are shown at once (names, times, unread counts); each
          // last line follows when the keystore has opened.
          if (!state.rooms.length) setState({ rooms: l.rooms.map((r) => ({ ...r, preview: '', previewMine: false, typing: [] })) })
          return l
        }),
      ])
      keysTo = kept.ready ? kept.keysTo : 0
      let list = keysTo === guess ? first : await api<List>('GET', `/talk/rooms?keysAfter=${keysTo}`)
      if (!list.me.ready || !kept.ready || kept.tag !== list.me.tag) {
        // A first visit, a new device or a new sign-in (./enrol).
        await (await import('./enrol')).enrol(user, list.me)
        if (!list.me.ready || keysTo !== 0) {
          keysTo = 0
          list = await api<List>('GET', '/talk/rooms?keysAfter=0')
        }
      }
      await take(list)
      performance.mark('talk-ready')
      setState({ status: 'ready', error: undefined })
      if (missed) {
        missed = false
        void refresh()
      }
      void flushOutbox()
    } catch (e) {
      startPromise = null
      setState({ status: 'error', error: e instanceof Error ? e.message : String(e) })
    }
  })()
  return startPromise
}

// The keys-held number as a hint in localStorage (not a secret: how many
// room keys the server has handed out to this person, at most), so the
// list can be asked for before the keystore has opened. Missing or
// refused storage just means a guess of 0 and, at worst, a second request.
const hintKey = (user: number) => `hearth-talk-keys-to:${user}`
function readHint(user: number): number {
  try {
    return Number(localStorage.getItem(hintKey(user))) || 0
  } catch {
    return 0
  }
}
function writeHint(user: number, n: number) {
  try {
    localStorage.setItem(hintKey(user), String(n))
  } catch {
    // Storage refused (a private window): the next open guesses 0.
  }
}

function recentFirst(a: Room, b: Room) {
  return Number(b.favourite) - Number(a.favourite) || b.lastAt.localeCompare(a.lastAt) || b.id - a.id
}

// take applies a room list from the server: keys first, then the lines.
async function take(list: List) {
  sealedCopy = list.me.sealedCopy
  // Encrypted chats between servers name themselves by other numbers.
  if (list.rooms.some((r) => r.sealing)) await call('far', { rooms: list.rooms })
  if (list.signers.length) await call('signers', { signers: list.signers })
  if (list.keys.length || list.keysTo !== keysTo) {
    const k = await call('keys', { keys: list.keys, keysTo: list.keysTo })
    keysTo = k.keysTo
    writeHint(state.me, keysTo)
    // Rooms whose keys just came (a pending member given them): what was
    // loaded before them did not open; load it again.
    // What is still being sent stays: it is only here.
    for (const room of new Set(list.keys.map((x) => x.room))) {
      const waiting = roomStates.get(room)?.messages.filter((m) => m.pending)
      if (!waiting) continue
      roomStates.delete(room)
      if (waiting.length) setRoom(room, { messages: waiting })
      if (opened === room) void openRoom(room)
    }
  }
  // Each room's kind is what this device knows it as (kinds.ts), learned
  // at first sight and after the keys above: never the list's word of the
  // moment, so a room cannot be turned Standard from outside.
  const standard = new Set(list.rooms.length ? await call('rooms', { rooms: list.rooms.map((r) => ({ id: r.id, standard: r.standard })) }) : [])
  const lasts = list.rooms.filter((r) => r.last).map((r) => ({ ...r.last!, room: r.id }))
  const lines = lasts.length ? await call('open', { messages: lasts }) : []
  const byRoom = new Map(lines.map((o) => [o.room, o]))
  const prev = new Map(state.rooms.map((r) => [r.id, r]))
  let changedOrder = false
  const rooms = list.rooms.map((r): Room => {
    const o = byRoom.get(r.id)
    const old = prev.get(r.id)
    // An event can carry a newer line while the list opens. Still apply
    // the list's other changes, for example Mute or a new room name.
    const ahead = old && old.lastSeq > r.lastSeq
    if (ahead) changedOrder = true
    return {
      ...r, standard: standard.has(r.id),
      last: ahead ? old.last : r.last,
      lastAt: ahead ? old.lastAt : r.lastAt,
      preview: ahead ? old.preview : o?.ok ? lineOf(o.payload) : r.last ? 'Message' : '',
      previewMine: ahead ? old.previewMine : r.last?.sender === state.me,
      typing: old?.typing ?? [],
      ...fromList(r, old),
      peerRead: Math.max(old?.peerRead ?? 0, r.peerRead ?? 0),
      // A list asked for before a call's end came after it: not going on.
      call: r.call && endedCalls.has(r.call.id) ? undefined : r.call,
    }
  })
  if (changedOrder) rooms.sort(recentFirst)
  setState({ rooms, calls: list.calls, asking: list.asking ?? [] })
  // A chat the person deleted, back with a new message.
  if (rooms.some((r) => r.cleared)) void import('./cleared').then((m) => m.drop(rooms), () => {})
  // Messages the person removed for themselves while this tab missed it.
  const behind = rooms.filter((r) => roomStates.has(r.id) && r.removed !== prev.get(r.id)?.removed)
  if (behind.length) void import('./removing').then((m) => m.catchUp(behind)).catch(() => {
    // The next list asks again.
    for (const r of behind) updateRoom(r.id, (x) => ({ ...x, removed: -1 }))
  })
  staleCalls(rooms)
  // Members waiting for keys get those this device holds.
  if (list.requests.length) void generations().then((g) => g.answerRequests(list.requests)).catch(() => {})
  // Messages to send later whose room's keys moved on: this device seals
  // them again (later.ts, its own chunk, fetched only then).
  const stale = rooms.filter((r) => r.scheduledStale > 0).map((r) => r.id)
  if (stale.length) void import('./later').then((l) => l.resealStale(stale))
}

// refresh fetches the list again (a room changed, the stream came back).
let refreshing: Promise<void> | null = null
let again = false
export function refresh(): Promise<void> {
  if (state.status !== 'ready') return Promise.resolve()
  if (refreshing) {
    again = true
    return refreshing
  }
  refreshing = (async () => {
    try {
      await take(await api<List>('GET', `/talk/rooms?keysAfter=${keysTo}`))
    } finally {
      refreshing = null
      if (again) {
        again = false
        void refresh()
      }
    }
  })()
  return refreshing
}

// ------------------------------------------------------------ messages --

const pageOf = (id: number, which: string) => api<Schemas['TalkPage']>('GET', `/talk/rooms/${id}/messages?${which}`)
const lastPage = (id: number) => pageOf(id, 'limit=50')
// early: the page of the chat clicked last while Talk still opens. Let go
// if the stream had news meanwhile, which nobody took: it may lack them.
// One that failed is let go of too, and asked for again.
let early: ReturnType<typeof lastPage> | null = null

// openRoom loads a room's last page (once) and catches up after.
export async function openRoom(id: number) {
  opened = id
  // A chat clicked while the keystore still opens waits for it; its page
  // is fetched meanwhile.
  const asked = state.status === 'opening' ? early = lastPage(id) : null
  asked?.catch(() => { early = null })
  await startPromise
  const rs = roomState(id)
  if (rs.upTo && rs.messages.length && !rs.loading) {
    await catchUp(id)
    return
  }
  setRoom(id, { loading: true })
  try {
    const page = await (asked && asked === early ? asked : lastPage(id))
    const b = await openPage(id, page)
    b.msgs.reverse()
    const now = roomState(id)
    const pending = now.messages.filter((m) => m.pending)
    // Messages that came by the event stream while the page was fetched
    // and opened, newer than its newest, stay: replaced by the page, a
    // message posted just after the page was read was lost from the room
    // until it was opened again (a person's own "turned Copilot on" line,
    // talk.spec on GitHub: the room reloads when the list brings keys).
    const newer = now.messages.filter((m) => !m.pending && m.seq > b.max)
    given.delete(id)
    applyDeletes(id, b.deletes, b.edits)
    setRoom(id, { messages: kept(id, [...b.msgs, ...newer, ...pending]), reacts: fold(id, b.reactions, new Map()), minSeq: b.min, maxSeq: Math.max(b.max, now.maxSeq), upTo: b.max,
      more: page.more, loading: false, error: undefined })
    void callsOf(id, b.msgs)
  } catch (e) {
    setRoom(id, { loading: false, error: e instanceof Error ? e.message : String(e) })
  }
}

export function closeRoom(id: number) {
  if (opened === id) opened = null
}

export async function openPage(room: number, page: Schemas['TalkPage']): Promise<Batch> {
  if (page.signers.length) await call('signers', { signers: page.signers })
  if (!page.messages.length) return batch([], [])
  const b = batch(page.messages, await call('open', { room, messages: page.messages }))
  // Before it shows: quotes of messages that expired go with them.
  if (roomOf(room)?.removed) await import('./removing').then((m) => m.quotes(room, b))
  return b
}

// older loads the page before the first message shown.
export async function older(id: number) {
  const rs = roomState(id)
  if (rs.loading || !rs.more || !rs.minSeq) return
  setRoom(id, { loading: true })
  try {
    const page = await pageOf(id, `before=${rs.minSeq}&limit=50`)
    const b = await openPage(id, page)
    const now = roomState(id)
    applyDeletes(id, b.deletes, b.edits)
    setRoom(id, { messages: kept(id, [...b.msgs.reverse(), ...now.messages]), reacts: fold(id, b.reactions, now.reacts),
      minSeq: b.min || now.minSeq, more: page.more, loading: false })
    void callsOf(id, b.msgs)
  } catch {
    setRoom(id, { loading: false })
  }
}

// catchUp fetches what came after the last message held without a gap
// (after being offline, or a missed event). A chat that was empty, or
// whose first page failed, is loaded again.
async function catchUp(id: number): Promise<void> {
  for (;;) {
    const { upTo, loading } = roomState(id)
    if (!upTo) return loading ? undefined : openRoom(id)
    const page = await pageOf(id, `after=${upTo}&limit=200`)
    if (!page.messages.length) return
    const b = await openPage(id, page)
    take1(id, b)
    setRoom(id, { upTo: b.max })
    if (!page.more) return
  }
}

// merge puts numbered messages in order, replacing the pending one with
// the same client id, never twice.
export function merge(id: number, msgs: Msg[]) {
  const rs = roomState(id)
  const have = new Set(rs.messages.filter((m) => !m.pending).map((m) => m.seq))
  const fresh = kept(id, msgs).filter((m) => !have.has(m.seq))
  if (!fresh.length) return
  const clients = new Set(fresh.map((m) => m.client))
  const numbered = [...rs.messages.filter((m) => !m.pending), ...fresh].sort((a, b) => a.seq - b.seq)
  const pending = rs.messages.filter((m) => m.pending && !clients.has(m.client))
  const top = Math.max(...fresh.map((m) => m.seq))
  setRoom(id, { messages: [...numbered, ...pending], maxSeq: Math.max(rs.maxSeq, top), minSeq: rs.minSeq || Math.min(...fresh.map((m) => m.seq)) })
}

// ------------------------------------------------------------- threads --

// ThreadState: a thread's root and its replies loaded, oldest first.
export type ThreadState = { root?: Msg; messages: Msg[]; loading: boolean; more: boolean; maxSeq: number; error?: string; version: number }
export const threadStates = new Map<string, ThreadState>()
export const tkey = (id: number, root: number) => `${id}/${root}`
// viewingThread: the thread open on screen (its replies are read as they come).
let viewingThread = ''

function threadState(id: number, root: number): ThreadState {
  return threadStates.get(tkey(id, root)) ?? { messages: [], loading: false, more: false, maxSeq: 0, version: 0 }
}

export function setThread(id: number, root: number, p: Partial<ThreadState>) {
  const t = threadState(id, root)
  threadStates.set(tkey(id, root), { ...t, ...p, version: t.version + 1 })
  emit()
}

// mergeThread puts numbered replies in order, replacing the pending one
// with the same client id.
export function mergeThread(id: number, root: number, msgs: Msg[]) {
  const t = threadState(id, root)
  const have = new Set(t.messages.filter((m) => !m.pending).map((m) => m.seq))
  const fresh = kept(id, msgs).filter((m) => !have.has(m.seq))
  if (!fresh.length) return
  const clients = new Set(fresh.map((m) => m.client))
  const numbered = [...t.messages.filter((m) => !m.pending), ...fresh].sort((a, b) => a.seq - b.seq)
  setThread(id, root, { messages: [...numbered, ...t.messages.filter((m) => m.pending && !clients.has(m.client))], maxSeq: Math.max(t.maxSeq, ...fresh.map((m) => m.seq)) })
}

// viewThread says which thread is open on screen (threadload.ts, which
// loads a thread: it is in the thread panel's lazy chunk, as only the
// panel opens one).
export function viewThread(id: number, root: number) {
  viewingThread = tkey(id, root)
}

export function closeThread(id: number, root: number) {
  if (viewingThread === tkey(id, root)) viewingThread = ''
}

// setThreadInfo changes a loaded root's thread line, in the chat and the
// thread panel.
export function setThreadInfo(id: number, root: number, f: (t: Thread) => Thread) {
  const rs = roomStates.get(id)
  if (rs?.messages.some((m) => m.seq === root)) {
    setRoom(id, { messages: rs.messages.map((m) => (m.seq === root ? { ...m, thread: f(m.thread ?? { replies: 0, lastAt: m.at, unread: 0 }) } : m)) })
  }
  const t = threadStates.get(tkey(id, root))
  if (t?.root) setThread(id, root, { root: { ...t.root, thread: f(t.root.thread ?? { replies: 0, lastAt: t.root.at, unread: 0 }) } })
}

// onReply takes a reply from the stream: into its thread if loaded, onto
// its root's count, and towards the person's unread when they are in the
// thread and not looking at it.
function onReply(ev: TalkEvent, m: Msg) {
  const root = m.ref!
  if (threadStates.has(tkey(ev.room, root))) mergeThread(ev.room, root, [m])
  const looking = viewingThread === tkey(ev.room, root) && document.visibilityState === 'visible'
  const counts = m.sender !== state.me && !looking && !!ev.following?.includes(state.me)
  setThreadInfo(ev.room, root, (t) => ({ replies: ev.replies ?? t.replies + 1, lastAt: m.at, unread: m.sender === state.me ? 0 : t.unread + (counts ? 1 : 0) }))
  if (counts) updateRoom(ev.room, (r) => ({ ...r, threadUnread: r.threadUnread + 1 }))
  // Its panel is open, so the chunk is here.
  if (looking && m.sender !== state.me) void import('./threadload').then((l) => l.readThread(ev.room, root))
}

// ready is Talk opened in this tab (the keys, the list).
export const ready = () => startPromise ?? Promise.resolve()

// --------------------------------------------------------------- sending --

// send seals text into a room and sends it; it shows at once (the same
// frame as Enter) and stays in the outbox until the server takes it.
export async function send(id: number, text: string, extra: { bot?: string; for?: number; title?: string; reply?: Msg['reply']; fwd?: { from: string } } & Rich = {}, given?: string, thread = 0) {
  typingSent(id)
  const seal = hooks.card?.(id, thread, text, extra)
  await startPromise
  const room = roomOf(id)
  const rich = carried(extra)
  if (!room || (!text.trim() && !rich)) return
  const at = new Date().toISOString()
  // given: the client id of a message already shown (the Copilot's
  // answer being written), which this send takes over.
  const client = given ?? newClient()
  const list = messageList(id, thread)
  const shown: Msg = { seq: 0, sender: state.me, at, kind: 1, client, text, ok: true, pending: true,
    bot: extra.bot, rich, title: extra.title, reply: extra.reply, ref: thread || undefined, fwd: extra.fwd?.from }
  replaceList(id, thread, given && list.some((m) => m.client === client)
    ? list.map((m) => m.client === client ? shown : m) : [...list, shown])
  // Shown at once above; sealed and posted after the room's sends before
  // it (inOrder), so the server numbers them in the order they were
  // written.
  const sent = await inOrder(id, async () => {
    try {
      // Older ones a lost connection kept back go first; while they
      // cannot, this one waits behind them.
      const list = messageList(id, thread)
      const older = list.slice(0, list.findIndex((m) => m.client === client)).some((m) => m.pending && !m.failed)
      const held = older && (await flushOutbox()?.catch(() => undefined))?.has(id)
      // The message is shown already; its card's picture joins it now.
      await seal?.(shown)
      // A room whose key generation must be made first (new, or someone
      // left): the generation is made before sealing, with the message.
      // Read in turn, so two first messages never make a generation each.
      const now = roomOf(id) ?? room
      const gen = sealGen(now)
      const generation = gen !== 0 && gen !== now.gen ? await (await generations()).makeGeneration(id, gen) : undefined
      const sealed = await call('seal', { room: id, gen, kind: 1, ref: thread, payload: { v: 1, text, ...extra }, client })
      // Fetched with a message that carries something, never for words.
      const media = rich && (await import('./media/types')).marks(rich)
      await call('outboxPut', { client, room: id, body: sealed.body, at: Date.now(), media })
      if (held) return
      return await deliver(id, client, sealed.body, generation, thread, media)
    } catch (e) {
      fail(id, client, e, thread)
      return undefined
    }
  })
  // "@Copilot ..." in an Encrypted room the Copilot is in: this device
  // asks for the answer once the question is in the room (bot.ts, its own
  // chunk). In a Standard room the server answers by itself.
  if (sent && !extra.bot && room.copilot && !room.standard && asksCopilot(text)) void import('./bot').then((b) => b.answer(id, text, sent!))
  return sent
}

// sending holds each room's last send still going. A person's messages
// went out side by side before: each sealed and posted on its own, so
// two written quickly could be numbered by the server in the other order
// (the room then showed message 9 after 10; talk.spec's speed test, on
// GitHub). Each send now starts when the one before it in the room has
// been posted (or has failed), as the outbox flushes after a reload.
const sending = new Map<number, Promise<unknown>>()

// inOrder runs work after the room's earlier sends, and returns its result.
export function inOrder<T>(id: number, work: () => Promise<T>): Promise<T> {
  const done = (sending.get(id) ?? Promise.resolve()).then(work)
  const tail = done.catch(() => {})
  sending.set(id, tail)
  // The map keeps no finished room.
  void tail.then(() => { if (sending.get(id) === tail) sending.delete(id) })
  return done
}

// lineOf is a message as one line of the chat list: its text, or what it
// carries.
export function lineOf(p: Payload | undefined): string {
  if (!p) return ''
  if (words(p.text)) return p.text!
  const r = richOf(p)
  if (r.xkcd) return `xkcd: ${r.xkcd.title}`
  if (r.voice) return 'Voice message'
  if (r.card) return r.card.title
  if (r.file) return r.file.name
  if (r.gif) return r.gif.kind === 'sticker' ? 'Sticker' : 'GIF'
  return r.pic ? (r.sticker ? 'Sticker' : 'Picture') : ''
}

// asksCopilot: a message that starts by naming the Copilot.
export const asksCopilot = (text: string) => /^\s*@copilot\b/i.test(text)

// newClient is a message's client id: 16 random bytes in hex.
export const newClient = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), (x) => x.toString(16).padStart(2, '0')).join('')

export const roomOf = (id: number) => state.rooms.find((r) => r.id === id)
export const me = () => state.me

// Making a room's keys is a chunk of its own: a chat's first message,
// and the next after somebody left.
const generations = () => import('./generation')

// deliver posts a sealed message; on success it is numbered (unless the
// event did it first) and leaves the outbox. again: what sends it once
// more when the room's keys moved on (a written message is sent again
// from what the room shows of it); null: it is not sent again.
export async function deliver(id: number, client: string, body: string, generation?: unknown, thread = 0, media?: string | Marks, again?: (() => void) | null): Promise<number | undefined> {
  try {
    const sent = await api<Schemas['TalkSent']>('POST', `/talk/rooms/${id}/messages`, { body, ...(generation ? { generation } : {}), ...(typeof media === 'string' ? { media } : media) })
    await call('outboxDelete', { client })
    const pending = messageList(id, thread).find((m) => m.pending && m.client === client)
    if (pending && thread) mergeThread(id, thread, [{ ...pending, pending: false, failed: undefined, seq: sent.seq, at: sent.at }])
    else if (pending) merge(id, [{ ...pending, pending: false, failed: undefined, seq: sent.seq, at: sent.at }])
    const room = roomOf(id)
    if (room && generation) (await generations()).generationSent(room, (generation as { gen: number }).gen)
    return sent.seq
  } catch (e) {
    // Refused: for good, or to be sealed again (./outbox).
    if (e instanceof ApiError && e.status >= 400 && e.status < 500) await (await import('./outbox')).refused(id, client, e, thread, again)
    // Offline or the server away: it stays pending (0) and goes on
    // reconnect, or before the room's next message. One the server alone
    // fails at holds up no other.
    else if (!(e instanceof ApiError && e.status === 500)) return 0
  }
}

export function messageList(id: number, thread: number) {
  return (thread ? threadState(id, thread) : roomState(id)).messages
}

export function replaceList(id: number, thread: number, messages: Msg[]) {
  if (thread) setThread(id, thread, { messages })
  else setRoom(id, { messages })
}

// retry sends a message that failed once more (./outbox).
export const retry = (id: number, client: string, thread = 0) => import('./outbox').then((m) => m.retry(id, client, thread))

export function fail(id: number, client: string, e: unknown, thread = 0) {
  const why = e instanceof ApiError || e instanceof TalkCryptError ? e.message : 'Not sent'
  if (e instanceof TalkCryptError) toast(why)
  replaceList(id, thread, messageList(id, thread).map((m) => (m.client === client ? { ...m, failed: why } : m)))
}

// flushOutbox sends what waited (after a reload or a lost connection):
// ./outbox, fetched only when something did. What cannot go now stays for
// the next time the connection is back; the rooms of those are returned.
let flushing: Promise<Set<number> | undefined> | undefined
function flushOutbox() {
  if (state.status !== 'ready') return
  return flushing ??= call('outboxAll', undefined)
    .then(async (items) => items.length ? (await import('./outbox')).flush(items) : undefined)
    .finally(() => { flushing = undefined })
}

// -------------------------------------------------------- read and typing --

// Only an acknowledged read advances the room. One write at a time per
// room, including a tab switch or another message while it is in flight.
const reading = new Map<number, Promise<void>>()

async function sendRead(id: number, seq: number) {
  const reply = await api<Schemas['TalkReadOutputBody']>('PUT', `/talk/rooms/${id}/read`, { seq }, { signal: AbortSignal.timeout(15_000) })
  if (!Number.isSafeInteger(reply.seq) || reply.seq < seq) throw new Error('Read was not confirmed')
  // The event also gives the exact message count. It can arrive first,
  // or another device may have moved the read point further meanwhile.
  updateRoom(id, (r) => receipt(r, reply.seq))
}

// watchRead follows the end of the rendered conversation. A hidden tab, a filtered list or a reader up
// in the history cannot acknowledge a new message out of sight.
export function watchRead(id: number, seq: number, edge: HTMLElement) {
  let visible = false
  let active = true
  let timer: ReturnType<typeof setTimeout> | undefined
  let attempt = 0
  const delays = [250, 800, 2500, 7500, 20000]
  const wanted = () => active && visible && document.visibilityState === 'visible' && opened === id &&
    state.rooms.some((r) => r.id === id && (r.readSeq < seq || (seq >= r.lastSeq && (r.unread > 0 || r.unreadMark))))
  function schedule() {
    clearTimeout(timer)
    if (attempt < delays.length && wanted()) timer = setTimeout(report, delays[attempt])
  }
  async function report() {
    if (!wanted()) return
    let pending = reading.get(id)
    if (!pending) {
      pending = sendRead(id, seq).finally(() => reading.delete(id))
      reading.set(id, pending)
    }
    try {
      await pending
    } catch (e) {
      if (e instanceof ApiError && e.status < 500 && e.status !== 408 && e.status !== 429) return
      attempt++
    }
    // A previous write may have covered an earlier message only.
    schedule()
  }
  function resume() {
    attempt = 0
    schedule()
  }
  const io = new IntersectionObserver((entries) => {
    visible = entries[entries.length - 1].isIntersecting
    resume()
  })
  io.observe(edge)
  const off = on('hello', resume)
  document.addEventListener('visibilitychange', resume)
  window.addEventListener('online', resume)
  return () => {
    active = false
    io.disconnect()
    clearTimeout(timer)
    off()
    document.removeEventListener('visibilitychange', resume)
    window.removeEventListener('online', resume)
  }
}

// typing tells the room the person is typing (typing.ts: how often).
export function typing(id: number) {
  if (sayTyping(id)) void api('POST', `/talk/rooms/${id}/typing`).catch(() => {})
}

// -------------------------------------------------------------- the stream --

export type TalkEvent = {
  t: string; room: number; message?: Wire; signer?: Schemas['TalkSigner']; user?: number; seq?: number; n?: number; presence?: Presence
  call?: Call; ring?: boolean; rekey?: boolean; declined?: number
  // A reply's thread: its replies now and who is in it; a thread read;
  // a reply deleted: its root and the replies left.
  // removed for the person alone: the messages (n: how many in all).
  replies?: number; following?: number[]; root?: number; seqs?: number[]
  // One sent at its time, not by the person now.
  later?: boolean
  // bot: with typing, the server's Copilot writes (Standard rooms).
  bot?: string
}

async function onMessage(ev: TalkEvent) {
  const w = ev.message!
  // At once, not when it is opened below: the next message's typing may
  // come meanwhile, and stays. A reply in a thread ends it too.
  setTyping(ev.room, w.sender, false)
  if (ev.signer) await call('signers', { signers: [ev.signer] })
  let [o] = await call('open', { room: ev.room, messages: [w] })
  // A message of a generation this device has no key for yet (the room's
  // first, made by the sender with it, or the next after someone left):
  // the list brings the key, then it opens.
  const had = roomOf(ev.room)
  // Twice at most: a refresh already under way may have started before
  // the key existed, and the one queued after it brings it.
  for (let i = 0; i < 2 && !o?.ok && had && w.gen > had.gen; i++) {
    await refresh()
    ;[o] = await call('open', { room: ev.room, messages: [w] })
  }
  if (!roomOf(ev.room)) {
    void refresh()
    return
  }
  const b = batch([w], [o])
  // The next number: nothing is missing before it.
  const rs = roomStates.get(ev.room)
  if (rs?.upTo === w.seq - 1) rs.upTo = w.seq
  // A deletion: out of the room and its threads, and the list's line
  // fetched again when it may have been the message deleted. A reply's:
  // the server names its root and the replies left (none: absent), so
  // the root's count in the chat drops whether the thread is open or not
  // (and its unread, never more than the replies left).
  if (b.deletes.length) {
    applyDeletes(ev.room, b.deletes)
    if (ev.root) setThreadInfo(ev.room, ev.root, (t, n = ev.replies ?? 0) => ({ ...t, replies: n, unread: Math.min(t.unread, n) }))
    void refresh()
  }
  if (b.replies.length) {
    onReply(ev, b.replies[0])
    if (w.sender === state.me) {
      updateRoom(ev.room, (r) => receipt(r, w.seq, ev.n))
    }
    return
  }
  if (roomStates.has(ev.room) && roomState(ev.room).version >= 0) take1(ev.room, b)
  // Only a written message is unread, moves the room up and is its line;
  // a reaction changes only the sequence number read up to.
  const written = w.kind === KIND_MESSAGE && !w.ref
  const rooms = state.rooms.map((r) => {
    if (r.id !== ev.room) return r
    const mine = w.sender === state.me
    const { arrived, counts } = delivery(r, w.seq, ev.n, written, mine, ev.later)
    if (!arrived) return { ...r, ...counts }
    return {
      ...r, ...counts, last: w, lastAt: w.at,
      preview: o?.ok ? lineOf(o.payload) : 'Message', previewMine: mine,
    }
  })
  if (written) rooms.sort(recentFirst)
  setState({ rooms })
}

// setTyping shows someone writing in a room, for five seconds from their
// last word of it, or no longer.
function setTyping(room: number, user: number, on: boolean) {
  const key = `${room}/${user}`
  clearTimeout(typingTimers.get(key))
  if (on) typingTimers.set(key, setTimeout(() => setTyping(room, user, false), 5000))
  if (!!roomOf(room)?.typing.includes(user) === on) return
  updateRoom(room, (r) => ({ ...r, typing: on ? [...r.typing, user] : r.typing.filter((u) => u !== user) }))
}

// The Copilot writing in a Standard room is "user" 0.
const onTyping = (ev: TalkEvent) => setTyping(ev.room, ev.bot ? 0 : ev.user!, true)

function onRead(ev: TalkEvent) {
  // The other person of a direct chat read on: the quiet read mark.
  if (ev.user !== state.me) {
    updateRoom(ev.room, (r) => r.kind === 'direct' && r.peer?.user === ev.user ? { ...r, peerRead: Math.max(r.peerRead ?? 0, ev.seq!) } : r)
    return
  }
  // n: the written messages read; the rest of msgs is unread.
  updateRoom(ev.room, (r) => receipt(r, ev.seq!, ev.n))
}

// onCall keeps a call's state: the room's call going on (none once it
// ended) and the call line's. Ringing, keys and the call itself are the
// call screen's (call/), which hears the same events.
function onCall(ev: TalkEvent) {
  applyCall(ev.call!)
  // A list on its way may be from before the call, and would take it away.
  if (refreshing) again = true
}

// applyCall takes a call's state as the server gave it (an event, or the
// answer to hanging up, which needs no event to show the line at once).
// An ended call never comes back as going on: an older state arriving
// after the end (events and answers cross) is dropped.
export function applyCall(c: Call) {
  if (c.endedAt) endedCalls.add(c.id)
  else if (endedCalls.has(c.id)) return
  updateRoom(c.room, (r) => c.endedAt ? (r.call?.id === c.id ? { ...r, call: undefined } : r) : { ...r, call: c })
  const rs = roomStates.get(c.room)
  if (rs) setRoom(c.room, { calls: new Map(rs.calls).set(c.startSeq, c) })
}


function onPresence(ev: TalkEvent) {
  const p = ev.presence!
  setState({ rooms: state.rooms.map((r) => (r.peer?.user === p.user ? { ...r, peer: { ...r.peer, presence: p } } : r)) })
}

let wired = false
// missed: a Talk event came while Talk was still opening.
let missed = false
// wire listens to the stream once per tab.
export function wire() {
  if (wired) return
  wired = true
  on('talk', (ev: TalkEvent) => {
    // While Talk opens, what changed is fetched again once it is open (a
    // key given to this person meanwhile must not be missed).
    if (state.status !== 'ready') {
      missed = true
      early = null
      return
    }
    switch (ev.t) {
      case 'message':
        void onMessage(ev)
        break
      case 'typing':
        onTyping(ev)
        break
      case 'read':
        onRead(ev)
        break
      case 'presence':
        onPresence(ev)
        break
      case 'call':
        onCall(ev)
        break
      case 'thread_read':
        setThreadInfo(ev.room, ev.root!, (t) => ({ ...t, unread: 0 }))
        void refresh()
        break
      case 'removed':
        void import('./removing').then((m) => m.onRemoved(ev))
        break
      default:
        void refresh()
    }
  })
  // The stream (re)connected, or the network came back under a stream that
  // seemed to live on (its news may have come while nothing could be
  // fetched): whatever was missed comes from the API.
  const back = () => {
    early = null
    if (state.status !== 'ready') return
    void refresh().then(async () => {
      // A chat that is gone meanwhile holds up no other's messages.
      if (opened !== null) await catchUp(opened).catch(() => {})
      const [room, root] = viewingThread.split('/').map(Number)
      if (root) void import('./threadload').then((l) => l.openThread(room, root))
      await flushOutbox()
    }).catch(() => {})
  }
  on('hello', back)
  addEventListener('online', back)
  // Away counts from five minutes: its code can wait one.
  setTimeout(() => void import('./away').then((m) => m.watchAway(), () => {}), 60_000)
}

// sealGen is the generation a room's next message is written in: 0 in a
// Standard room (in the clear, no keys; r.standard is the device's own
// record of the kind, take above, and the worker refuses generation 0 in
// any other room); in an Encrypted one the current,
// or the next when it must be made first (a new room, someone left).
export const sealGen = (r: RoomView) => (r.standard ? 0 : r.gen < 1 || r.rotate ? r.gen + 1 : r.gen)

// canWrite: a message that makes no generation (a reaction, a notice) can
// go now: always in a Standard room, in an Encrypted one once it has keys
// that need not move on.
export const canWrite = (r: RoomView) => r.standard || (r.gen >= 1 && !r.rotate)
