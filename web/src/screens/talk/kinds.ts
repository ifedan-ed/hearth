// Each room's kind as this device knows it (docs/talk-format.md, "A
// room's kind on the device"). A room is Encrypted or Standard for good
// (docs/plans/talk-standard.md), so the device does not take the kind on
// the server's word each time: it would let a server that turned against
// its people write in an Encrypted room in the clear, or have a device
// write there unsealed, just by saying "standard".
//
// - The kind a room has when the device first sees it is kept (beside the
//   room keys, worker.ts); what the server says later changes nothing.
// - A room the device holds keys for is Encrypted for good, whatever was
//   learned before.
// - A message in the clear (magic HRTC) opens only in a room known here
//   as Standard, and only when its header names that room.
// - Nothing is written in the clear in any other room.
//
// What is left is the first sight: a room's kind on a device that has
// never seen it is the server's word, as its members and name are. The
// Standard mark in the list and header is what a person sees of it.
import { plainOpen, plainSeal, type PlainHead } from './plain'

// Told is what the server says of a message it hands over: the chat it
// was asked for, who wrote it and, where it says them, the key
// generation, and the kind with the message it points to (ref left out: 0).
export type Told = { room: number; sender: number; gen?: number; kind?: number; ref?: number }

// asTold: the message's own header (docs/talk-format.md, "Message")
// says the same. The header is what the sender signed; without this a
// server could show a true message in another chat, under another name or
// as the answer to something else.
export function asTold(b: Uint8Array, m: Told): boolean {
  if (b.length < 54) return false
  const v = new DataView(b.buffer, b.byteOffset, b.byteLength)
  const id = (at: number) => Number(v.getBigInt64(at))
  return id(6) === m.room && id(18) === m.sender && (m.gen === undefined || v.getUint32(14) === m.gen) &&
    (m.kind === undefined || (b[5] === m.kind && id(30) === (m.ref ?? 0)))
}

export class Kinds {
  // true: Standard; false: Encrypted; no entry: never seen.
  private readonly std = new Map<number, boolean>()

  known(room: number) {
    return this.std.has(room)
  }

  // learn takes a room's kind at first sight; a later claim is not heard.
  learn(room: number, standard: boolean) {
    if (!this.std.has(room)) this.std.set(room, standard)
  }

  // hold: the device holds keys of the room, so it is Encrypted for good.
  hold(room: number) {
    this.std.set(room, false)
  }

  standard(room: number) {
    return this.std.get(room) === true
  }

  clear() {
    this.std.clear()
  }

  // open reads a message in the clear, or null: the room is not known as
  // Standard, the bytes are not well formed, or their header names
  // another room.
  open(room: number, body: Uint8Array) {
    if (!this.standard(room)) return null
    const o = plainOpen(body)
    return o && o.head.room === room ? o : null
  }

  // seal writes a message in the clear, in a room known as Standard only.
  seal(h: PlainHead, payload: unknown): Uint8Array {
    if (!this.standard(h.room)) throw new Error('This chat is encrypted: nothing is written in it unsealed')
    return plainSeal(h, payload)
  }
}
