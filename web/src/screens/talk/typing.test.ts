import { expect, test } from 'vitest'
import { sayTyping, typingSent } from './typing'

test('typing is said every three seconds in each room, and anew for each message', () => {
  expect(sayTyping(1, 1000)).toBe(true)
  expect(sayTyping(1, 3900)).toBe(false)
  // A second chat at the same moment.
  expect(sayTyping(2, 1100)).toBe(true)
  expect(sayTyping(1, 4000)).toBe(true)
  // A message sent: the next one, begun at once.
  typingSent(1)
  expect(sayTyping(1, 4100)).toBe(true)
  expect(sayTyping(2, 4099)).toBe(false)
})
