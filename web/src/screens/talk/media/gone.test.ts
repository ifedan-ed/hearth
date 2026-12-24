import { expect, it } from 'vitest'
import { gone } from './gone'

it('names the chats whose history went', () => {
  const before = [{ id: 1 }, { id: 2 }, { id: 3, cleared: 5 }, { id: 4, cleared: 5 }]
  expect(gone(before, [{ id: 1 }, { id: 3, cleared: 5 }, { id: 4, cleared: 9 }, { id: 7 }])).toEqual([2, 4])
  expect(gone(before, before)).toEqual([])
  expect(gone([], [{ id: 1, cleared: 3 }])).toEqual([])
})
