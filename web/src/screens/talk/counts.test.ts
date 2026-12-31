// @vitest-environment node
import { expect, test } from 'vitest'
import { delivery, fromList, receipt } from './counts'

const first = { lastSeq: 1, readSeq: 1, msgs: 1, unread: 0 }

test('a late room list cannot erase a delivery or bring a read badge back', () => {
  const second = delivery(first, 3, 2, true, false).counts
  expect(second).toMatchObject({ msgs: 2, unread: 1 })
  expect(fromList(first, second)).toEqual(second)
  const read = receipt(second, 3)
  expect(fromList(second, read)).toMatchObject({ unread: 0, readSeq: 3 })
})

test('a receipt arriving before its message still counts when a newer one arrives first', () => {
  const read = receipt(first, 3, 2)
  const after = delivery(read, 4, 3, true, false)
  expect(after.arrived).toBe(true)
  expect(after.counts).toMatchObject({ msgs: 3, unread: 1 })
  for (const [seq, n] of [[3, 2], [4, 3]]) {
    const late = delivery(after.counts, seq, n, true, false)
    expect(late.arrived).toBe(false)
    expect(late.counts).toEqual(after.counts)
  }
  expect(receipt(after.counts, 1, 1)).toEqual(after.counts)
})

test('reactions leave the preview alone and out of order sends clear only messages through their sequence', () => {
  const reaction = delivery(first, 3, 2, false, false)
  expect(reaction.arrived).toBe(false)
  const before = delivery(reaction.counts, 2, 2, true, false)
  expect(before.arrived).toBe(true)
  expect(before.counts).toMatchObject({ lastSeq: 3, msgs: 2, unread: 1 })
  const newest = delivery(before.counts, 5, 4, true, false)
  const mine = delivery(newest.counts, 4, 3, true, true)
  expect(mine.arrived).toBe(false)
  expect(mine.counts).toMatchObject({ msgs: 4, readSeq: 4, unread: 1 })
})

test('an older server need not send a message number', () => {
  const newer = delivery(first, 2, undefined, true, false).counts
  expect(newer).toMatchObject({ msgs: 2, unread: 1 })
  const twice = delivery(newer, 2, undefined, true, false)
  expect(twice.arrived).toBe(false)
  expect(twice.counts).toEqual(newer)
  expect(receipt(newer, 2)).toMatchObject({ msgs: 2, unread: 0 })
})

test('a message sent later leaves what came before it unread', () => {
  const room = { lastSeq: 5, readSeq: 3, msgs: 5, unread: 2 }
  expect(delivery(room, 6, 6, true, true, true).counts).toMatchObject({ msgs: 6, readSeq: 3, unread: 2 })
  expect(delivery({ ...room, readSeq: 5, unread: 0 }, 6, 6, true, true, true).counts).toMatchObject({ readSeq: 6, unread: 0 })
})
