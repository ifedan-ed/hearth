import { describe, expect, it } from 'vitest'
import { chatOf, fromOf } from './from'

describe('from', () => {
  it('takes only an address of this site', () => {
    expect(fromOf('?from=%2Ftalk%2Fr%2F12')).toBe('/talk/r/12')
    expect(fromOf('?view=1&from=/files/all/Talk')).toBe('/files/all/Talk')
    expect(fromOf('')).toBeNull()
    expect(fromOf('?from=https%3A%2F%2Fevil.test')).toBeNull()
    expect(fromOf('?from=%2F%2Fevil.test')).toBeNull()
    expect(fromOf('?from=%2F%5Cevil.test')).toBeNull()
    expect(fromOf('?from=javascript%3Aalert(1)')).toBeNull()
  })
  it('reads what the Office opener writes', () => {
    expect(fromOf(`?${new URLSearchParams({ from: '/talk/r/3' })}`)).toBe('/talk/r/3')
  })
  it('knows a chat', () => {
    expect(chatOf('/talk/r/42')).toBe(42)
    expect(chatOf('/talk/r/42?thread=3')).toBe(42)
    expect(chatOf('/talk')).toBeNull()
    expect(chatOf(null)).toBeNull()
  })
})
