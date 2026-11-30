import { describe, expect, it } from 'vitest'
import { FRAME, RATE, Resampler, Segmenter, wav, type SegmentEvent } from './audio'
import { joinText } from './join'

describe('joinText', () => {
  it('spaces and capitals words as the field needs them', () => {
    expect(joinText('', 'hello there')).toBe('Hello there')
    expect(joinText('Dear Ada,', 'thank you')).toBe(' thank you')
    expect(joinText('Dear Ada, ', 'thank you')).toBe('thank you')
    expect(joinText('It works.', 'next one')).toBe(' Next one')
    expect(joinText('Is it?" ', 'yes')).toBe('Yes')
    expect(joinText('line\n', 'next')).toBe('Next')
    expect(joinText('word', ', and')).toBe(', and')
    expect(joinText('word', '.\n\nNew')).toBe('.\n\nNew')
    expect(joinText('word', 'Adams')).toBe(' Adams')
    expect(joinText('x', '')).toBe('')
  })
})

describe('Resampler', () => {
  it('brings 48 kHz down to 16 kHz across blocks', () => {
    const r = new Resampler(48000)
    let n = 0
    for (let i = 0; i < 100; i++) n += r.push(new Float32Array(128).fill(0.5)).length
    expect(Math.abs(n - (12800 / 3))).toBeLessThanOrEqual(1)
    expect(r.push(new Float32Array(3).fill(0.5))[0]).toBeCloseTo(0.5)
  })
  it('handles rates that do not divide evenly', () => {
    const r = new Resampler(44100)
    const out = r.push(new Float32Array(44100))
    expect(Math.abs(out.length - RATE)).toBeLessThanOrEqual(1)
  })
})

describe('wav', () => {
  it('writes a 16 kHz 16-bit mono header and the samples', async () => {
    const b = wav(Float32Array.from([0, 1, -1]))
    const v = new DataView(await b.arrayBuffer())
    expect(b.size).toBe(44 + 6)
    expect(String.fromCharCode(...new Uint8Array(await b.slice(0, 4).arrayBuffer()))).toBe('RIFF')
    expect(v.getUint32(24, true)).toBe(RATE)
    expect(v.getInt16(46, true)).toBe(0x7fff)
    expect(v.getInt16(48, true)).toBe(-0x8000)
  })
})

// feed runs frames of the given loudness through a segmenter, 20 ms apart.
function feed(s: Segmenter, plan: [level: number, ms: number][], t0 = 0) {
  const events: (SegmentEvent & { at: number })[] = []
  let t = t0
  for (const [level, ms] of plan) {
    for (let i = 0; i < ms / 20; i++) {
      t += 20
      for (const e of s.push(new Float32Array(FRAME).fill(level), t)) events.push({ ...e, at: t })
    }
  }
  return { events, t }
}

describe('Segmenter', () => {
  it('cuts speech into a piece at a pause, with the pre-roll and a short tail', () => {
    const s = new Segmenter()
    const { events } = feed(s, [[0.001, 1000], [0.2, 2500], [0.001, 800]])
    expect(events.map((e) => e.kind)).toEqual(['start', 'interim', 'interim', 'final'])
    const final = events.at(-1)!
    if (final.kind !== 'final') throw new Error('no final')
    // Speech ended at 3500 ms; the piece ends 500 ms of quiet later.
    expect(final.quietMs).toBe(500)
    expect(final.at).toBe(4000)
    // 300 ms before + 2.5 s of speech + 200 ms after, give or take a frame.
    expect(Math.abs(final.samples.length / RATE - 3.0)).toBeLessThanOrEqual(0.08)
  })
  it('drops a click', () => {
    const s = new Segmenter()
    const { events } = feed(s, [[0.001, 500], [0.3, 100], [0.001, 800]])
    expect(events.map((e) => e.kind)).toEqual(['start', 'drop'])
  })
  it('cuts long speech at the longest piece and carries on', () => {
    const s = new Segmenter({ maxMs: 2000 })
    const { events } = feed(s, [[0.001, 200], [0.2, 4500], [0.001, 600]])
    expect(events.filter((e) => e.kind === 'final')).toHaveLength(3)
    expect(new Set(events.map((e) => e.id)).size).toBe(3)
  })
  it('learns the room: steady noise is not speech', () => {
    const s = new Segmenter()
    const { events } = feed(s, [[0.02, 3000], [0.025, 2000]])
    expect(events).toEqual([])
  })
  it('flush ends the piece being spoken', () => {
    const s = new Segmenter()
    feed(s, [[0.001, 400], [0.2, 600]])
    const [e] = s.flush()
    expect(e.kind).toBe('final')
    expect(s.flush()).toEqual([])
  })
})
