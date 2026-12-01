// Dictation's ending: stop() keeps the words still being recognised,
// cancel() (a panel closed) lets go of the microphone at once and hands
// over nothing more. The browser's audio objects are stand-ins: a
// microphone whose tracks record being stopped, a context whose worklet
// node the test feeds, and a transcribe request the test answers.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const answers: Array<{ resolve: (t: { text: string }) => void; signal?: AbortSignal }> = []
vi.mock('../../api/client', () => ({
  ApiError: class extends Error {},
  api: (_m: string, _p: string, _b: unknown, o: { signal?: AbortSignal }) => new Promise((resolve, reject) => {
    answers.push({ resolve, signal: o.signal })
    o.signal?.addEventListener('abort', () => reject(new DOMException('Stopped', 'AbortError')))
  }),
}))

const { Dictation } = await import('./engine')

type Track = { readyState: string; stop(): void }
let tracks: Track[] = []
let feed: ((block: Float32Array) => void) | null = null
let ctxState = 'running'
let workletFails = false

beforeEach(() => {
  ctxState = 'running'
  workletFails = false
  tracks = []
  answers.length = 0
  feed = null
  // 16 kHz, so the resampler hands frames through as they are.
  class Ctx {
    sampleRate = 16000
    state = ctxState
    audioWorklet = { addModule: async () => { if (workletFails) throw new Error('no worklet') } }
    createMediaStreamSource() { return { connect() {} } }
    resume = () => (ctxState === 'suspended' ? new Promise<void>(() => {}) : Promise.resolve())
    close = async () => { this.state = 'closed' }
  }
  class Node {
    port = { onmessage: null as null | ((m: { data: Float32Array }) => void), close() {} }
    constructor() { feed = (b) => this.port.onmessage?.({ data: b }) }
    disconnect() {}
  }
  vi.stubGlobal('AudioContext', Ctx)
  vi.stubGlobal('AudioWorkletNode', Node)
  vi.stubGlobal('navigator', {
    mediaDevices: {
      getUserMedia: async () => {
        const t: Track = { readyState: 'live', stop() { this.readyState = 'ended' } }
        tracks.push(t)
        return { getTracks: () => [t] }
      },
    },
  })
})

afterEach(() => vi.unstubAllGlobals())

// speak feeds a second of tone and then a second of quiet: one piece.
function speak() {
  const block = (level: number) => new Float32Array(320).fill(level)
  for (let i = 0; i < 20; i++) feed!(block(0)) // the room, learned quiet
  for (let i = 0; i < 50; i++) feed!(block(0.3))
  for (let i = 0; i < 50; i++) feed!(block(0))
}

function hooks() {
  const seen = { finals: [] as string[], ended: 0, errors: [] as string[] }
  return {
    seen,
    hooks: {
      interim: () => {},
      final: (t: string) => seen.finals.push(t),
      error: (m: string) => seen.errors.push(m),
      ended: () => seen.ended++,
    },
  }
}

const settle = () => new Promise((r) => setTimeout(r, 0))

describe('Dictation', () => {
  it('stop keeps the words being recognised, then ends', async () => {
    const { seen, hooks: h } = hooks()
    const d = new Dictation(h)
    await d.start()
    speak()
    d.stop()
    expect(tracks.every((t) => t.readyState === 'ended')).toBe(true)
    expect(seen.ended).toBe(0)
    const final = answers.at(-1)!
    final.resolve({ text: 'kept words' })
    await settle()
    expect(seen.finals).toEqual(['kept words'])
    expect(seen.ended).toBe(1)
  })

  it('cancel lets go of the microphone at once and hands over nothing more', async () => {
    const { seen, hooks: h } = hooks()
    const d = new Dictation(h)
    await d.start()
    speak()
    expect(answers.length).toBeGreaterThan(0)
    d.cancel()
    expect(tracks.every((t) => t.readyState === 'ended')).toBe(true)
    expect(seen.ended).toBe(1)
    expect(answers.every((a) => a.signal?.aborted)).toBe(true)
    answers.forEach((a) => a.resolve({ text: 'late words' }))
    await settle()
    expect(seen.finals).toEqual([])
    expect(seen.errors).toEqual([])
    d.cancel()
    expect(seen.ended).toBe(1)
  })

  it('cancel after stop drops the words still on their way', async () => {
    const { seen, hooks: h } = hooks()
    const d = new Dictation(h)
    await d.start()
    speak()
    d.stop()
    d.cancel()
    await settle()
    expect(seen.finals).toEqual([])
    expect(seen.errors).toEqual([])
    expect(seen.ended).toBe(1)
  })

  it('cancel while the microphone is being asked for never leaves it on', async () => {
    const { seen, hooks: h } = hooks()
    const d = new Dictation(h)
    const started = d.start()
    d.cancel()
    await started
    expect(tracks.length).toBe(1)
    expect(tracks[0].readyState).toBe('ended')
    expect(seen.ended).toBe(1)
  })

  it('a start that fails after the microphone was given lets go of it', async () => {
    workletFails = true
    const d = new Dictation(hooks().hooks)
    await expect(d.start()).rejects.toThrow('no worklet')
    expect(tracks[0].readyState).toBe('ended')
  })

  it('audio that never starts is an error, not a wait for ever', async () => {
    vi.useFakeTimers()
    try {
      ctxState = 'suspended'
      const d = new Dictation(hooks().hooks)
      const started = d.start()
      const failed = expect(started).rejects.toThrow(/did not start recording/)
      await vi.advanceTimersByTimeAsync(5000)
      await failed
      expect(tracks[0].readyState).toBe('ended')
    } finally {
      vi.useRealTimers()
    }
  })
})
