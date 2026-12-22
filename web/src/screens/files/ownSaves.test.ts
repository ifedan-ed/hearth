// A row's version after this tab's own saves (screens/files/ownSaves.ts, savedOwn.ts).
import { expect, test } from 'vitest'
import type { Item } from './fapi'
import { fresher } from './ownSaves'
import { savedOwn } from './savedOwn'

const row = (id: number, etag: string, size = 1) => ({ id, etag, size, path: '/a.txt', name: 'a.txt' }) as Item

test('a row follows the saves this tab made, and only those', () => {
  expect(fresher(row(1, 'e1'))).toEqual(row(1, 'e1'))
  savedOwn(1, ['e1'], 'e2', 5)
  savedOwn(1, ['e2', 'e2'], 'e3', 7)
  expect(fresher(row(1, 'e1'))).toMatchObject({ etag: 'e3', size: 7 })
  expect(fresher(row(1, 'e2'))).toMatchObject({ etag: 'e3', size: 7 })
  // A version this tab did not replace (a change made elsewhere) stays.
  expect(fresher(row(1, 'x9'))).toMatchObject({ etag: 'x9', size: 1 })
  // Another file with the same tag is not this one.
  expect(fresher(row(2, 'e1'))).toMatchObject({ etag: 'e1' })
})
