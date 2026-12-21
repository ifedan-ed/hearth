// dayTitle (diary.ts): a diary page's title is its day in the account's
// zone, written in full.
import { expect, test } from 'vitest'
import { dayTitle } from './diary'

const at = new Date('2025-12-27T23:30:00Z')

test('the day is the account zone\'s, not UTC\'s', () => {
  expect(dayTitle(at, 'UTC', 'en-US')).toBe('Saturday, December 27, 2025')
  expect(dayTitle(at, 'Europe/Berlin', 'en-US')).toBe('Sunday, December 28, 2025')
  expect(dayTitle(at, 'America/New_York', 'en-GB')).toMatch(/^Saturday,? 27 December 2025$/)
})

test('an unknown zone falls back to the browser\'s instead of failing', () => {
  expect(dayTitle(at, 'Not/AZone', 'en-US')).toMatch(/^(Saturday|Sunday), December 2[78], 2025$/)
})
