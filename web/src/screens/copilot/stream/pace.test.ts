// The reveal's pace (pace.ts): the first word at once, then a word every
// GAP while the buffer is short, faster as it grows, whole words, and
// drained within about DRAIN.
import { describe, expect, it } from 'vitest'
import { DRAIN, GAP, step, type Pace } from './pace'

const fresh = (shown: number): Pace => ({ shown, owed: 0, at: -Infinity })

// run reveals text frame by frame (16 ms each) until all is shown, and
// answers the frames taken and the frames that revealed something.
function run(text: string, from: Pace = fresh(0)): { frames: number; reveals: number; seen: string[] } {
  let p = from
  let t = 0
  const seen: string[] = []
  let frames = 0
  while (p.shown < text.length) {
    t += 16
    const next = step(text, p, 16, t)
    if (next.shown !== p.shown) seen.push(text.slice(0, next.shown))
    p = next
    frames++
  }
  return { frames, reveals: seen.length, seen }
}

describe('the pace of the reveal', () => {
  it('shows the first word on the first frame', () => {
    const p = step('Hello there', fresh(0), 16, 1000)
    expect('Hello there'.slice(0, p.shown)).toBe('Hello ')
  })
  it('reveals whole words with the spaces after them', () => {
    expect(run('One two\nthree  four').seen).toEqual(['One ', 'One two\n', 'One two\nthree  ', 'One two\nthree  four'])
  })
  it('shows a short buffer a word every GAP, never slower', () => {
    const r = run('a b c d e')
    expect(r.reveals).toBe(5)
    // The first at once, then one every second frame (GAP is 30 ms).
    expect(GAP).toBeLessThanOrEqual(32)
    expect(r.frames).toBe(9)
  })
  it('speeds up as the buffer grows, and drains it within about DRAIN', () => {
    const many = Array.from({ length: 400 }, (_, i) => `w${i}`).join(' ')
    const r = run(many)
    // Several words a reveal while the buffer is long.
    expect(r.reveals).toBeLessThan(400 / 3)
    // The rate is the buffer over DRAIN: a large burst takes a few DRAINs
    // at most (the rate falls as the buffer empties, a word per GAP at the end).
    expect(r.frames * 16).toBeLessThan(DRAIN * 1000 * 6)
  })
  it('reveals nothing, and says so, while GAP has not passed', () => {
    const p = step('a b c', { shown: 2, owed: 0, at: 990 }, 16, 1000)
    expect(p.shown).toBe(2)
    expect(step('a b c', p, 16, 1032).shown).toBe(4)
  })
  it('starts where it was told (words after everything was shown)', () => {
    const p = step('Shown already. New words', fresh(15), 16, 0)
    expect(p.shown).toBe('Shown already. New '.length)
  })
  it('holds at the end and owes nothing once drained', () => {
    const p = step('done', { shown: 4, owed: 3, at: 0 }, 16, 100)
    expect(p).toEqual({ shown: 4, owed: 0, at: 0 })
  })
  it('does not jump after a long gap between frames', () => {
    const many = Array.from({ length: 100 }, (_, i) => `w${i}`).join(' ')
    const p = step(many, fresh(0), 10_000, 10_000)
    // A background tab's frame of 10 s counts as 250 ms at most.
    expect(many.slice(0, p.shown).split(' ').length - 1).toBeLessThanOrEqual(Math.ceil((100 / DRAIN) * 0.25))
  })
})
