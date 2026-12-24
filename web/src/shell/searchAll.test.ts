// The search page's address.
import { expect, it } from 'vitest'
import { groupHref } from './searchAll'

it('writes the search page address with its choices', () => {
  expect(groupHref('a b&c')).toBe('/search?q=a%20b%26c')
  expect(groupHref('x', 'mail')).toBe('/search?q=x&group=mail')
  expect(groupHref('x', 'mail', 'week')).toBe('/search?q=x&group=mail&when=week')
})
