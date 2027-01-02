// The end of an end-to-end link under an organisation's limit of days.
import { expect, test } from 'vitest'
import { endOf } from './LinksDialog'

test('the last day allowed ends within the limit, any other at its own end', () => {
  const made = Date.parse('2027-01-02T10:00:00Z')
  expect(endOf('2027-01-03', made, 1)).toBe('2027-01-03T09:59:00.000Z')
  expect(endOf('2027-01-04', made, 7)).toBe('2027-01-04T23:59:59Z')
  expect(endOf('2027-01-09', made, 7)).toBe('2027-01-09T09:59:00.000Z')
  expect(endOf('2027-01-09', made)).toBe('2027-01-09T23:59:59Z')
  expect(endOf('', made, 7)).toBeUndefined()
})
