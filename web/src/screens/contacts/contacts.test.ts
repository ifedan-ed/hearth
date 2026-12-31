import { expect, it } from 'vitest'
import { matches, type Summary } from './capi'

const ada: Summary = { book: 1, uri: 'ada.vcf', etag: 'e', fn: 'Ada Lovelace', sortKey: 'ada', email: 'ada@example.org', groups: [], hasPhoto: false,
  also: 'Countess ada@analytical.example' }

it('finds a contact by any of its addresses', () => {
  expect(matches(ada, 'analytical')).toBe(true)
  expect(matches(ada, 'lovelace countess')).toBe(true)
  expect(matches(ada, 'babbage')).toBe(false)
})
