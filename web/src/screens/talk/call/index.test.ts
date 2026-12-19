// The shell can forward a ring before the chat list arrives, or at the
// same time as the call layer's own listener.
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { Call } from '../store'
import { getState, onEvent, RING_FOR, startCall } from './index'

const talk = vi.hoisted(() => ({
  state: { status: 'idle' },
  wire: vi.fn(), open: vi.fn<() => Promise<void>>(),
  roomOf: vi.fn<() => { kind: string; name: string; call?: Call }>(),
  hasCallEnded: vi.fn(), callKey: vi.fn(), sendCallNotice: vi.fn(), applyCall: vi.fn(),
}))
vi.mock('../store', () => talk)
const media = vi.hoisted(() => ({ enter: vi.fn(), onEvent: vi.fn() }))
vi.mock('./live', () => media)
vi.mock('../../../lib/events', () => ({ on: vi.fn() }))
vi.mock('../../../lib/boot', () => ({ currentBoot: () => ({ user: { id: 2 } }) }))
vi.mock('../../../api/client', () => ({ api: vi.fn() }))
vi.mock('./Layer', () => ({ mountLayer: vi.fn() }))

const call = { id: 17, room: 3, startedAt: '2026-12-19T00:00:00Z', startedBy: 1,
  video: true, joined: [1], people: [1], keySeq: 3, startSeq: 3 }
const ring = { t: 'call', room: call.room, call, ring: true }
let ready: () => void
beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date(call.startedAt))
  media.enter.mockClear()
  talk.state.status = 'idle'
  talk.open.mockReset().mockReturnValue(new Promise<void>((done) => { ready = done }))
  talk.roomOf.mockReturnValue({ kind: 'group', name: 'Team', call })
})
afterEach(() => {
  window.dispatchEvent(new Event('pagehide'))
  vi.runAllTimers()
  vi.useRealTimers()
})

it('lets only the latest start reach media while the list is pending', async () => {
  const first = startCall(9, false)
  const second = startCall(3, true, call)
  ready()
  await Promise.all([first, second])
  expect(media.enter).toHaveBeenCalledExactlyOnceWith({ room: 3, video: true, call }, expect.anything())
})

it('retires a pending answer and ring when the page goes away', async () => {
  const pending = onEvent(ring)
  const answer = startCall(4, true, { ...call, id: 18, room: 4 })
  window.dispatchEvent(new Event('pagehide'))
  ready()
  await Promise.all([pending, answer])
  expect(media.enter).not.toHaveBeenCalled()
  expect(getState()).toMatchObject({ live: false, ringing: [] })
})

const updates: Array<[string, { call: Call; declined?: number }]> = [
  ['hangs up', { call: { ...call, endedAt: call.startedAt } }],
  ['answers on another tab', { call: { ...call, people: [1, 2] } }],
  ['declines on another tab', { call, declined: 2 }],
]
for (const [action, update] of updates) {
  it('cancels the pending ring if someone ' + action + ' while Talk opens', async () => {
    const pending = onEvent(ring)
    await onEvent({ t: 'call', room: call.room, ...update })
    ready()
    await pending
    expect(getState().ringing).toHaveLength(0)
    expect(vi.getTimerCount()).toBe(0)
  })
}

it('drops a call already absent from the newly requested list', async () => {
  talk.roomOf.mockReturnValue({ kind: 'group', name: 'Team' })
  const pending = onEvent(ring)
  ready()
  await pending
  expect(getState().ringing).toHaveLength(0)
})

it('rings just once for the time left, even when Talk was opening before the ring', async () => {
  talk.state.status = 'opening'
  talk.roomOf.mockReturnValue({ kind: 'group', name: 'Team' })
  vi.advanceTimersByTime(4_000)
  const pending = Promise.all([onEvent(ring), onEvent(ring)])
  vi.advanceTimersByTime(5_000)
  ready()
  await pending
  expect(talk.open).toHaveBeenCalledTimes(1)
  expect(getState().ringing).toHaveLength(1)
  vi.advanceTimersByTime(RING_FOR - 9_001)
  expect(getState().ringing).toHaveLength(1)
  vi.advanceTimersByTime(1)
  expect(getState().ringing).toHaveLength(0)
})

it('never starts a ring if opening Talk outlasts it', async () => {
  const pending = onEvent(ring)
  vi.advanceTimersByTime(RING_FOR)
  ready()
  await pending
  expect(getState().ringing).toHaveLength(0)
})
