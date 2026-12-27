// A room's kind as the device keeps it (kinds.ts): the cases a server
// that lies about a room's kind would try.
import { describe, expect, it } from 'vitest'

import { asTold, Kinds } from './kinds'
import { plainOpen, plainSeal } from './plain'

const client = new Uint8Array(16)
const clear = (room: number, payload: unknown = { v: 1, text: 'forged' }) => plainSeal({ kind: 1, room, sender: 7, ref: 0, client }, payload)

describe('a room\'s kind on the device', () => {
  it('opens a message in the clear only in a room known as Standard', () => {
    const k = new Kinds()
    // Never seen: nothing in the clear opens, though the bytes are well formed.
    expect(plainOpen(clear(5))?.payload.text).toBe('forged')
    expect(k.open(5, clear(5))).toBeNull()
    k.learn(5, true)
    expect(k.open(5, clear(5))?.payload.text).toBe('forged')
    // A Standard room's message handed over as another room's.
    k.learn(6, true)
    expect(k.open(6, clear(5))).toBeNull()
    expect(k.open(5, new Uint8Array(10))).toBeNull()
  })

  it('keeps the first kind seen: an Encrypted room never turns Standard', () => {
    const k = new Kinds()
    k.learn(9, false)
    k.learn(9, true) // the server's later word
    expect(k.standard(9)).toBe(false)
    expect(k.open(9, clear(9))).toBeNull()
    expect(() => k.seal({ kind: 1, room: 9, sender: 7, ref: 0, client }, { v: 1, text: 'x' })).toThrow(/encrypted/)
    // A call's notice in the clear gives no key there either: it does not open.
    expect(k.open(9, plainSeal({ kind: 5, room: 9, sender: 7, ref: 0, client }, { v: 1, notice: 'call', key: 'AAAA' }))).toBeNull()
  })

  it('holds a room with keys as Encrypted for good, whatever was learned', () => {
    const k = new Kinds()
    k.learn(3, true)
    k.hold(3)
    k.learn(3, true)
    expect(k.standard(3)).toBe(false)
    expect(k.open(3, clear(3))).toBeNull()
    expect(() => k.seal({ kind: 1, room: 3, sender: 7, ref: 0, client }, {})).toThrow()
  })

  it('writes in the clear in a Standard room only', () => {
    const k = new Kinds()
    expect(() => k.seal({ kind: 1, room: 4, sender: 7, ref: 0, client }, {})).toThrow()
    k.learn(4, true)
    expect(plainOpen(k.seal({ kind: 1, room: 4, sender: 7, ref: 0, client }, { v: 1, text: 'hi' }))?.payload.text).toBe('hi')
    k.clear()
    expect(k.known(4)).toBe(false)
  })
})

// A sealed message's header (docs/talk-format.md, "Messages"): what the
// server says beside it must be the same.
const header = (h: { kind?: number; room?: number; gen?: number; sender?: number; ref?: number }) => {
  const b = new Uint8Array(200)
  const v = new DataView(b.buffer)
  b.set([0x48, 0x52, 0x54, 0x4d, 1, h.kind ?? 1])
  v.setBigInt64(6, BigInt(h.room ?? 5))
  v.setUint32(14, h.gen ?? 2)
  v.setBigInt64(18, BigInt(h.sender ?? 7))
  v.setBigInt64(30, BigInt(h.ref ?? 0))
  return b
}

describe('what the server says of a message', () => {
  const told = { room: 5, sender: 7, gen: 2, kind: 1 }

  it('must be what its own header says', () => {
    expect(asTold(header({}), told)).toBe(true)
    expect(asTold(header({}), { ...told, room: 6 })).toBe(false)
    expect(asTold(header({}), { ...told, sender: 8 })).toBe(false)
    expect(asTold(header({}), { ...told, gen: 3 })).toBe(false)
    expect(asTold(header({}), { ...told, kind: 2 })).toBe(false)
    expect(asTold(header({}), { ...told, ref: 4 })).toBe(false)
    // A reply in a thread shown in the chat, or in another thread.
    expect(asTold(header({ ref: 4 }), told)).toBe(false)
    expect(asTold(header({ ref: 4 }), { ...told, ref: 3 })).toBe(false)
    expect(asTold(header({ ref: 4 }), { ...told, ref: 4 })).toBe(true)
    expect(asTold(new Uint8Array(20), told)).toBe(false)
  })

  it('is compared only where something is said (the outbox)', () => {
    expect(asTold(header({ ref: 4 }), { room: 5, sender: 7 })).toBe(true)
  })

  it('holds for a bot (0), a guest (below 0) and part of a larger buffer', () => {
    for (const sender of [0, -12]) {
      const b = plainSeal({ kind: 1, room: 5, sender, ref: 0, client }, { v: 1, text: 'Hi' })
      const inside = new Uint8Array(b.length + 9)
      inside.set(b, 9)
      expect(asTold(inside.subarray(9), { room: 5, sender, gen: 0, kind: 1 })).toBe(true)
      expect(asTold(b, { room: 5, sender: 7, gen: 0, kind: 1 })).toBe(false)
    }
  })
})
