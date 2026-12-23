// The level bar's scale: silence empty, a loud voice full, quiet speech
// well on the way.
import { expect, it } from 'vitest'
import { loudness } from './hear'

it('shows a peak as the ear judges it', () => {
  expect(loudness(0)).toBe(0)
  expect(loudness(0.0001)).toBe(0)
  expect(loudness(1)).toBe(1)
  expect(loudness(0.03)).toBeGreaterThan(0.4)
  expect(loudness(0.3)).toBeGreaterThan(loudness(0.03))
})
