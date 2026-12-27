// A chat's pinned messages (internal/talk pins.go): any member pins a
// written message for everyone in the chat, and the chat shows its pins in
// a bar under its header. Hearth keeps only which message is pinned; its
// list hands each pinned message over as stored, so it is opened here like
// any page (sealed in an Encrypted chat), also one older than the
// messages loaded. A "pins" event (pinned, unpinned, a pinned message
// deleted) takes the list again for a chat whose pins are shown.
import { useSyncExternalStore } from 'react'
import { api, type Schemas } from '../../api/client'
import { on } from '../../lib/events'
import { toast } from '../../ui/ui'
import { openPage, type Msg } from './store'

// Pinned is one pin as the bar shows it: the message opened.
export type Pinned = { seq: number; by: number; at: string; msg: Msg }

const none: Pinned[] = []
const byRoom = new Map<number, Pinned[]>()
const listeners = new Set<() => void>()

function set(room: number, list: Pinned[]) {
  byRoom.set(room, list)
  for (const l of listeners) l()
}

const subscribe = (l: () => void) => {
  listeners.add(l)
  return () => listeners.delete(l)
}

// usePins is a chat's pins, the newest pin first ([] until loaded).
export function usePins(room: number): Pinned[] {
  return useSyncExternalStore(subscribe, () => byRoom.get(room) ?? none)
}

// loadPins reads a chat's pins from Hearth and opens their messages.
export async function loadPins(room: number) {
  const r = await api<Schemas['TalkPins']>('GET', `/talk/rooms/${room}/pins`)
  const opened = await openPage(room, { messages: r.pins.map((p) => p.message), signers: r.signers, more: false })
  const bySeq = new Map(opened.msgs.map((m) => [m.seq, m]))
  set(room, r.pins.flatMap((p) => {
    const msg = bySeq.get(p.seq)
    return msg ? [{ seq: p.seq, by: p.by, at: p.at, msg }] : []
  }))
}

// setPin pins a message for everyone in the chat, or takes its pin away
// (a refusal is said); the list is read again either way (another member
// may have changed it).
export async function setPin(room: number, seq: number, pin: boolean) {
  try {
    await api(pin ? 'PUT' : 'DELETE', `/talk/rooms/${room}/pins/${seq}`)
  } catch (e) {
    toast(e instanceof Error ? e.message : 'Not pinned')
  }
  await loadPins(room).catch(() => {})
}

// dropPins leaves out pins of messages the person removed for themselves
// (./removing), as the server's list does.
export function dropPins(room: number, seqs: number[]) {
  const list = byRoom.get(room)
  if (list) set(room, list.filter((p) => !seqs.includes(p.seq)))
}

// moved: chats whose pins changed while their bar was not shown; the list
// they were read from may still say they have none.
const moved = new Set<number>()

// showPins is a chat's bar opening: its pins are read when the chat has
// any (pinned, from the list) or they changed since, else it is known to
// have none without a request, so opening a chat stays one request (the
// messages). Either way the chat now follows the pins event.
export function showPins(room: number, pinned: boolean) {
  if (pinned || moved.has(room) || byRoom.get(room)?.length) {
    moved.delete(room)
    void loadPins(room).catch(() => {})
  } else if (!byRoom.has(room)) set(room, none)
}

on('talk', (ev: { t: string; room: number }) => {
  if (ev.t !== 'pins') return
  if (byRoom.has(ev.room)) void loadPins(ev.room).catch(() => {})
  else moved.add(ev.room)
})
