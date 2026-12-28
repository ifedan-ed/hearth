import { describe, expect, it } from 'vitest'
import { linkTo, placeIn } from './place'

describe('a place in a document', () => {
  it('is read back from the address made of it', () => {
    for (const place of [
      { type: 'comment', data: '{5E8A1F00-1B2C-4D3E-9F00-ABCDEF012345}' },
      { type: 'bookmark', data: 'Part_2 & more' },
      { type: 'internallink', data: "'My sheet'!A1:B2" },
    ] as const) {
      const url = new URL(linkTo(7, place))
      expect(url.pathname).toBe('/office/7')
      expect(placeIn(url.search)).toEqual(place)
    }
  })

  it('is none in an ordinary address', () => {
    expect(placeIn('')).toBeUndefined()
    expect(placeIn('?view=1&comment=')).toBeUndefined()
  })
})
