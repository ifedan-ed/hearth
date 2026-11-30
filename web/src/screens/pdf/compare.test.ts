import { describe, expect, it } from 'vitest'
import { boxesOn, byPage, clip, common, lookRegions, MOSTLY_DIFFERENT, pagesOf, type Change, type Result } from './compare'

const change = (page: number, text: string, kind: Change['kind'] = 'replaced'): Change => ({
  kind, old: { page, rects: [], text: kind === 'inserted' ? '' : 'was' }, new: { page: kind === 'deleted' ? 0 : page, rects: [], text },
})

describe('compare', () => {
  it('a paper against a textbook is mostly different', () => {
    // The engine's figures for a 13,442-word paper against a 1,268-word one.
    const r: Result = { changes: [change(1, 'word '.repeat(1200))], identical: false, inserted: 0, deleted: 0, replaced: 1, new_words: 1268, old_words: 13442 }
    expect(common(r)!).toBeLessThan(MOSTLY_DIFFERENT)
  })
  it('a revision with a few words changed is mostly the same', () => {
    const r: Result = { changes: [change(2, 'two words'), change(5, 'one')], identical: false, inserted: 0, deleted: 0, replaced: 2, new_words: 900, old_words: 901 }
    expect(common(r)!).toBeGreaterThan(0.99)
  })
  it('without word counts there is no share', () => {
    expect(common({ changes: [], identical: false, inserted: 0, deleted: 0, replaced: 0 })).toBeNull()
    // A scan (no text layer) against its recognised copy: no share of
    // words to speak of, so not "mostly different".
    const scan = { changes: [{ kind: 'inserted' as const, old: { page: 1, rects: [], text: '' }, new: { page: 1, rects: [], text: 'Lease agreement between' } }],
      identical: false, inserted: 1, deleted: 0, replaced: 0, old_words: 0, new_words: 3 }
    expect(common(scan)).toBeNull()
  })
  it('changes are grouped by page in order, a removal on the older page', () => {
    const g = byPage([change(3, 'c'), change(1, 'a'), change(3, 'd'), { ...change(2, '', 'deleted'), old: { page: 2, rects: [], text: 'gone' } }])
    expect(g.map((x) => x.page)).toEqual([1, 2, 3])
    expect(g[2].items.map((x) => x.i)).toEqual([0, 2])
  })
  it('a region covering most of the page is not outlined', () => {
    const r: Result = { changes: [], identical: false, inserted: 0, deleted: 0, replaced: 0, visual: [{ page: 1, rect: [48, 66, 584, 802] }, { page: 1, rect: [48, 66, 288, 138] }, { page: 2, rect: [0, 0, 10, 10] }] }
    expect(lookRegions(r, 1, [612, 842])).toEqual([[48, 66, 288, 138]])
  })
  it('long texts are shortened for the list', () => {
    expect(clip('x'.repeat(400)).length).toBe(160)
    expect(clip('short')).toBe('short')
  })
  it('counts every change, also those past the listed limit', () => {
    // Two unrelated documents: 2,000 changes listed of many more.
    const r: Result = { changes: [change(1, 'a b')], identical: false, inserted: 0, deleted: 0, replaced: 1, new_words: 10000, old_words: 9000, changed_new_words: 9800 }
    expect(common(r)!).toBeLessThan(0.05)
  })
  it('a change across a page break is on each of its pages, each box on its own', () => {
    const c: Change = { kind: 'replaced', old: { page: 3, rects: [], text: 'x' }, new: { page: 3, last_page: 5, rects: [[1, 1, 2, 2], [3, 3, 4, 4], [5, 5, 6, 6]], rect_pages: [3, 4, 5], text: 'y' } }
    expect(pagesOf(c)).toEqual([3, 4, 5])
    expect(boxesOn(c.new, 4)).toEqual([[3, 3, 4, 4]])
    expect(byPage([c]).map((g) => g.page)).toEqual([3, 4, 5])
    // Without a page per box, boxes of a change across pages are not drawn at all.
    expect(boxesOn({ page: 3, last_page: 5, rects: [[1, 1, 2, 2]], text: 'y' }, 3)).toEqual([])
    expect(boxesOn({ page: 3, rects: [[1, 1, 2, 2]], text: 'y' }, 3)).toEqual([[1, 1, 2, 2]])
  })
})
