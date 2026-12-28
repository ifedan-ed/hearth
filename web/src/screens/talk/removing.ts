// Messages the person removed for themselves ("Delete for me",
// internal/talk remove.go; docs/decisions.md): the server gives them no
// more on any device; here they leave what this tab already holds, when
// removed in it, on another device (the "removed" event), or while the
// tab was offline (the list's count per room). Its own chunk, fetched
// when there is one.
import { api, type Schemas } from '../../api/client'
import { ANYONE, refresh, rekeep, removed, roomState, setThreadInfo, updateRoom, type Msg, type Room, type TalkEvent } from './store'
import { dropPins } from './pins'

/** Takes messages out of the room and its threads on this screen. */
export function drop(id: number, seqs: number[]) {
  let r = removed.get(id)
  if (!r) removed.set(id, (r = new Map()))
  for (const s of seqs) r.set(s, ANYONE)
  rekeep(id)
}

/** Removed on one of the person's devices, this one included. For replies,
 * root is their thread and replies what is left of it. */
export function onRemoved(ev: TalkEvent) {
  drop(ev.room, ev.seqs!)
  dropPins(ev.room, ev.seqs!)
  updateRoom(ev.room, (r) => ({ ...r, removed: ev.n }))
  if (ev.root) setThreadInfo(ev.room, ev.root, (t, n = ev.replies ?? 0) => ({ ...t, replies: n, unread: Math.min(t.unread, n) }))
  // The list's line and unread counts.
  void refresh()
}

/** Rooms whose count moved while the stream was away. */
export async function catchUp(rooms: Room[]) {
  for (const { id } of rooms) {
    const { seqs } = await api<Schemas['TalkRemovedOutputBody']>('GET', `/talk/rooms/${id}/removed`)
    drop(id, seqs)
    dropPins(id, seqs)
  }
}

/** Asks which messages quoted by those just loaded are gone (expired,
 * deleted): the quote's words go with them (store.ts kept). Only a device
 * sees what a sealed message quotes. The sender writes the number, so
 * anything else in its place is passed over. */
export async function quotes(id: number, b: { msgs: Msg[]; replies: Msg[] }) {
  const loaded = [...b.msgs, ...b.replies]
  const known = new Set([...loaded, ...roomState(id).messages].map((m) => m.seq))
  const of = new Set(loaded.map((m) => m.reply?.seq ?? 0).filter((s) => Number.isSafeInteger(s) && s > 0 && !known.has(s) && !removed.get(id)?.has(s)))
  if (!of.size) return
  const { seqs } = await api<Schemas['TalkRemovedOutputBody']>('GET', `/talk/rooms/${id}/removed?of=${[...of]}`)
  if (seqs.length) drop(id, seqs)
}
