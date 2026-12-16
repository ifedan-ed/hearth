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
import { takePrf } from '../../lib/prf'
import { call, csrf, TalkCryptError } from './crypt'
import { mediaKind, type Rich } from './media/types'
import { pollOf, type PollData } from './bots/poll'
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
export type Room = RoomView & { preview: string; previewMine: boolean; typing: number[] }

// Reaction is one emoji on a message and who gave it, in the order given.
export type Reaction = { emoji: string; users: number[] }

// KIND_MESSAGE is a written message, KIND_EDIT new words for one (the
// apps' Edit), KIND_DELETE a deletion of one, KIND_REACTION a reaction
// (docs/talk-format.md); only written messages are listed.
const KIND_MESSAGE = 1
const KIND_EDIT = 2
export const KIND_DELETE = 3
const KIND_REACTION = 4
const KIND_NOTICE = 5

// RoomState: the written messages loaded, the reactions on them by
// message, and the lowest and highest sequence numbers loaded of any kind
// (paging and catching up go by those, not by the messages shown).
type RoomState = {
  messages: Msg[]; reacts: Map<number, Reaction[]>; more: boolean; loading: boolean; error?: string; version: number
  minSeq: number; maxSeq: number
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
  version: number
}

const listeners = new Set<() => void>()
let state: State = { status: 'idle', me: 0, rooms: [], calls: false, version: 0 }
const roomStates = new Map<number, RoomState>()
// endedCalls: calls known to be over; a later word of one as going on is
// an older state (applyCall).
const endedCalls = new Set<number>()
const typingTimers = new Map<string, ReturnType<typeof setTimeout>>()
let keysTo = 0
let opened: number | null = null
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

export function roomState(id: number): RoomState {
  let r = roomStates.get(id)
  if (!r) {
    r = { messages: [], reacts: new Map(), more: true, loading: false, version: 0, minSeq: 0, maxSeq: 0, calls: new Map() }
    roomStates.set(id, r)
  }
  return r
}

export function setRoom(id: number, p: Partial<RoomState>) {
  roomStates.set(id, { ...roomState(id), ...p, version: roomState(id).version + 1 })
  emit()
}

const subscribe = (l: () => void) => {
  listeners.add(l)
  return () => listeners.delete(l)
}

// useTalk is the list's state.
export function useTalk(): State {
  return useSyncExternalStore(subscribe, () => state)
}

const empty: RoomState = { messages: [], reacts: new Map(), more: true, loading: true, version: -1, minSeq: 0, maxSeq: 0, calls: new Map() }

// useRoomMessages is one room's messages.
export function useRoomMessages(id: number | null): RoomState {
  return useSyncExternalStore(subscribe, () => (id === null ? empty : roomStates.get(id) ?? empty))
}

// toMsg is a message as shown: what it says, or that it did not open.
function toMsg(w: { seq: number; sender: number; at: string; kind: number; thread?: Thread }, o: Opened | undefined): Msg {
  const p = o?.ok ? o.payload : undefined
  const m: Msg = { seq: w.seq, sender: w.sender, at: w.at, kind: w.kind, client: o?.client ?? '', text: p?.text ?? '', ok: !!o?.ok }
  if (o?.ref) m.ref = o.ref
  if (w.thread) m.thread = w.thread
  if (p?.title) m.title = p.title
  if (p?.reply && typeof p.reply.seq === 'number') m.reply = { seq: p.reply.seq, from: String(p.reply.from ?? ''), text: String(p.reply.text ?? '') }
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
  if (p && (p.gif || p.pic || p.file || p.voice || p.card || p.preview)) m.rich = richOf(p)
  // Forwarded: whose message it was where it came from.
  if (typeof p?.fwd?.from === 'string') m.fwd = p.fwd.from
  if (w.kind === KIND_NOTICE && p?.notice) {
    m.notice = p.notice
    m.on = p.on === true
    if (p.notice === 'call') m.video = p.video === true
  }
  return m
}

// richOf is what of a payload is media.
export const richOf = (p: Rich): Rich => ({ gif: p.gif, pic: p.pic, xkcd: p.xkcd, sticker: p.sticker, file: p.file, voice: p.voice, card: p.card, preview: p.preview })

// Opened messages as a room takes them: the written ones to list, the
// reactions to fold, and the range of sequence numbers they cover.
// replies: written messages in a thread (the chat's pages have none; a
// thread's page and the stream do).
// deletes: the deletions, each with the message it names and its sender;
// edits: new words for a message, with its sender and the edit's number.
type Batch = {
  msgs: Msg[]; replies: Msg[]; reactions: Array<{ seq: number; sender: number; ref: number; emoji: string; on: boolean }>
  deletes: Array<{ sender: number; ref: number }>; edits: Array<{ seq: number; sender: number; ref: number; text: string }>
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
      const emoji = o?.ok ? o.payload?.emoji : undefined
      if (emoji && o!.ref > 0) out.reactions.push({ seq: w.seq, sender: w.sender, ref: o!.ref, emoji, on: o!.payload?.on !== false })
    } else if (w.kind === KIND_EDIT) {
      // New words count from the opened (signed) header and only for the
      // writer's own message (kept() checks the sender).
      const text = o?.ok ? o.payload?.text : undefined
      if (typeof text === 'string' && o!.ref > 0) out.edits.push({ seq: w.seq, sender: w.sender, ref: o!.ref, text })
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
// server refuses any other, and the device checks it again here).
const removed = new Map<number, Map<number, number>>()

// The newest edit of each message, per room: its words, who wrote them
// and the edit's number (an older edit read later changes nothing).
const edits = new Map<number, Map<number, { seq: number; sender: number; text: string }>>()

// kept is msgs without the ones deleted and with their writers' edits;
// the same array when nothing changes. The apps' edits never showed here
// (the web read no kind 2), so a word changed on a phone stayed the old
// one in the browser.
function kept(id: number, msgs: Msg[]): Msg[] {
  const r = removed.get(id)
  const e = edits.get(id)
  const gone = (m: Msg) => !!m.seq && r?.get(m.seq) === m.sender
  const edit = (m: Msg) => {
    const x = m.seq ? e?.get(m.seq) : undefined
    return x && x.sender === m.sender && (m.text !== x.text || !m.edited) ? x : undefined
  }
  if (!msgs.some((m) => gone(m) || edit(m))) return msgs
  return msgs.filter((m) => !gone(m)).map((m) => {
    const x = edit(m)
    return x ? { ...m, text: x.text, edited: true } : m
  })
}

// applyEdits keeps a room's edits and puts their words in the messages
// shown, in the room and its loaded threads.
export function applyEdits(id: number, es: Batch['edits']) {
  if (!es.length) return
  let e = edits.get(id)
  if (!e) edits.set(id, (e = new Map()))
  for (const x of es) {
    const was = e.get(x.ref)
    if (!was || was.seq < x.seq) e.set(x.ref, { seq: x.seq, sender: x.sender, text: x.text })
  }
  const rs = roomStates.get(id)
  if (rs) {
    const ms = kept(id, rs.messages)
    if (ms !== rs.messages) setRoom(id, { messages: ms })
  }
  for (const [k, t] of threadStates) {
    if (Number(k.split('/')[0]) !== id) continue
    const ms = kept(id, t.messages)
    if (ms !== t.messages) setThread(id, Number(k.split('/')[1]), { messages: ms })
  }
}

// applyDeletes keeps a room's deletions and takes the messages they name
// out of the room and its loaded threads.
export function applyDeletes(id: number, ds: Batch['deletes']) {
  if (!ds.length) return
  let r = removed.get(id)
  if (!r) removed.set(id, (r = new Map()))
  for (const d of ds) r.set(d.ref, d.sender)
  const rs = roomStates.get(id)
  if (rs) {
    const ms = kept(id, rs.messages)
    if (ms !== rs.messages) setRoom(id, { messages: ms })
  }
  for (const [k, t] of threadStates) {
    const [room, root] = k.split('/').map(Number)
    if (room !== id) continue
    const ms = kept(id, t.messages)
    if (ms !== t.messages) setThread(id, root, { messages: ms })
    // The thread's own message deleted: the open panel says so.
    if (t.root && r.get(t.root.seq) === t.root.sender) setThread(id, root, { root: undefined, error: 'This message was deleted' })
  }
}

// undelete puts back a message whose deletion the server refused.
export function undelete(id: number, m: Msg) {
  removed.get(id)?.delete(m.seq)
  if (m.ref) {
    if (threadStates.has(tkey(id, m.ref))) mergeThread(id, m.ref, [m])
  } else merge(id, [m])
}

// take puts a batch into a room: written messages in order (merge), the
// reactions folded, the deletions applied, the loaded range widened.
function take1(id: number, b: Batch) {
  applyDeletes(id, b.deletes)
  applyEdits(id, b.edits)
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
  const got = await api<Schemas['TalkCallsOutputBody']>('GET', `/talk/rooms/${id}/calls?seqs=${seqs.join(',')}`).catch(() => null)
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
      if (!list.me.ready) {
        await call('setup', { user, csrf: csrf(), sealedCopy: list.me.newKeysSealedCopy, tag: list.me.tag })
        keysTo = 0
        list = await api<List>('GET', '/talk/rooms?keysAfter=0')
      } else if (!kept.ready || kept.tag !== list.me.tag) {
        // A new device, or a new sign-in in this browser: one request
        // opens everything, nothing asked. A passkey that gave its PRF
        // secret at this sign-in opens it by itself; otherwise Hearth's
        // sealed copy, after which the passkey gets its own wrap.
        const prf = takePrf()
        const viaPasskey = prf ? await call('unlockPrf', { user, credentialId: prf.credentialId, output: prf.output.slice() }) : { ok: false }
        if (!viaPasskey.ok) {
          await call('unlock', { user, csrf: csrf() })
          if (prf) await call('addPrfWrap', { credentialId: prf.credentialId, output: prf.output, csrf: csrf() }).catch(() => {})
        }
        prf?.output.fill(0)
        if (keysTo !== 0) {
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

// take applies a room list from the server: keys first, then the lines.
async function take(list: List) {
  sealedCopy = list.me.sealedCopy
  if (list.signers.length) await call('signers', { signers: list.signers })
  if (list.keys.length || list.keysTo !== keysTo) {
    const k = await call('keys', { keys: list.keys, keysTo: list.keysTo })
    keysTo = k.keysTo
    writeHint(state.me, keysTo)
    // Rooms whose keys just came (a pending member given them): what was
    // loaded before them did not open; load it again.
    for (const room of new Set(list.keys.map((x) => x.room))) {
      if (!roomStates.has(room)) continue
      roomStates.delete(room)
      if (opened === room) void openRoom(room)
    }
  }
  // Each room's kind is what this device knows it as (kinds.ts), learned
  // at first sight and after the keys above: never the list's word of the
  // moment, so a room cannot be turned Standard from outside.
  const standard = new Set(list.rooms.length ? await call('rooms', { rooms: list.rooms.map((r) => ({ id: r.id, standard: r.standard })) }) : [])
  const lasts = list.rooms.filter((r) => r.last).map((r) => r.last!)
  const lines = lasts.length ? await call('open', { messages: lasts }) : []
  const byRoom = new Map(lines.map((o) => [o.room, o]))
  const prev = new Map(state.rooms.map((r) => [r.id, r]))
  const rooms = list.rooms.map((r): Room => {
    const o = byRoom.get(r.id)
    return {
      ...r, standard: standard.has(r.id), preview: o?.ok ? lineOf(o.payload) : r.last ? 'Message' : '', previewMine: r.last?.sender === state.me,
      typing: prev.get(r.id)?.typing ?? [],
      // A list asked for before a call's end came after it: not going on.
      call: r.call && endedCalls.has(r.call.id) ? undefined : r.call,
    }
  })
  setState({ rooms, calls: list.calls })
  staleCalls(rooms)
  void answerRequests(list.requests)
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

// answerRequests gives pending members the keys this device holds.
async function answerRequests(reqs: List['requests']) {
  for (const q of reqs) {
    const room = state.rooms.find((r) => r.id === q.room)
    if (!room || room.gen < 1) continue
    const wraps = await call('wrapAll', { room: q.room, gens: room.gen, public: q.public })
    if (!wraps) continue
    await api('POST', `/talk/rooms/${q.room}/keys/${q.user}`, { wraps }).catch(() => {})
  }
}

// ------------------------------------------------------------ messages --

// openRoom loads a room's last page (once) and catches up after.
export async function openRoom(id: number) {
  opened = id
  // A chat clicked while the keystore still opens waits for it.
  await startPromise
  const rs = roomState(id)
  if (rs.version >= 0 && rs.messages.length && !rs.loading) {
    await catchUp(id)
    markRead(id)
    return
  }
  setRoom(id, { loading: true })
  try {
    const page = await api<Schemas['TalkPage']>('GET', `/talk/rooms/${id}/messages?limit=50`)
    const b = await openPage(page)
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
    applyDeletes(id, b.deletes)
    applyEdits(id, b.edits)
    setRoom(id, { messages: kept(id, [...b.msgs, ...newer, ...pending]), reacts: fold(id, b.reactions, new Map()), minSeq: b.min, maxSeq: Math.max(b.max, now.maxSeq),
      more: page.more, loading: false, error: undefined })
    void callsOf(id, b.msgs)
    markRead(id)
  } catch (e) {
    setRoom(id, { loading: false, error: e instanceof Error ? e.message : String(e) })
  }
}

export function closeRoom(id: number) {
  if (opened === id) opened = null
}

export async function openPage(page: Schemas['TalkPage']): Promise<Batch> {
  if (page.signers.length) await call('signers', { signers: page.signers })
  if (!page.messages.length) return batch([], [])
  return batch(page.messages, await call('open', { messages: page.messages }))
}

// older loads the page before the first message shown.
export async function older(id: number) {
  const rs = roomState(id)
  if (rs.loading || !rs.more || !rs.minSeq) return
  setRoom(id, { loading: true })
  try {
    const page = await api<Schemas['TalkPage']>('GET', `/talk/rooms/${id}/messages?before=${rs.minSeq}&limit=50`)
    const b = await openPage(page)
    const now = roomState(id)
    applyDeletes(id, b.deletes)
    applyEdits(id, b.edits)
    setRoom(id, { messages: kept(id, [...b.msgs.reverse(), ...now.messages]), reacts: fold(id, b.reactions, now.reacts),
      minSeq: b.min || now.minSeq, more: page.more, loading: false })
    void callsOf(id, b.msgs)
  } catch {
    setRoom(id, { loading: false })
  }
}

// catchUp fetches what came after the last message held (after being
// offline, or a missed event).
async function catchUp(id: number) {
  for (;;) {
    const rs = roomState(id)
    if (!rs.maxSeq) return
    const page = await api<Schemas['TalkPage']>('GET', `/talk/rooms/${id}/messages?after=${rs.maxSeq}&limit=200`)
    if (!page.messages.length) return
    take1(id, await openPage(page))
    if (!page.more) return
  }
}

// merge puts numbered messages in order, replacing the pending one with
// the same client id, never twice.
function merge(id: number, msgs: Msg[]) {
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
const threadStates = new Map<string, ThreadState>()
const tkey = (id: number, root: number) => `${id}/${root}`
const noThread: ThreadState = { messages: [], loading: true, more: false, maxSeq: 0, version: -1 }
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

// useThread is one thread's state.
export function useThread(id: number, root: number): ThreadState {
  return useSyncExternalStore(subscribe, () => threadStates.get(tkey(id, root)) ?? noThread)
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

// readThread marks a thread read: its unread off the root and the room.
export async function readThread(id: number, root: number) {
  setThreadInfo(id, root, (t) => ({ ...t, unread: 0 }))
  await api('PUT', `/talk/rooms/${id}/threads/${root}/read`).catch(() => {})
  void refresh()
}

// setThreadInfo changes a loaded root's thread line, in the chat and the
// thread panel.
function setThreadInfo(id: number, root: number, f: (t: Thread) => Thread) {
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
  if (counts) setState({ rooms: state.rooms.map((r) => (r.id === ev.room ? { ...r, threadUnread: r.threadUnread + 1 } : r)) })
  if (looking && m.sender !== state.me) void readThread(ev.room, root)
}

// ready is Talk opened in this tab (the keys, the list).
export const ready = () => startPromise ?? Promise.resolve()

// --------------------------------------------------------------- sending --

// send seals text into a room and sends it; it shows at once (the same
// frame as Enter) and stays in the outbox until the server takes it.
export async function send(id: number, text: string, extra: { bot?: string; for?: number; title?: string; reply?: Msg['reply']; fwd?: { from: string } } & Rich = {}, given?: string, thread = 0) {
  await startPromise
  const room = state.rooms.find((r) => r.id === id)
  const rich: Rich | undefined = extra.gif || extra.pic || extra.file || extra.voice || extra.card || extra.preview ? richOf(extra) : undefined
  if (!room || (!text.trim() && !rich)) return
  const at = new Date().toISOString()
  // given: the client id of a message already shown (the Copilot's
  // answer being written), which this send takes over.
  const client = given ?? newClient()
  const rs = roomState(id)
  const shown: Msg = { seq: 0, sender: state.me, at, kind: 1, client, text, ok: true, pending: true, ...(extra.bot ? { bot: extra.bot } : {}), ...(rich ? { rich } : {}),
    ...(extra.title ? { title: extra.title } : {}), ...(extra.reply ? { reply: extra.reply } : {}), ...(thread ? { ref: thread } : {}),
    fwd: extra.fwd?.from }
  if (thread) setThread(id, thread, { messages: [...threadState(id, thread).messages.filter((m) => m.client !== client), shown] })
  else setRoom(id, { messages: rs.messages.some((m) => m.client === client) ? rs.messages.map((m) => (m.client === client ? shown : m)) : [...rs.messages, shown] })
  // Shown at once above; sealed and posted after the room's sends before
  // it (inOrder), so the server numbers them in the order they were
  // written.
  const sent = await inOrder(id, async () => {
    try {
      // A room whose key generation must be made first (new, or someone
      // left): the generation is made before sealing, with the message.
      // Read in turn, so two first messages never make a generation each.
      const now = state.rooms.find((r) => r.id === id) ?? room
      const gen = sealGen(now)
      const generation = gen !== 0 && gen !== now.gen ? await makeGeneration(id, gen) : undefined
      const sealed = await call('seal', { room: id, gen, kind: 1, ref: thread, payload: { v: 1, text, ...extra }, client })
      await call('outboxPut', { client, room: id, body: sealed.body, at: Date.now(), media: rich && mediaKind(rich) })
      return await deliver(id, client, sealed.body, generation, thread, rich && mediaKind(rich))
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
  if (p.text) return p.text
  if (p.xkcd) return `xkcd: ${p.xkcd.title}`
  if (p.voice) return 'Voice message'
  if (p.card) return p.card.title
  if (p.file) return p.file.name
  if (p.gif) return p.gif.kind === 'sticker' ? 'Sticker' : 'GIF'
  return p.pic ? (p.sticker ? 'Sticker' : 'Picture') : ''
}

// sendRich sends a message that carries media (and maybe words).
export function sendRich(id: number, rich: Rich, text = '') {
  return send(id, text, rich)
}

// asksCopilot: a message that starts by naming the Copilot.
export const asksCopilot = (text: string) => /^\s*@copilot\b/i.test(text)

// newClient is a message's client id: 16 random bytes in hex.
export const newClient = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), (x) => x.toString(16).padStart(2, '0')).join('')

// showDraft puts or updates a message of one's own that is not sent yet
// (the Copilot's answer while it is being written).
export function showDraft(id: number, m: Msg) {
  const rs = roomState(id)
  setRoom(id, { messages: rs.messages.some((x) => x.client === m.client) ? rs.messages.map((x) => (x.client === m.client ? m : x)) : [...rs.messages, m] })
}

// roomMessages is what a room holds now, for the Copilot's window.
export const roomMessages = (id: number) => roomState(id).messages
export const roomOf = (id: number) => state.rooms.find((r) => r.id === id)
export const me = () => state.me

// react gives or takes back the person's emoji on a message: shown at
// once, sealed and sent as a reaction (kind 4) through the outbox like any
// message. A room whose keys must move on first is left to the next
// written message (a reaction makes no generation).
export async function react(id: number, seq: number, emoji: string) {
  await startPromise
  const room = state.rooms.find((r) => r.id === id)
  if (!room || !canWrite(room) || !seq) return
  const mine = roomState(id).reacts.get(seq)?.some((r) => r.emoji === emoji && r.users.includes(state.me))
  const on = !mine
  // Shown with a sequence number between the newest held and the next,
  // so the server's own (higher) replaces it and an older one cannot.
  const local = roomState(id).maxSeq + 0.5
  const show = (v: boolean, at: number) => setRoom(id, { reacts: fold(id, [{ seq: at, sender: state.me, ref: seq, emoji, on: v }], roomState(id).reacts) })
  show(on, local)
  try {
    const sealed = await call('seal', { room: id, gen: room.standard ? 0 : room.gen, kind: KIND_REACTION, ref: seq, payload: { v: 1, emoji, on } })
    await call('outboxPut', { client: sealed.client, room: id, body: sealed.body, at: Date.now() })
    await deliver(id, sealed.client, sealed.body)
  } catch {
    // Refused (or the keys moved on): back as it was before the press.
    show(!on, local + 0.25)
  }
}

// makeGeneration makes the next generation of a room for its members who
// have keys.
export async function makeGeneration(id: number, gen: number) {
  const details = await api<Schemas['TalkDetails']>('GET', `/talk/rooms/${id}`)
  const ids = details.members.filter((m) => !m.pending).map((m) => m.user)
  const keys = await api<Schemas['TalkPeopleKeysOutputBody']>('GET', `/talk/people/keys?ids=${ids.join(',')}`)
  return call('generate', { room: id, gen, members: keys.keys.map((k) => ({ user: k.user, public: k.public })) })
}

// deliver posts a sealed message; on success it is numbered (unless the
// event did it first) and leaves the outbox. again: what sends it once
// more when the room's keys moved on (a written message is sent again
// from what the room shows of it).
export async function deliver(id: number, client: string, body: string, generation?: unknown, thread = 0, media?: string, again?: () => void): Promise<number | undefined> {
  try {
    const sent = await api<Schemas['TalkSent']>('POST', `/talk/rooms/${id}/messages`, { body, ...(generation ? { generation } : {}), ...(media ? { media } : {}) })
    await call('outboxDelete', { client })
    const list = thread ? threadState(id, thread).messages : roomState(id).messages
    const pending = list.find((m) => m.pending && m.client === client)
    if (pending && thread) mergeThread(id, thread, [{ ...pending, pending: false, seq: sent.seq, at: sent.at }])
    else if (pending) merge(id, [{ ...pending, pending: false, seq: sent.seq, at: sent.at }])
    const room = state.rooms.find((r) => r.id === id)
    if (room && generation) {
      const gen = (generation as { gen: number }).gen
      setState({ rooms: state.rooms.map((r) => (r.id === id ? { ...r, gen, rotate: false } : r)) })
      // An open conversation keeps a sealed copy of each generation for
      // those who join by themselves.
      if (joinable(room) && sealedCopy) void call('putCopies', { room: id, gens: [gen], csrf: csrf() }).catch(() => {})
    }
    return sent.seq
  } catch (e) {
    if (e instanceof ApiError && e.code === 'talk_stale_keys') {
      // The room's keys moved on (someone left meanwhile): reseal with the
      // next generation and send again, once.
      await call('outboxDelete', { client })
      await refresh()
      if (again) {
        again()
        return
      }
      const old = (thread ? threadState(id, thread) : roomState(id)).messages.find((m) => m.client === client)
      if (thread) setThread(id, thread, { messages: threadState(id, thread).messages.filter((m) => m.client !== client) })
      else setRoom(id, { messages: roomState(id).messages.filter((m) => m.client !== client) })
      // Sent again after this one's turn (inOrder): awaited here, it would
      // wait for itself.
      if (old && (old.text || old.rich)) void send(id, old.text, { ...(old.bot ? { bot: old.bot } : {}), ...(old.title ? { title: old.title } : {}), ...old.rich }, undefined, thread)
      return
    }
    if (e instanceof ApiError && e.status >= 400 && e.status < 500) {
      await call('outboxDelete', { client })
      throw e
    }
    // Offline or the server away: it stays pending and goes on reconnect.
  }
}

function fail(id: number, client: string, e: unknown, thread = 0) {
  const why = e instanceof ApiError || e instanceof TalkCryptError ? e.message : 'Not sent'
  const mark = (ms: Msg[]) => ms.map((m) => (m.client === client ? { ...m, failed: why } : m))
  if (thread) setThread(id, thread, { messages: mark(threadState(id, thread).messages) })
  else setRoom(id, { messages: mark(roomState(id).messages) })
}

// flushOutbox sends what waited (after a reload or a lost connection).
let flushing = false
async function flushOutbox() {
  if (flushing || state.status !== 'ready') return
  flushing = true
  try {
    const items = (await call('outboxAll', undefined)).sort((a, b) => a.at - b.at)
    for (const it of items) {
      const rs = roomState(it.room)
      if (!rs.messages.some((m) => m.client === it.client)) {
        const [o] = await call('open', { messages: [{ room: it.room, seq: 0, sender: state.me, gen: 0, body: it.body }] })
        // A reaction waiting to go was already shown where it belongs, a
        // deletion is shown by the stream once taken; a reply in a thread
        // shows in its thread when that is opened.
        if (o?.kind === KIND_REACTION || o?.kind === KIND_DELETE || o?.kind === KIND_NOTICE || (o?.ref ?? 0) > 0) {
          await deliver(it.room, it.client, it.body).catch(() => {})
          continue
        }
        setRoom(it.room, { messages: [...rs.messages, { ...toMsg({ seq: 0, sender: state.me, at: new Date(it.at).toISOString(), kind: 1 }, o), client: it.client, pending: true }] })
      }
      await deliver(it.room, it.client, it.body, undefined, 0, it.media).catch((e) => fail(it.room, it.client, e))
    }
  } finally {
    flushing = false
  }
}

// -------------------------------------------------------- read and typing --

let readTimer: ReturnType<typeof setTimeout> | undefined
// markRead moves the read point to the last message of the open room,
// when the tab is seen.
export function markRead(id: number) {
  clearTimeout(readTimer)
  readTimer = setTimeout(() => {
    if (document.visibilityState !== 'visible' || opened !== id) return
    const room = state.rooms.find((r) => r.id === id)
    const last = roomState(id).maxSeq
    if (!room || !last || room.readSeq >= last) return
    // Read to the newest held: none unread once that is the room's last
    // (the server's answer and its event give the exact count).
    setState({ rooms: state.rooms.map((r) => (r.id === id ? { ...r, readSeq: last, unread: last >= r.lastSeq ? 0 : r.unread } : r)) })
    void api('PUT', `/talk/rooms/${id}/read`, { seq: last }).catch(() => {})
  }, 250)
}

let typingSent = 0
// typing tells the room the person is typing, at most every 3 seconds.
export function typing(id: number) {
  const now = Date.now()
  if (now - typingSent < 3000) return
  typingSent = now
  void api('POST', `/talk/rooms/${id}/typing`).catch(() => {})
}

// -------------------------------------------------------------- the stream --

export type TalkEvent = {
  t: string; room: number; message?: Wire; signer?: Schemas['TalkSigner']; user?: number; seq?: number; n?: number; presence?: Presence
  call?: Call; ring?: boolean; rekey?: boolean; declined?: number
  // A reply's thread: its replies now and who is in it; a thread read;
  // a reply deleted: its root and the replies left.
  replies?: number; following?: number[]; root?: number
  // bot: with typing, the server's Copilot writes (Standard rooms).
  bot?: string
}

async function onMessage(ev: TalkEvent) {
  const w = ev.message!
  if (ev.signer) await call('signers', { signers: [ev.signer] })
  let [o] = await call('open', { messages: [w] })
  // A message of a generation this device has no key for yet (the room's
  // first, made by the sender with it, or the next after someone left):
  // the list brings the key, then it opens.
  const had = state.rooms.find((r) => r.id === ev.room)
  // Twice at most: a refresh already under way may have started before
  // the key existed, and the one queued after it brings it.
  for (let i = 0; i < 2 && !o?.ok && had && w.gen > had.gen; i++) {
    await refresh()
    ;[o] = await call('open', { messages: [w] })
  }
  const known = state.rooms.some((r) => r.id === ev.room)
  if (!known) {
    void refresh()
    return
  }
  const b = batch([w], [o])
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
    return
  }
  if (roomStates.has(ev.room) && roomState(ev.room).version >= 0) take1(ev.room, b)
  const viewing = opened === ev.room && document.visibilityState === 'visible'
  // Only a written message is unread, moves the room up and is its line;
  // a reaction changes only the sequence number read up to.
  const written = w.kind === KIND_MESSAGE
  const rooms = state.rooms.map((r) => {
    if (r.id !== ev.room) return r
    const mine = w.sender === state.me
    const readSeq = mine ? Math.max(r.readSeq, w.seq) : r.readSeq
    if (!written) return { ...r, lastSeq: Math.max(r.lastSeq, w.seq), readSeq }
    return {
      ...r, lastSeq: Math.max(r.lastSeq, w.seq), lastAt: w.at, readSeq, msgs: r.msgs + 1, unread: viewing || mine ? r.unread : r.unread + 1,
      preview: o?.ok ? lineOf(o.payload) : 'Message', previewMine: mine, typing: r.typing.filter((u) => u !== w.sender),
    }
  })
  rooms.sort((a, b) => b.lastAt.localeCompare(a.lastAt) || b.id - a.id)
  setState({ rooms })
  if (viewing) markRead(ev.room)
}

function onTyping(ev: TalkEvent) {
  // The Copilot writing in a Standard room is "user" 0.
  if (ev.bot) ev = { ...ev, user: 0 }
  const key = `${ev.room}/${ev.user}`
  clearTimeout(typingTimers.get(key))
  const set = (on: boolean) =>
    setState({ rooms: state.rooms.map((r) => (r.id === ev.room ? { ...r, typing: on ? [...new Set([...r.typing, ev.user!])] : r.typing.filter((u) => u !== ev.user) } : r)) })
  set(true)
  typingTimers.set(key, setTimeout(() => set(false), 5000))
}

function onRead(ev: TalkEvent) {
  // The other person of a direct chat read on: the quiet read mark.
  if (ev.user !== state.me) {
    setState({ rooms: state.rooms.map((r) => (r.id === ev.room && r.kind === 'direct' && r.peer?.user === ev.user ? { ...r, peerRead: Math.max(r.peerRead ?? 0, ev.seq!) } : r)) })
    return
  }
  // n: the written messages read; the rest of msgs is unread.
  setState({ rooms: state.rooms.map((r) => (r.id === ev.room ? { ...r, readSeq: Math.max(r.readSeq, ev.seq!), unread: Math.max(0, r.msgs - (ev.n ?? 0)) } : r)) })
}

// onCall keeps a call's state: the room's call going on (none once it
// ended) and the call line's. Ringing, keys and the call itself are the
// call screen's (call/), which hears the same events.
function onCall(ev: TalkEvent) {
  applyCall(ev.call!)
}

// applyCall takes a call's state as the server gave it (an event, or the
// answer to hanging up, which needs no event to show the line at once).
// An ended call never comes back as going on: an older state arriving
// after the end (events and answers cross) is dropped.
export function applyCall(c: Call) {
  if (c.endedAt) endedCalls.add(c.id)
  else if (endedCalls.has(c.id)) return
  setState({ rooms: state.rooms.map((r) => (r.id !== c.room ? r : c.endedAt ? (r.call?.id === c.id ? { ...r, call: undefined } : r) : { ...r, call: c })) })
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
      default:
        void refresh()
    }
  })
  // The stream (re)connected: whatever was missed comes from the API.
  on('hello', () => {
    if (state.status !== 'ready') return
    void refresh().then(async () => {
      if (opened !== null) await catchUp(opened)
      await flushOutbox()
    })
  })
  addEventListener('online', () => void flushOutbox())
  watchAway()
}

// watchAway says "away" after five minutes with the tab hidden or no
// input, and "back" at the next sign of the person.
function watchAway() {
  let away = false
  let timer: ReturnType<typeof setTimeout> | undefined
  const say = (v: boolean) => {
    if (away === v) return
    away = v
    void api('PUT', '/talk/presence', { away: v }).catch(() => {})
  }
  const active = () => {
    say(false)
    clearTimeout(timer)
    timer = setTimeout(() => say(true), 5 * 60_000)
  }
  for (const e of ['pointerdown', 'keydown', 'focus']) addEventListener(e, active, { passive: true })
  document.addEventListener('visibilitychange', () => (document.visibilityState === 'visible' ? active() : (clearTimeout(timer), (timer = setTimeout(() => say(true), 5 * 60_000)))))
  active()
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

// joinable: people can join the room by themselves (open, or a link).
export const joinable = (r: RoomView) => r.open.org || !!r.open.team || !!r.link

// startChat opens (or finds) a direct room or makes a group.
// standard: the room's kind as chosen (undefined: the kind's default).
export async function startChat(kind: 'direct' | 'group', members: number[], name = '', standard?: boolean) {
  const r = await api<{ id: number }>('POST', '/talk/rooms', { kind, members, name, ...(standard === undefined ? {} : { standard }) })
  await refresh()
  return r.id
}

// sendCallNotice seals and sends a call's notice with a new media key
// made in the worker (call: a call's first, ref 0; callkey: the next,
// ref the first's seq), making the room's next key generation first when
// it must (a new chat, someone left): the key goes only to who is in the
// room now. Gives the notice's seq and client id, which the worker keeps
// the key under.
export async function sendCallNotice(id: number, ref: number, payload: { notice: 'call' | 'callkey'; video?: boolean; n?: number }) {
  await startPromise
  const room = state.rooms.find((r) => r.id === id)
  if (!room) throw new Error('That chat is not there')
  const gen = sealGen(room)
  const generation = gen !== 0 && gen !== room.gen ? await makeGeneration(id, gen) : undefined
  const sealed = await call('callSeal', { room: id, gen, ref, payload })
  const sent = await api<Schemas['TalkSent']>('POST', `/talk/rooms/${id}/messages`, { body: sealed.body, ...(generation ? { generation } : {}) })
  if (generation) {
    setState({ rooms: state.rooms.map((r) => (r.id === id ? { ...r, gen, rotate: false } : r)) })
    if (joinable(room) && sealedCopy) void call('putCopies', { room: id, gens: [gen], csrf: csrf() }).catch(() => {})
  }
  return { seq: sent.seq, client: sealed.client }
}

// callKey is a call notice's media key, as a CryptoKey nobody can export.
export const callKey = (room: number, seq: number, client?: string) => call('callKey', { room, seq, client })

// sendNotice sends a line about the room (kind 5, docs/talk-format.md)
// in the room's current generation; nothing when the next message must
// make a new one first.
export async function sendNotice(id: number, payload: Record<string, unknown>) {
  // After the room's messages written before it (inOrder).
  await inOrder(id, async () => {
    const room = state.rooms.find((r) => r.id === id)
    if (!room || !canWrite(room)) return
    const sealed = await call('seal', { room: id, gen: room.standard ? 0 : room.gen, kind: KIND_NOTICE, ref: 0, payload: { v: 1, ...payload } })
    await call('outboxPut', { client: sealed.client, room: id, body: sealed.body, at: Date.now() })
    await deliver(id, sealed.client, sealed.body)
  })
}
