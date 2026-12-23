// NoteSync with the network gone: the edit is kept and tried again at a
// calm pace. It once asked again at once, thousands of times a second.
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

const push = vi.fn()
vi.mock('./napi', () => ({
  fromB64: () => new Uint8Array(),
  napi: { push, join: async () => [], leave: async () => {}, updatesAfter: async () => ({ updates: [], last: 0 }) },
}))
vi.mock('../../lib/events', () => ({ on: () => () => {} }))

const { NoteSync } = await import('./collab')

beforeEach(() => void vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

it('tries a dropped edit every two seconds, and sends it once when the network is back', async () => {
  push.mockReset().mockRejectedValue(new TypeError('offline'))
  const sync = new NoteSync('p', true, null, 0, { reload: () => {}, viewers: () => {}, changed: () => {} })
  sync.doc.getText('t').insert(0, 'a')
  await vi.advanceTimersByTimeAsync(9_000)
  expect(push.mock.calls.length).toBe(5)
  expect(sync.idle()).toBe(false)
  push.mockReset().mockResolvedValue({ seq: 1 })
  await vi.advanceTimersByTimeAsync(5_000)
  expect(push).toHaveBeenCalledTimes(1)
  expect(sync.idle()).toBe(true)
  sync.close()
})
