import { expect, it } from 'vitest'
import { jobFor, KINDS, LARGE, MOST, sizeWords, START } from './presets'

it('asks the tracer for more as the detail goes up, for every kind', () => {
  for (const [kind] of KINDS) {
    const at = (detail: number) => jobFor('/p', { ...START[kind], detail })
    for (let d = 2; d <= 5; d++) {
      expect(at(d).side).toBeGreaterThanOrEqual(at(d - 1).side)
      expect(at(d).options.filterSpeckle).toBeLessThan(at(d - 1).options.filterSpeckle as number)
      expect(at(d).side).toBeLessThanOrEqual(2048)
    }
  }
  expect(jobFor('/p', START.drawing).options).not.toHaveProperty('maxColors')
})

it('says plainly when a drawing is large', () => {
  expect(sizeWords(20_000, 500_000)).toEqual({ text: 'SVG, 20 KB' })
  expect(sizeWords(20_000, 15_000).warning).toBeUndefined()
  expect(sizeWords(600_000, 500_000).warning).toContain('Larger than the picture')
  expect(sizeWords(LARGE + 1, 500_000).warning).toContain('open slowly')
  expect(sizeWords(MOST + 1, 500_000).warning).toContain('Too large to save')
})
