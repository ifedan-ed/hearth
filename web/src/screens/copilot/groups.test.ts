import { expect, test } from 'vitest'
import type { ChatInfo } from './capi'
import { byTime } from './groups'

const now = new Date('2026-10-26T12:00:00Z')
const names = (zone: string, ...at: string[]) => byTime(at.map((updatedAt, id) => ({ id, updatedAt }) as ChatInfo), zone, now).map((g) => [g.name, g.chats.length])
const month = (year?: 'numeric') => new Date('2025-12-15').toLocaleDateString([], { month: 'long', year })

test('chats stand under their day, the week, then months', () => {
  expect(names('UTC', '2026-10-26T11:00:00Z', '2026-10-26T00:00:00Z', '2026-10-25T23:59:00Z', '2026-10-24T09:00:00Z', '2026-10-20T00:00:00Z', '2026-10-19T23:00:00Z', '2025-12-15T09:00:00Z')).toEqual([
    ['Today', 2], ['Yesterday', 1], ['This week', 2], [new Date('2026-10-15').toLocaleDateString([], { month: 'long' }), 1], [month('numeric'), 1],
  ])
})

test('the days are those of the time zone, also over a clock change', () => {
  // 23:30 in London on the day of its clock change (25 hours long).
  expect(names('Europe/London', '2026-10-25T23:30:00Z', '2026-10-24T22:30:00Z')).toEqual([['Yesterday', 1], ['This week', 1]])
  expect(names('Asia/Tokyo', '2026-10-25T15:30:00Z')).toEqual([['Today', 1]])
  expect(names('America/New_York', '2026-10-26T03:30:00Z')).toEqual([['Yesterday', 1]])
})

test('no chats, no headings', () => expect(byTime([])).toEqual([]))
