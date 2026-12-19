import { describe, expect, it } from 'vitest'
import { toLocal } from './columns'

describe('table date and time inputs', () => {
  it('uses the device clock in both the record editor and grid', () => {
    const instant = new Date(2027, 0, 4, 8, 3, 42)
    expect(toLocal(instant.toISOString())).toBe('2027-01-04T08:03')
  })

  it('shows an empty input for a missing or invalid date', () => {
    for (const value of [undefined, null, '', 'pending', 12]) expect(toLocal(value)).toBe('')
  })
})
