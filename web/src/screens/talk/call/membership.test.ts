// Exercise the real join, move and broadcast paths. Give each notice a
// numbered stand-in so each connection can report which one it received.
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { Room as Chat } from '../store'
import { enterBy, getLive, hangUp, moveTo, onEvent, relay, type Talk, type Way } from './live'

const calls = vi.hoisted(() => ({
  rooms: [] as Array<{ token: string; notices: number[] }>,
  api: vi.fn(), send: vi.fn(), connecting: vi.fn(),
}))
vi.mock('../../../api/client', () => ({ api: calls.api, ApiError: class extends Error {} }))
vi.mock('../../../lib/boot', () => ({ currentBoot: () => ({ user: { id: 1 } }) }))
vi.mock('./e2ee', () => ({ e2eeWorker: vi.fn() }))
vi.mock('livekit-client', () => ({
  BaseKeyProvider: class {
    notices: number[] = []
    onSetEncryptionKey(k: { seq: number }) { this.notices.push(k.seq) }
  },
  ConnectionState: { Connected: 'connected', Disconnected: 'disconnected' },
  RoomEvent: {}, DisconnectReason: {}, Track: { Source: {} }, VideoPresets: { h720: {} },
  Room: class {
    state = 'disconnected'
    remoteParticipants = new Map()
    localParticipant = { trackPublications: new Map(), publishData: calls.send }
    constructor(private options: { encryption: { keyProvider: { notices: number[] } } }) {}
    on() { return this }
    async setE2EEEnabled() {}
    async startAudio() {}
    async connect(_url: string, token: string) {
      if (token === 'relay') await calls.connecting()
      this.state = 'connected'
      calls.rooms.push({ token, notices: this.options.encryption.keyProvider.notices })
    }
    async disconnect() { this.state = 'disconnected' }
  },
}))

const call = { id: 7, room: 2, startedAt: '2026-12-19T00:00:00Z', startedBy: 1,
  video: false, joined: [1], people: [1], keySeq: 3, startSeq: 3 }
const j = { call, token: 'main', url: 'wss://hearth.test' }
const side = { ...j, token: 'side' }
const notice = (seq: number) => ({ key: { seq } as unknown as CryptoKey, n: seq % 16 })
const heard = (keySeq: number, rekey = false) => onEvent({ t: 'call', room: call.room, call: { ...call, keySeq }, rekey })

function held<T>() {
  let resolve!: (value: T) => void
  let reject!: (e: Error) => void
  const promise = new Promise<T>((yes, no) => { resolve = yes; reject = no })
  return { promise, resolve, reject }
}

function chat() {
  const first = vi.fn(async () => notice(call.keySeq))
  const roomOf = vi.fn<Talk['roomOf']>()
  const callKey = vi.fn<Talk['callKey']>(async (_, seq) => notice(seq))
  const sendCallNotice = vi.fn<Talk['sendCallNotice']>().mockResolvedValue({ seq: 5, client: 'here' })
  const by: Way = {
    title: 'Team', direct: false, mini: true, noAnswer: 0, resume: 'chat:2',
    restore: { way: 'chat:2', call: 7, room: 2, video: false, mic: false, camera: false, at: Date.now() },
    layer: vi.fn(), join: async () => ({ j, key: first }), leave: vi.fn(),
    talk: { roomOf, callKey, sendCallNotice, hasCallEnded: vi.fn(), applyCall: vi.fn() },
  }
  return { first, roomOf, callKey, sendCallNotice, start: () => enterBy(2, false, by) }
}

beforeEach(() => {
  vi.useFakeTimers()
  calls.rooms.length = 0
  calls.api.mockReset()
  calls.send.mockReset()
  calls.connecting.mockReset()
})
afterEach(async () => {
  await hangUp()
  vi.clearAllTimers()
  vi.useRealTimers()
})

it('uses a notice heard by the chat before the ticket arrived', async () => {
  const a = chat()
  a.roomOf.mockReturnValue({ call: { ...call, keySeq: 6 } } as Chat)
  await a.start()
  expect(a.first).not.toHaveBeenCalled()
  expect(calls.rooms).toEqual([{ token: 'main', notices: [6] }])
})

for (const result of ['success', 'failure']) {
  it('follows newer notices before connecting after a late first ' + result, async () => {
    const a = chat()
    const old = held<ReturnType<typeof notice>>()
    const asked = held<void>()
    a.first.mockImplementation(() => { asked.resolve(); return old.promise })
    const starting = a.start()
    await asked.promise
    await heard(7)
    await heard(4)
    if (result === 'failure') old.reject(new Error('older notice unavailable'))
    else old.resolve(notice(3))
    await starting
    expect(a.callKey).toHaveBeenCalledExactlyOnceWith(2, 7)
    expect(calls.rooms).toEqual([{ token: 'main', notices: [7] }])
  })
}

it('uses the installed key in a breakout and a host broadcast', async () => {
  const a = chat()
  await a.start()
  await heard(9)
  await heard(5)
  await moveTo(side, 1)
  const sent = relay(j.url, ['relay'], 'message', new Uint8Array())
  await vi.advanceTimersByTimeAsync(601)
  await sent
  expect(calls.send).toHaveBeenCalledTimes(1)
  expect(calls.rooms).toEqual([
    { token: 'main', notices: [3, 9] },
    { token: 'side', notices: [9] },
    { token: 'relay', notices: [9] },
  ])
})

it('shares a pending notice across a move and follows a newer event between rooms', async () => {
  const a = chat()
  await a.start()
  const next = held<ReturnType<typeof notice>>()
  a.callKey.mockReturnValueOnce(next.promise)
  const changing = heard(8)
  const moving = moveTo(side, 1)
  await vi.advanceTimersByTimeAsync(1)
  expect(a.callKey).toHaveBeenCalledTimes(1)
  await heard(10)
  next.resolve(notice(8))
  await Promise.all([changing, moving])
  expect(calls.rooms).toEqual([{ token: 'main', notices: [3] }, { token: 'side', notices: [10] }])
  expect(getLive()).toMatchObject({ part: 1, reconnecting: false })
})

it('cancels a broadcast already connecting when a new room takes over', async () => {
  await chat().start()
  const opening = held<void>()
  const release = held<void>()
  calls.connecting.mockImplementationOnce(() => { opening.resolve(); return release.promise })
  const sent = relay(j.url, ['relay'], 'message', new Uint8Array())
  await opening.promise
  await moveTo(side, 1)
  release.resolve()
  await vi.advanceTimersByTimeAsync(601)
  await sent
  expect(calls.send).not.toHaveBeenCalled()
})

for (const accepted of [5, 6]) {
  it('uses the server-confirmed notice ' + accepted + ' after a membership change', async () => {
    const a = chat()
    await a.start()
    calls.api.mockResolvedValue({ ...call, keySeq: accepted })
    await heard(3, true)
    expect(a.sendCallNotice).toHaveBeenCalledExactlyOnceWith(2, 3, { notice: 'callkey', n: 4 })
    expect(calls.api).toHaveBeenCalledExactlyOnceWith('POST', '/talk/rooms/2/calls/7/key', { seq: 5 })
    await moveTo(side, 1)
    expect(calls.rooms).toEqual([{ token: 'main', notices: [3, accepted] }, { token: 'side', notices: [accepted] }])
  })
}

it('drops an unconfirmed notice and a ticket for another call', async () => {
  const a = chat()
  await a.start()
  calls.api.mockRejectedValue(new Error('request refused'))
  await heard(3, true)
  await moveTo({ ...side, call: { ...call, id: 4 } }, 1)
  expect(getLive()?.part).toBe(0)
  expect(calls.rooms).toEqual([{ token: 'main', notices: [3] }])
})
