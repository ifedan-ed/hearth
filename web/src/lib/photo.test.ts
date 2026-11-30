import { describe, expect, it } from 'vitest'
import { arrived, onLoad } from './photo'

describe('background photo', () => {
  it('counts a picture as arrived only when it is complete and not broken', () => {
    expect(arrived(null)).toBe(false)
    expect(arrived({ complete: false, naturalWidth: 0 })).toBe(false)
    expect(arrived({ complete: true, naturalWidth: 0 })).toBe(false)
    expect(arrived({ complete: true, naturalWidth: 1920 })).toBe(true)
  })
  it('fades in only a picture that came after the page', () => {
    expect(onLoad('loading')).toBe('loaded')
    expect(onLoad('cached')).toBe('cached')
    expect(onLoad('loaded')).toBe('loaded')
  })
})
