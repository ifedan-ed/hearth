import { describe, expect, it } from 'vitest'
import { chosen, type Choice } from './pages'

const some = (text: string, side: Choice['side'] = 'both'): Choice => ({ which: 'some', text, side })

describe('chosen', () => {
  it('is every page, or the odd or even ones', () => {
    expect(chosen({ which: 'all', text: '', side: 'both' }, 2, 4)).toEqual([1, 2, 3, 4])
    expect(chosen({ which: 'all', text: '', side: 'odd' }, 2, 5)).toEqual([1, 3, 5])
    expect(chosen({ which: 'all', text: '', side: 'even' }, 2, 5)).toEqual([2, 4])
  })
  it('is the page in view, whatever the side', () => {
    expect(chosen({ which: 'current', text: '9-1', side: 'odd' }, 4, 6)).toEqual([4])
  })
  it('reads runs and single pages, in order, each once', () => {
    expect(chosen(some('1-3, 5, 8-10'), 1, 12)).toEqual([1, 2, 3, 5, 8, 9, 10])
    expect(chosen(some('5,1-3,2'), 1, 12)).toEqual([1, 2, 3, 5])
    expect(chosen(some('1-3, 5, 8-10', 'even'), 1, 12)).toEqual([2, 8, 10])
  })
  it('refuses what is not pages of the document', () => {
    for (const bad of ['', ',', '0', '13', '10-13', '3-1', '1-', '-3', 'two', '1.5', '1 2']) expect(chosen(some(bad), 1, 12), bad).toBeNull()
  })
  it('is empty when no page is left', () => {
    expect(chosen({ which: 'all', text: '', side: 'even' }, 1, 1)).toEqual([])
    expect(chosen(some('3', 'even'), 1, 12)).toEqual([])
  })
})
