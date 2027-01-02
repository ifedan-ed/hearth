// The server can accept a join before a browser has the ticket or key.
// Hold those replies in either order; no test here should open a device.
import { afterEach, expect, it, vi } from 'vitest'
import { enterBy, getLive, hangUp, lkRoom, onEvent, resumeChat, type Way } from './live'
import { remember, resumable } from './resume'

vi.mock('./e2ee', () => ({ e2eeWorker: vi.fn() }))
vi.mock('livekit-client', () => ({
  BaseKeyProvider: class {}, DisconnectReason: {}, Track: { Source: {} },
  Room: class { constructor() { throw new Error('unexpected media connection') } },
}))

type Ticket = Awaited<ReturnType<Way['join']>>

function held<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: Error) => void
  const promise = new Promise<T>((yes, no) => { resolve = yes; reject = no })
  return { promise, resolve, reject }
}

// Each attempt gets its own leave spy, even in the same room.
function attempt(room: number, hasCallEnded?: Way['hasCallEnded'], restore?: Way['restore']) {
  const ticket = held<Ticket>()
  const leave = vi.fn()
  const by: Way = {
    title: 'Call', direct: true, mini: true, noAnswer: 30_000, resume: restore?.way ?? 'chat:' + room, restore,
    layer: () => {}, join: () => ticket.promise, leave, hasCallEnded,
  }
  const done = enterBy(room, true, by)
  return { ticket, leave, done }
}

const call = { id: 11, room: 1, startedAt: '2026-12-19T00:00:00Z', startedBy: 1,
  video: true, joined: [1], people: [1], keySeq: 3, startSeq: 3 }
const j = { call, token: 'unused', url: 'wss://hearth.test' }

afterEach(async () => { await hangUp(); remember(null) })

it('keeps both devices off for an older reload record without device choices', async () => {
  sessionStorage.setItem('hearth.call', JSON.stringify({ way: 'chat:1', call: 11, room: 1, video: true, at: Date.now() }))
  const restore = resumable('chat:')
  expect(restore).not.toBeNull()
  const a = attempt(1, undefined, restore!)
  expect(getLive()).toMatchObject({ video: true, mic: false, camera: false })
  await hangUp()
  a.ticket.resolve({ j, key: null })
  await a.done
})

for (const reason of ['a newer press', 'a replacement record']) {
  it('abandons automatic re-entry after ' + reason + ' during chat startup', async () => {
    const r = { way: 'chat:1', call: 11, room: 1, video: true, mic: true, camera: true, at: Date.now() }
    remember(r)
    const talk = { roomOf: vi.fn(), callKey: vi.fn(), sendCallNotice: vi.fn(), applyCall: vi.fn(), hasCallEnded: vi.fn() }
    const layer = vi.fn()
    const loading = held<void>()
    let current = true
    const pending = resumeChat({ talk, layer, ringFor: 30_000 }, () => loading.promise, () => current)
    if (reason === 'a newer press') current = false
    else remember({ ...r, call: 12, mic: false })
    loading.resolve()
    await pending
    expect(talk.roomOf).not.toHaveBeenCalled()
    expect(layer).not.toHaveBeenCalled()
    expect(resumable('chat:')).not.toBeNull()
  })
}

it('restores only the exact meeting, in the call that took the place of the one it was alone in', async () => {
  remember({ way: 'meet:demo2', call: 10, room: 1, video: true, mic: true, camera: false, at: Date.now() })
  expect(resumable('meet:demo')).toBeNull()
  const a = attempt(0, undefined, resumable('meet:demo2')!)
  const key = vi.fn(async () => { throw new Error('went in') })
  a.ticket.resolve({ j, key })
  await a.done
  expect(key).toHaveBeenCalled()
  expect(getLive()).toMatchObject({ note: 'went in' })
})

it('never opens devices for the call after the one a chat was in', async () => {
  remember({ way: 'chat:1', call: 10, room: 1, video: true, mic: true, camera: false, at: Date.now() })
  const a = attempt(1, undefined, resumable('chat:')!)
  expect(getLive()).toMatchObject({ video: true, mic: true, camera: false })
  const key = vi.fn(async () => { throw new Error('opened a different meeting') })
  a.ticket.resolve({ j, key })
  await a.done
  expect(key).not.toHaveBeenCalled()
  expect(a.leave).toHaveBeenCalledExactlyOnceWith(call, false)
  expect(getLive()).toMatchObject({ phase: 'over', note: 'The call ended' })
})

it('drops a ticket when the chat heard the call end before learning its id', async () => {
  const ended = new Set<number>()
  const a = attempt(1, (id) => ended.has(id))
  const key = vi.fn(async () => { throw new Error('opened an obsolete ticket') })
  ended.add(call.id)
  await onEvent({ t: 'call', room: 1, call: { ...call, endedAt: '2026-12-19T00:01:00Z' } })
  a.ticket.resolve({ j, key })
  await a.done
  expect(key).not.toHaveBeenCalled()
  expect(a.leave).not.toHaveBeenCalled()
  expect(lkRoom()).toBeNull()
  expect(getLive()).toMatchObject({ phase: 'over', note: 'Call ended' })
})

it('leaves a late ticket without requesting the media key', async () => {
  const a = attempt(1)
  await hangUp()
  const key = vi.fn(async () => { throw new Error('no key') })
  a.ticket.resolve({ j, key })
  await a.done
  expect(a.leave).toHaveBeenCalledExactlyOnceWith(call, false)
  expect(key).not.toHaveBeenCalled()
  expect(getLive()).toBeNull()
  expect(lkRoom()).toBeNull()
})

it('does not hang up a second attempt which can own the same ticket', async () => {
  const a = attempt(1)
  await hangUp()
  const b = attempt(1)
  a.ticket.resolve({ j, key: null })
  await a.done
  expect(a.leave).not.toHaveBeenCalled()
  expect(getLive()?.phase).toBe('connecting')
  await hangUp()
  b.ticket.resolve({ j, key: null })
  await b.done
  expect(b.leave).toHaveBeenCalledExactlyOnceWith(call, false)
})

it('ignores a refused old join after another call starts', async () => {
  const a = attempt(1)
  await hangUp()
  const b = attempt(2)
  a.ticket.reject(new Error('old refusal'))
  await a.done
  expect(getLive()).toMatchObject({ room: 2, phase: 'connecting' })
  await hangUp()
  b.ticket.reject(new Error('closed'))
  await b.done
  expect(getLive()).toBeNull()
})

it('can leave while the key is pending and ignores its later failure', async () => {
  const a = attempt(1)
  const key = held<never>()
  const asked = held<void>()
  a.ticket.resolve({ j, key: () => { asked.resolve(); return key.promise } })
  await asked.promise
  expect(getLive()?.call?.id).toBe(call.id)
  await Promise.all([hangUp(), hangUp()])
  expect(a.leave).toHaveBeenCalledExactlyOnceWith(call, false)
  key.reject(new Error('late key failure'))
  await a.done
  expect(getLive()).toBeNull()
  expect(lkRoom()).toBeNull()
})

it('releases the accepted ticket on a key failure without a manual leave', async () => {
  const a = attempt(1)
  a.ticket.resolve({ j, key: async () => { throw new Error('missing key') } })
  await a.done
  expect(a.leave).toHaveBeenCalledExactlyOnceWith(call, false)
  expect(getLive()).toMatchObject({ phase: 'over', note: 'missing key' })
})

it('releases the old ticket if the same-chat replacement fails', async () => {
  const a = attempt(1)
  await hangUp()
  const b = attempt(1)
  a.ticket.resolve({ j, key: null })
  await a.done
  expect(a.leave).not.toHaveBeenCalled()
  b.ticket.reject(new Error('refused'))
  await b.done
  expect(a.leave).toHaveBeenCalledExactlyOnceWith(call, false)
  expect(b.leave).not.toHaveBeenCalled()
})

it('hands a shared ticket to the second attempt until it leaves', async () => {
  const a = attempt(1)
  await hangUp()
  const b = attempt(1)
  a.ticket.resolve({ j, key: null })
  await a.done
  const asked = held<void>()
  const key = held<never>()
  b.ticket.resolve({ j, key: () => { asked.resolve(); return key.promise } })
  await asked.promise
  await hangUp()
  key.reject(new Error('closed'))
  await b.done
  expect(a.leave).not.toHaveBeenCalled()
  expect(b.leave).toHaveBeenCalledExactlyOnceWith(call, false)
})

for (const note of ['Declined', 'Call ended']) {
  it('handles ' + note + ' before the first media key', async () => {
    const a = attempt(1)
    const key = held<never>()
    const asked = held<void>()
    a.ticket.resolve({ j, key: () => { asked.resolve(); return key.promise } })
    await asked.promise
    await onEvent(note === 'Declined'
      ? { t: 'call', room: 1, call, declined: 2 }
      : { t: 'call', room: 1, call: { ...call, endedAt: '2026-12-19T00:01:00Z' } })
    expect(getLive()).toMatchObject({ phase: 'over', note })
    key.reject(new Error('late error'))
    await a.done
    expect(getLive()).toMatchObject({ phase: 'over', note })
    expect(a.leave).toHaveBeenCalledTimes(note === 'Declined' ? 1 : 0)
    expect(lkRoom()).toBeNull()
  })
}

for (const stage of ['ticket', 'key']) {
  it('retires a hidden page waiting for its ' + stage, async () => {
    const a = attempt(1)
    const key = held<never>()
    const asked = held<void>()
    const resolve = vi.fn(() => { asked.resolve(); return key.promise })
    try {
      if (stage === 'key') {
        a.ticket.resolve({ j, key: resolve })
        await asked.promise
      }
      window.dispatchEvent(new Event('pagehide'))
      if (stage === 'key') key.reject(new Error('late key'))
      else a.ticket.resolve({ j, key: resolve })
      await a.done
      expect(a.leave).toHaveBeenCalledExactlyOnceWith(call, true)
      expect(resolve).toHaveBeenCalledTimes(stage === 'key' ? 1 : 0)
      expect(getLive()).toBeNull()
      expect(lkRoom()).toBeNull()
    } finally {
      window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }))
    }
  })
}
