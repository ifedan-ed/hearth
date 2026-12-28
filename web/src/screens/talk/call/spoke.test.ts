import { expect, it } from 'vitest'
import { Spoke } from './spoke'

it('adds up each turn, and the one going on', () => {
  const s = new Spoke()
  s.now(['1', '2'], 1000)
  s.now(['1'], 3000)
  s.now(['1'], 4000)
  expect([s.of('1', 5000), s.of('2', 5000), s.of('3', 5000)]).toEqual([4000, 2000, 0])
  s.now([], 6000)
  s.now(['2'], 9000)
  expect([s.of('1', 9500), s.of('2', 9500)]).toEqual([5000, 2500])
})
