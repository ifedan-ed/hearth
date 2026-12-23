// diary.ts and days.ts: a diary's days, as strings.
import { expect, test } from 'vitest'
import { dayIn, monthBeside, monthDays } from './days'
import { dayLabel, splitDay } from './diary'

const at = new Date('2025-12-27T23:30:00Z')

test('the day is the account zone\'s, not UTC\'s', () => {
  expect(dayIn(at, 'UTC')).toBe('2025-12-27')
  expect(dayIn(at, 'Europe/Berlin')).toBe('2025-12-28')
  expect(dayIn(at, 'America/New_York')).toBe('2025-12-27')
})

test('an unknown zone falls back to the browser\'s instead of failing', () => {
  expect(dayIn(at, 'Not/AZone')).toMatch(/^2025-12-2[78]$/)
})

test('a title\'s day, and what is none', () => {
  expect(splitDay('2026-12-23')).toEqual({ day: '2026-12-23', rest: '' })
  expect(splitDay('2026-12-23 Lagos')).toEqual({ day: '2026-12-23', rest: 'Lagos' })
  expect(splitDay('2026-12-23 (2)')).toEqual({ day: '2026-12-23', rest: '(2)' })
  for (const t of ['2026-02-30', '2026-12-231', '2026-12-23T10', 'Ideas', 'Monday, December 21, 2026', '']) expect(splitDay(t), t).toBeNull()
})

test('a day is written in full, another title as it is', () => {
  expect(dayLabel('2025-12-27', 'en-US')).toBe('Saturday, December 27, 2025')
  expect(dayLabel('2025-12-27', 'en-GB')).toMatch(/^Saturday,? 27 December 2025$/)
  expect(dayLabel('2025-12-27 Lagos', 'en-US')).toBe('Saturday, December 27, 2025 · Lagos')
  expect(dayLabel('Ideas', 'en-US')).toBe('Ideas')
})

test('months: the one beside, and a month\'s days', () => {
  expect(monthBeside('2026-12', 1)).toBe('2027-01')
  expect(monthBeside('2026-01', -1)).toBe('2025-12')
  const dec = monthDays('2026-12', 1) // The 1st is a Tuesday.
  expect([dec.before, dec.days.length, dec.days[0], dec.days[30]]).toEqual([1, 31, '2026-12-01', '2026-12-31'])
  expect(monthDays('2026-12', 0).before).toBe(2)
  expect(monthDays('2028-02', 1).days).toHaveLength(29)
})
