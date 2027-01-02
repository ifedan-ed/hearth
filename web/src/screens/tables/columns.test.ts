import { describe, expect, it } from 'vitest'
import { resorted, toLocal } from './columns'
import { filled, type Column } from './tapi'

describe('table date and time inputs', () => {
  it('uses the device clock in both the record editor and grid', () => {
    const instant = new Date(2027, 0, 4, 8, 3, 42)
    expect(toLocal(instant.toISOString())).toBe('2027-01-04T08:03')
  })

  it('shows an empty input for a missing or invalid date', () => {
    for (const value of [undefined, null, '', 'pending', 12]) expect(toLocal(value)).toBe('')
  })
})

describe('views and filters', () => {
  it('keeps the sorts the view dialog does not show', () => {
    const was = [{ column: 'area' }, { column: 'due', desc: true }, { column: 'title' }]
    expect(resorted(was, 'area', true)).toEqual([{ column: 'area', desc: true }, { column: 'due', desc: true }, { column: 'title' }])
    expect(resorted(was, 'title', false)).toEqual([{ column: 'title', desc: false }, { column: 'due', desc: true }])
    expect(resorted(was, '', false)).toEqual([])
  })

  it('filters a Yes/No column for the Yes it shows before it is touched', () => {
    const columns = [{ key: 'paid', kind: 'boolean' }, { key: 'amount', kind: 'number' }] as Column[]
    const filters = [{ column: 'paid', op: 'eq' as const, value: '' }, { column: 'paid', op: 'eq' as const, value: 'false' },
      { column: 'paid', op: 'empty' as const }, { column: 'amount', op: 'eq' as const, value: '' }]
    expect(filled({ match: 'all', filters }, columns).filters.map((f) => f.value)).toEqual(['true', 'false', undefined, ''])
  })
})
