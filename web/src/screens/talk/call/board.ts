// The call's whiteboard, shared live (docs/decisions.md, "A whiteboard in
// a call"): the drawing everyone in the same room of the call sees, kept
// here without the drawing engine so a tab holds the board from the
// moment it is in the call, whether it shows it or not. The drawing is
// Excalidraw's, as Hearth's whiteboard documents are (Board.tsx; notes'
// Sketch.tsx), and its elements travel as Excalidraw keeps them.
//
// It goes over the room's data channel (topic hearth.board), under the
// call's key in a chat's call, so Hearth never sees it:
//   {"t":"e","els":[...]}  elements changed (whole elements, newest wins);
//   {"t":"q"}              someone came or opened the board and asks for it;
//   {"t":"s","els":[...]}  the board so far, to the one who asked, from
//                          the one in the room longest, then "o" if it is
//                          open; to everyone, from one whose connection
//                          was away;
//   {"t":"o"}              someone opened the board: it shows for everyone;
//   {"t":"c"}              the one who opened it closed it: it closes for
//                          everyone, the drawing kept for the next opening.
//                          A stroke still on its way does not open it again.
// Anyone else closes only their own view. The newest thing shown is in
// front: a screen someone else starts to share puts the board away here.
// An element is newer by its version, and at the same version by the
// lower versionNonce (Excalidraw's own rule, so every device settles on
// the same drawing whatever the order things arrive in). Clearing is
// every element deleted (a newer version each), which a host alone is
// offered (Board.tsx).
//
// Each of the call's rooms has its own board (breakouts.ts moves a tab
// between them); a tab keeps the boards of the rooms it was in, so coming
// back to the main room brings its board back with what the others kept.
// Packets stay under LiveKit's reliable limit (LIMIT): a long list goes
// in parts, and a stroke too long for one packet is thinned until it fits.
import type { Room } from 'livekit-client'
import { handheld } from '../../../lib/viewport'
import * as live from './live'

export const TOPIC = 'hearth.board'
const LIMIT = 14_000

// El is an element as the board needs to know it; the rest of it is the
// drawing engine's and passes through untouched.
export type El = { id: string; version: number; versionNonce: number; isDeleted?: boolean; points?: number[][]; [k: string]: unknown }

type State = {
  // els: the board of the room this tab is in, by id.
  els: Map<string, El>
  // shown: someone in the room opened the board (it stays until they
  // close it, the call ends or the tab moves room).
  shown: boolean
  // Local choice survives minimising the call, never a room change.
  view: 'off' | 'side' | 'full'
  // drawn: the board has anything on it.
  drawn: boolean
  version: number
}

let state: State = { els: new Map(), shown: false, view: 'off', drawn: false, version: 0 }
const listeners = new Set<(remote: El[]) => void>()
// boards: each room's board this tab held, by the room's number.
const boards = new Map<number, Map<string, El>>()
// files: where a board was saved (Board.tsx); each later Save goes over it.
export const files = new WeakMap<Map<string, El>, string>()
let part = -1
let call = 0
// mine: this tab opened the board. closed: it was closed for everyone.
let mine = false
let closed = false
// lost: the connection was away, and what was drawn meanwhile with it.
let lost = false
// screens: who was sharing one when the call last changed.
let screens: string[] = []
let offs: (() => void)[] = []
const enc = new TextEncoder()
const dec = new TextDecoder()

export const getBoard = () => state
// A diagnostic handle: the kinds of what is drawn on this room's board
// (shapes with a size: a shape that reached here as a dot is missing), for
// the browser's console and the tests (talk-breakouts.spec), as hearthCall.
;(globalThis as { hearthBoard?: () => string[] }).hearthBoard = () => [...state.els.values()]
  .filter((e) => !e.isDeleted && (Number(e.width) > 1 || Number(e.height) > 1)).map((e) => String(e.type))

// subscribe hears every change; remote is what came from others (for the
// drawing engine to merge), empty for a change made here.
export function subscribe(l: (remote: El[]) => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

function changed(remote: El[], p: Partial<State> = {}) {
  // Only the first opening reveals the board. Later strokes must not
  // take the camera away from someone who hid it.
  const view = p.shown === false ? 'off' : p.shown && !state.shown ? defaultView() : state.view
  state = { ...state, view, ...p, drawn: [...(p.els ?? state.els).values()].some((e) => !e.isDeleted), version: state.version + 1 }
  for (const l of listeners) l(remote)
}

// newer: a is the element to keep over b.
export function newer(a: El, b: El | undefined): boolean {
  return !b || a.version > b.version || (a.version === b.version && a.versionNonce < b.versionNonce)
}

// merge takes elements in; it gives those that changed the board.
export function merge(into: Map<string, El>, els: unknown[]): El[] {
  const took: El[] = []
  for (const x of els) {
    const e = x as El
    if (!e || typeof e.id !== 'string' || typeof e.version !== 'number' || typeof e.versionNonce !== 'number') continue
    if (!newer(e, into.get(e.id))) continue
    // A copy: the drawing engine changes its own elements in place as a
    // stroke goes on, and the board must keep the version it last sent
    // to see the next one as newer.
    const kept = structuredClone(e)
    into.set(e.id, kept)
    took.push(kept)
  }
  return took
}

// follow keeps the board of the call this tab is in, and of the room it
// is in within it (again after each move).
export function follow() {
  const l = live.getLive()
  const c = l?.call?.id ?? 0
  if (c !== call) {
    for (const off of offs) off()
    offs = []
    boards.clear()
    part = -1
    lost = false
    screens = []
    call = c
    if (!c) return changed([], { els: new Map(), shown: false })
    offs = [live.onData(TOPIC, (payload, from) => received(payload, from)), live.subscribe(() => follow())]
  }
  if (l?.reconnecting) lost = true
  const now = l?.phase === 'in' && !l.reconnecting ? l.part : -1
  if (now < 0) return
  const others = live.tiles().filter((t) => t.screen && !t.p.isLocal).map((t) => t.p.identity)
  const fresh = others.some((id) => !screens.includes(id))
  screens = others
  if (fresh && state.view !== 'off') changed([], { view: 'off' })
  const back = lost
  lost = false
  if (now === part) {
    if (back) void catchUp()
    return
  }
  part = now
  mine = closed = false
  let els = boards.get(part)
  if (!els) boards.set(part, (els = new Map()))
  changed([...els.values()], { els, shown: false })
  // The room's board so far, from whoever keeps it.
  send({ t: 'q' })
}

// catchUp: the connection is back in the same room. It asks for what the
// others drew, and gives them what is here; each keeps the newer.
async function catchUp() {
  await send({ t: 'q' })
  for (const p of packets('s', [...state.els.values()])) await sendRaw(p)
  if (mine) await send({ t: 'o' })
}

// received takes one packet from someone in the room.
function received(payload: Uint8Array, from: string) {
  let m: { t?: string; els?: unknown[] }
  try {
    m = JSON.parse(dec.decode(payload))
  } catch {
    return
  }
  if ((m.t === 'e' || m.t === 's') && Array.isArray(m.els)) {
    const took = merge(state.els, m.els)
    if (took.length) changed(took, { shown: state.shown || (m.t === 'e' && !closed) })
  } else if (m.t === 'q') {
    if (from && keeper(from)) void sendScene([from])
  } else if (m.t === 'o' && !state.shown) {
    closed = false
    changed([], { shown: true })
  } else if (m.t === 'c') {
    mine = false
    closed = true
    changed([], { shown: false })
  }
}

// keeper: of those in the room but the one asking, this tab came in
// first (ties by identity), so it hands the board over.
function keeper(asker: string): boolean {
  const r = live.lkRoom()
  if (!r || (!state.els.size && !state.shown)) return false
  const mine = r.localParticipant.joinedAt?.getTime() ?? Date.now()
  const me = r.localParticipant.identity
  for (const p of r.remoteParticipants.values()) {
    if (p.identity === asker) continue
    const t = p.joinedAt?.getTime() ?? Infinity
    if (t < mine || (t === mine && p.identity < me)) return false
  }
  return true
}

// send publishes one packet to the room (or to some in it).
const send = (m: object, to?: string[]) => sendRaw(JSON.stringify(m), to)

// packets cuts elements into packets under LIMIT; a stroke too long for
// one is thinned (every other point) until it fits.
export function packets(t: string, els: El[]): string[] {
  const out: string[] = []
  let part: string[] = []
  let size = 0
  for (let e of els) {
    let s = JSON.stringify(e)
    while (s.length > LIMIT - 64 && e.points && e.points.length > 2) {
      const pts = e.points
      e = { ...e, points: pts.filter((_, i) => i % 2 === 0 || i === pts.length - 1) }
      s = JSON.stringify(e)
    }
    if (s.length > LIMIT - 64) continue
    if (size + s.length > LIMIT - 64 && part.length) {
      out.push(`{"t":"${t}","els":[${part.join(',')}]}`)
      part = []
      size = 0
    }
    part.push(s)
    size += s.length + 1
  }
  if (part.length) out.push(`{"t":"${t}","els":[${part.join(',')}]}`)
  return out
}

async function sendScene(to: string[]) {
  for (const p of packets('s', [...state.els.values()])) await sendRaw(p, to)
  // Open now: it shows for who came late too, who is not its opener.
  if (state.shown) await send({ t: 'o' }, to)
}

function sendRaw(p: string, to?: string[]): Promise<void> {
  const r: Room | null = live.lkRoom()
  if (!r) return Promise.resolve()
  return r.localParticipant.publishData(enc.encode(p), { reliable: true, topic: TOPIC, destinationIdentities: to }).catch(() => {})
}

// draw takes elements changed here (the drawing engine's onChange): those
// newer than the board's go to the room.
export async function draw(els: readonly El[]) {
  const took = merge(state.els, els as El[])
  if (!took.length) return
  changed([])
  for (const p of packets('e', took)) await sendRaw(p)
}

const defaultView = () => handheld() ? 'full' : 'side'

// setView lays the board out here. Closed by the one who opened it, it
// closes for everyone; any other choice is this tab's own.
export function setView(view: State['view']) {
  if (view !== 'off' || !mine) return changed([], { view })
  mine = false
  closed = true
  changed([], { shown: false })
  void send({ t: 'c' })
}

// show opens the board: for everyone in the room, or only here again
// when it is open and this tab had hidden it.
export function show() {
  if (state.shown) return changed([], { view: defaultView() })
  mine = true
  closed = false
  changed([], { shown: true, view: defaultView() })
  void send({ t: 'o' })
}
