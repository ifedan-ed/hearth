import { expect, test } from 'vitest'
import { dayOf, firstOf, today } from './format'

test('a day runs from its first moment to the next day, where the person is', () => {
  const { from, until } = dayOf('2026-12-31')
  expect(new Date(from)).toEqual(new Date(2026, 11, 31))
  expect(new Date(until)).toEqual(new Date(2027, 0, 1))
  expect(today(new Date(2026, 0, 5, 23, 59))).toBe('2026-01-05')
})

test('several addresses are the first and a count', () => {
  expect(firstOf([])).toBe('')
  expect(firstOf(['a@x.org'])).toBe('a@x.org')
  expect(firstOf(['a@x.org', 'b@x.org', 'c@x.org'])).toBe('a@x.org and 2 more')
})
