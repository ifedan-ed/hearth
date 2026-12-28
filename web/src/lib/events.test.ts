// Unit tests for the live event stream's reconnecting (lib/events.ts): a
// stream closed for good (a 502 while Hearth restarts) is opened again,
// and the screens catch up once it is back.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

// FakeSource stands in for the browser's EventSource: the test opens,
// fails and closes it, and sends events, by hand.
class FakeSource {
  static CONNECTING = 0
  static OPEN = 1
  static CLOSED = 2
  static all: FakeSource[] = []
  readyState = FakeSource.CONNECTING
  onerror: (() => void) | null = null
  listeners = new Map<string, ((e: { data: string }) => void)[]>()
  constructor(public url: string) {
    FakeSource.all.push(this)
  }
  addEventListener(t: string, f: (e: { data: string }) => void) {
    this.listeners.set(t, [...(this.listeners.get(t) ?? []), f])
  }
  close() {
    this.readyState = FakeSource.CLOSED
  }
  send(t: string, data = '{}') {
    this.readyState = FakeSource.OPEN
    this.listeners.get(t)?.forEach((f) => f({ data }))
  }
  // fail: a network error (the browser retries: CONNECTING) or an answer
  // that is not the stream (closed for good).
  fail(forGood: boolean) {
    this.readyState = forGood ? FakeSource.CLOSED : FakeSource.CONNECTING
    this.onerror?.()
  }
}

describe('events', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.resetModules()
    FakeSource.all = []
    vi.stubGlobal('EventSource', FakeSource)
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('opens a stream closed for good again, waiting longer each time', async () => {
    const ev = await import('./events')
    ev.connect()
    expect(FakeSource.all).toHaveLength(1)
    FakeSource.all[0].fail(true)
    vi.advanceTimersByTime(999)
    expect(FakeSource.all).toHaveLength(1)
    vi.advanceTimersByTime(1)
    expect(FakeSource.all).toHaveLength(2)
    FakeSource.all[1].fail(true)
    vi.advanceTimersByTime(1999)
    expect(FakeSource.all).toHaveLength(2)
    vi.advanceTimersByTime(1)
    expect(FakeSource.all).toHaveLength(3)
    // A hello resets the wait.
    FakeSource.all[2].send('hello')
    FakeSource.all[2].fail(true)
    vi.advanceTimersByTime(1000)
    expect(FakeSource.all).toHaveLength(4)
    ev.disconnect()
  })

  it('leaves a network error to the browser, and stops when disconnected', async () => {
    const ev = await import('./events')
    ev.connect()
    FakeSource.all[0].fail(false)
    vi.advanceTimersByTime(60_000)
    expect(FakeSource.all).toHaveLength(1)
    FakeSource.all[0].fail(true)
    ev.disconnect()
    vi.advanceTimersByTime(60_000)
    expect(FakeSource.all).toHaveLength(1)
  })

  it('catches up on a hello after a failure, not on the first', async () => {
    const ev = await import('./events')
    const caught = vi.fn()
    const hellos = vi.fn()
    ev.on('hello', hellos)
    ev.onCatchUp(caught)
    ev.connect()
    FakeSource.all[0].send('hello')
    expect(hellos).toHaveBeenCalledTimes(1)
    expect(caught).not.toHaveBeenCalled()
    // The browser's own reconnect after a network error.
    FakeSource.all[0].fail(false)
    FakeSource.all[0].send('hello')
    expect(caught).toHaveBeenCalledTimes(1)
    // A refusal, then the stream opened again by events.ts.
    FakeSource.all[0].fail(true)
    vi.advanceTimersByTime(1000)
    FakeSource.all[1].send('hello')
    expect(caught).toHaveBeenCalledTimes(2)
    // Events reach their handlers as before.
    const files = vi.fn()
    ev.on('files', files)
    FakeSource.all[1].send('files', '{"name":"a.txt"}')
    expect(files).toHaveBeenCalledWith({ name: 'a.txt' })
    ev.disconnect()
  })

  it('opens the stream anew at once when the network is back, whatever became of the old one', async () => {
    const ev = await import('./events')
    const caught = vi.fn()
    ev.onCatchUp(caught)
    ev.connect()
    FakeSource.all[0].send('hello')
    // Still open, as the browser sees it.
    dispatchEvent(new Event('online'))
    expect(FakeSource.all.map((s) => s.readyState)).toEqual([2, 0])
    FakeSource.all[1].send('hello')
    expect(caught).toHaveBeenCalledTimes(1)
    // The browser's own next try under way; and none at all, its wait
    // running: that wait opens no second one.
    FakeSource.all[1].fail(false)
    dispatchEvent(new Event('online'))
    expect(FakeSource.all).toHaveLength(3)
    FakeSource.all[2].fail(true)
    dispatchEvent(new Event('online'))
    expect(FakeSource.all).toHaveLength(4)
    FakeSource.all[3].send('hello')
    vi.advanceTimersByTime(20_000)
    expect(FakeSource.all).toHaveLength(4)
    // Signed out, nothing listens any more.
    ev.disconnect()
    dispatchEvent(new Event('online'))
    expect(FakeSource.all).toHaveLength(4)
  })

  it('opens a stream that went silent anew, and catches up', async () => {
    const ev = await import('./events')
    const caught = vi.fn()
    ev.onCatchUp(caught)
    ev.connect()
    FakeSource.all[0].send('hello')
    // Pings keep it, however long.
    for (let i = 0; i < 20; i++) {
      vi.advanceTimersByTime(25_000)
      FakeSource.all[0].send('ping')
    }
    expect(FakeSource.all).toHaveLength(1)
    // The computer sleeps: timers stand still, the clock goes on, and the
    // stream looks open. Seen again, the tab opens another at once.
    vi.setSystemTime(Date.now() + 3_600_000)
    expect(FakeSource.all[0].readyState).toBe(FakeSource.OPEN)
    document.dispatchEvent(new Event('visibilitychange'))
    expect(FakeSource.all).toHaveLength(2)
    expect(FakeSource.all[0].readyState).toBe(FakeSource.CLOSED)
    FakeSource.all[1].send('hello')
    expect(caught).toHaveBeenCalledTimes(1)
    // In view all along (the network changed): within a minute and a half.
    vi.advanceTimersByTime(90_000)
    expect(FakeSource.all.length).toBeGreaterThan(2)
    ev.disconnect()
    const n = FakeSource.all.length
    vi.advanceTimersByTime(600_000)
    expect(FakeSource.all).toHaveLength(n)
  })
})
