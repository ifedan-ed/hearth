// When a call says Reconnecting because nothing arrives (stall.ts).
import { describe, expect, it } from 'vitest'

import { POLL_MS, STALL_MS, StallWatch } from './stall'

// run feeds one sample a POLL_MS and gives what each said.
const run = (w: StallWatch, samples: (number | undefined)[], from = 0) => samples.map((b, i) => w.sample(b, from + i * POLL_MS))

describe('a call standing still', () => {
  it('is said after 2.5 s of no bytes, never before', () => {
    const w = new StallWatch()
    const said = run(w, [100, 200, 300, 300, 300, 300, 300, 300, 300])
    // The count stood still from the third sample (1 s): said at 3.5 s.
    expect(said.indexOf(true) * POLL_MS).toBe(1_000 + STALL_MS)
    expect(said.slice(0, 7).every((s) => !s)).toBe(true)
  })

  it('goes at the first bytes that come in again', () => {
    const w = new StallWatch()
    run(w, [100, 100, 100, 100, 100, 100, 100])
    expect(w.sample(100, 3_500)).toBe(true)
    expect(w.sample(150, 4_000)).toBe(false)
    expect(w.sample(150, 4_500)).toBe(false)
  })

  it('is never said while nothing is expected, and starts afresh after', () => {
    const w = new StallWatch()
    expect(run(w, Array(20).fill(undefined)).some(Boolean)).toBe(false)
    // Someone came: the wait starts from their first sample.
    expect(run(w, [500, 500, 500, 500, 500], 10_000).some(Boolean)).toBe(false)
  })

  it('counts fewer bytes (a track gone from the count) as movement', () => {
    const w = new StallWatch()
    run(w, [900, 900, 900, 900, 900])
    expect(w.sample(400, 2_500)).toBe(false)
    expect(w.sample(400, 4_000)).toBe(false)
    expect(w.sample(400, 5_000)).toBe(true)
  })
})
