import { describe, expect, it } from 'vitest'
import { fuse } from './merge'

describe('one ranking for words and meaning', () => {
  it('a mail found by the subject, the text and the meaning comes first', () => {
    const ranked = fuse([
      { ids: ['new-mention', 'old-subject', 'other'], source: 'text' },
      { ids: ['old-subject'], source: 'text' },
      { ids: ['meaning-only', 'old-subject'], source: 'meaning' },
    ])
    expect(ranked.map((r) => r.id)).toEqual(['old-subject', 'new-mention', 'meaning-only', 'other'])
    expect(ranked[0].via).toEqual({ text: true, meaning: true })
    expect(ranked.find((r) => r.id === 'meaning-only')!.via).toEqual({ text: false, meaning: true })
  })
  it('a weight lets one list lead', () => {
    const ranked = fuse([{ ids: ['m1', 'm2'], source: 'meaning', weight: 2 }, { ids: ['t1', 'm2'], source: 'text' }])
    expect(ranked.map((r) => r.id)).toEqual(['m2', 'm1', 't1'])
  })
  it('duplicates within a list count once, at their best rank', () => {
    expect(fuse([{ ids: ['a', 'b', 'a'], source: 'text' }]).map((r) => r.score)).toEqual([1 / 61, 1 / 62])
  })
})

import { subjectWords } from './words'

describe('subject words for similar messages', () => {
  it('drops reply prefixes, short and common words, numbers', () => {
    expect(subjectWords('Re: Fwd: Your flight to Lagos on 14 December 2026')).toEqual(['flight', 'lagos', 'december'])
    expect(subjectWords('AW: Angebot für die Küche')).toEqual(['angebot', 'küche'])
    expect(subjectWords('Hi')).toEqual([])
  })
})
