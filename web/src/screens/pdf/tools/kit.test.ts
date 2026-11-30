// Page choices as the PDF tools read them (kit.tsx).
import { describe, expect, it } from 'vitest'
import { pagesOf, parsePages } from './kit'

describe('parsePages', () => {
  it('reads runs and single pages, in order, each once', () => {
    expect(parsePages('3-5, 1, 4', 9)).toEqual([1, 3, 4, 5])
    expect(parsePages(' 2 - 3 ', 3)).toEqual([2, 3])
  })
  it('refuses pages the document does not have, backwards runs and words', () => {
    expect(parsePages('0', 5)).toBeNull()
    expect(parsePages('4-9', 5)).toBeNull()
    expect(parsePages('3-2', 5)).toBeNull()
    expect(parsePages('one', 5)).toBeNull()
    expect(parsePages('', 5)).toBeNull()
  })
})

describe('pagesOf', () => {
  it('is undefined for all pages, the rest for all but the first', () => {
    expect(pagesOf({ which: 'all', text: '' }, 4)).toBeUndefined()
    expect(pagesOf({ which: 'notFirst', text: '' }, 4)).toEqual([2, 3, 4])
    expect(pagesOf({ which: 'notFirst', text: '' }, 1)).toBeNull()
    expect(pagesOf({ which: 'some', text: '2,4' }, 4)).toEqual([2, 4])
  })
})
