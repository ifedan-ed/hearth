import { describe, expect, it } from 'vitest'
import { gbOf, mbOf, same, splitAddresses } from './parts'

describe('mail administration parts', () => {
  it('turns quotas between MB and the GB a field shows', () => {
    expect(gbOf(0)).toBe('')
    expect(gbOf(1024)).toBe('1')
    expect(gbOf(1536)).toBe('1.5')
    expect(mbOf('')).toBe(0)
    expect(mbOf('2')).toBe(2048)
    expect(mbOf('-1')).toBe(0)
    expect(mbOf('nonsense')).toBe(0)
  })
  it('splits pasted addresses on commas, semicolons and spaces', () => {
    expect(splitAddresses(' Ann@Example.org, bo@example.org;cy@example.net\nd@x.org ')).toEqual(['ann@example.org', 'bo@example.org', 'cy@example.net', 'd@x.org'])
    expect(splitAddresses('  ')).toEqual([])
  })
  it('compares lists in order', () => {
    expect(same(['a', 'b'], ['a', 'b'])).toBe(true)
    expect(same(['a', 'b'], ['b', 'a'])).toBe(false)
    expect(same([], ['a'])).toBe(false)
  })
})
