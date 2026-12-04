// A room's kind as the device keeps it (kinds.ts): the cases a server
// that lies about a room's kind would try.
import { describe, expect, it } from 'vitest'

import { Kinds } from './kinds'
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
