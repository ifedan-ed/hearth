// Calls' keys against a server that serves true notices as something else.
// @vitest-environment node
import { describe, expect, it } from 'vitest'
import { callKey } from './callcrypt'
import { take, type CallNotices } from './callnotice'
import type { Kit } from './worker'

const none = (): CallNotices => ({ keys: new Map(), at: new Map() })
const raw = (n: number) => new Uint8Array(32).fill(n)

describe('a call\'s key', () => {
  it('is only of the call that began with the notice it names', async () => {
    const c = none()
    expect(take(c, 2, 10, 'aa', 0, { notice: 'call' }, raw(1))).toBe(true)
    expect(take(c, 2, 14, 'bb', 10, { notice: 'callkey', n: 1 }, raw(2))).toBe(true)
    expect(take(c, 2, 20, 'cc', 0, { notice: 'call' }, raw(3))).toBe(true)
    const k = { callKeys: c.keys, pendingCall: new Map() } as unknown as Kit
    expect((await callKey(k, { room: 2, seq: 10, start: 10 })).n).toBe(0)
    expect((await callKey(k, { room: 2, seq: 14, start: 10 })).n).toBe(1)
    // The first call's next key given to the second call, and another
    // call's start as this one's next key.
    await expect(callKey(k, { room: 2, seq: 14, start: 20 })).rejects.toThrow('could not be opened')
    await expect(callKey(k, { room: 2, seq: 10, start: 20 })).rejects.toThrow('could not be opened')
  })

  it('made here is its own start, or names the call\'s', async () => {
    const pendingCall = new Map([['aa', { raw: raw(1), n: 0, start: 0 }], ['bb', { raw: raw(2), n: 1, start: 10 }]])
    const k = { callKeys: new Map(), pendingCall } as unknown as Kit
    expect((await callKey(k, { room: 2, seq: 10, start: 10, client: 'aa' })).n).toBe(0)
    expect((await callKey(k, { room: 2, seq: 14, start: 10, client: 'bb' })).n).toBe(1)
  })

  it('is not taken from an old notice under a new number', () => {
    const c = none()
    expect(take(c, 2, 10, 'aa', 0, { notice: 'call' }, raw(1))).toBe(true)
    // Opened again as it was: the same.
    expect(take(c, 2, 10, 'aa', 0, { notice: 'call' }, raw(1))).toBe(true)
    expect(take(c, 2, 30, 'aa', 0, { notice: 'call' }, raw(1))).toBe(false)
    expect(c.keys.size).toBe(0)
    expect(take(c, 2, 30, 'aa', 0, { notice: 'call' }, raw(1))).toBe(false)
    expect(take(c, 2, 10, 'aa', 0, { notice: 'call' }, raw(1))).toBe(false)
  })
})
