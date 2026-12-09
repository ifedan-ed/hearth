import { describe, expect, it } from 'vitest'
import { allOpen, current, filter, firstOpen, flatten, fold, hasKids, step, visible, withPath, type Folded, type Item } from './model'

// A three-level outline: n parts, each with chapters, each with sections.
function book(parts: number, chapters: number, sections: number): Item[] {
  return Array.from({ length: parts }, (_, p) => ({
    title: `Part ${p + 1}`,
    children: Array.from({ length: chapters }, (_, c) => ({
      title: `Chapter ${p + 1}.${c + 1}`,
      children: Array.from({ length: sections }, (_, s) => ({ title: `Section ${p + 1}.${c + 1}.${s + 1}` })),
    })),
  }))
}

describe('outline tree model', () => {
  const small: Item[] = [
    { title: 'Preface' },
    { title: 'Anatomy', children: [{ title: 'The heart', children: [{ title: 'Valves' }, { title: 'Chambers' }] }, { title: 'The lungs' }] },
    { title: 'Index' },
  ]

  it('flattens in reading order with depth, parent, subtree end and place among siblings', () => {
    const f = flatten(small)
    expect(f.titles).toEqual(['Preface', 'Anatomy', 'The heart', 'Valves', 'Chambers', 'The lungs', 'Index'])
    expect([...f.depth]).toEqual([0, 0, 1, 2, 2, 1, 0])
    expect([...f.parent]).toEqual([-1, -1, 1, 2, 2, 1, -1])
    expect([...f.end]).toEqual([1, 6, 5, 4, 5, 6, 7])
    expect([...f.pos]).toEqual([1, 2, 1, 1, 2, 2, 3])
    expect([...f.size]).toEqual([3, 3, 2, 2, 2, 2, 3])
    expect(hasKids(f, 1)).toBe(true)
    expect(hasKids(f, 3)).toBe(false)
  })

  it('opens with the top level expanded and deeper levels folded', () => {
    const f = flatten(small)
    expect(visible(f, firstOpen(f)).map((i) => f.titles[i])).toEqual(['Preface', 'Anatomy', 'The heart', 'The lungs', 'Index'])
    expect(visible(f, new Set()).map((i) => f.titles[i])).toEqual(['Preface', 'Anatomy', 'Index'])
    expect(visible(f, allOpen(f))).toHaveLength(7)
  })

  it('expands the path to an entry', () => {
    const f = flatten(small)
    const open = withPath(f, new Set(), 3)
    expect([...open].sort()).toEqual([1, 2])
    // Already shown: the same set back, so nothing redraws.
    expect(withPath(f, open, 3)).toBe(open)
  })

  it('folds case and accents, and maps the match back to the title', () => {
    const t = fold('  Éléments   de Géométrie ')
    expect(t.text).toBe('elements de geometrie')
    const cache: (Folded | undefined)[] = []
    const f = flatten([{ title: 'Éléments de Géométrie' }, { title: 'Algebra' }, { title: 'GEOMETRIE appliquée', children: [{ title: 'Straße' }] }])
    const h = filter(f, 'géomé', cache)
    expect(h.count).toBe(2)
    expect(h.rows).toEqual([0, 2])
    const [[a, b]] = h.marks.get(0)!
    expect(f.titles[0].slice(a, b)).toBe('Géomé')
    const [[c, d]] = h.marks.get(2)!
    expect(f.titles[2].slice(c, d)).toBe('GEOME')
    // Precomposed and decomposed accents are the same letter.
    expect(filter(f, 'appliquée', cache).count).toBe(1)
    // A letter that folds to two (ß stays ß in lower case; İ to i).
    expect(filter(f, 'STRASSE', cache).count).toBe(0)
    expect(filter(f, 'straße', cache).rows).toEqual([2, 3])
  })

  it('keeps the path to every match, in reading order, and marks every occurrence', () => {
    const f = flatten(small)
    const h = filter(f, 'a', [])
    expect(h.rows.map((i) => f.titles[i])).toEqual(['Preface', 'Anatomy', 'The heart', 'Valves', 'Chambers'])
    const v = filter(f, 'valves', [])
    expect(v.rows.map((i) => f.titles[i])).toEqual(['Anatomy', 'The heart', 'Valves'])
    expect(v.count).toBe(1)
    expect(filter(f, 'an', []).marks.get(1)).toEqual([[0, 2]])
    expect(filter(f, 'e', []).marks.get(2)).toEqual([[2, 3], [5, 6]])
    expect(filter(f, 'zzz', []).rows).toEqual([])
    // Spaces in the query are folded like the titles'.
    expect(filter(f, '  the   HEART ', []).count).toBe(1)
  })

  it('finds the entry one is reading', () => {
    // Pages of: Preface 1, Anatomy 3, The heart 3, Valves 4, Chambers 6, The lungs 9, Index null.
    const pages = [1, 3, 3, 4, 6, 9, null]
    expect(current(pages, 1)).toBe(0)
    expect(current(pages, 2)).toBe(0)
    // Two entries at page 3: the more particular, the later one.
    expect(current(pages, 3)).toBe(2)
    expect(current(pages, 5)).toBe(3)
    expect(current(pages, 100)).toBe(5)
    expect(current([5, 6], 2)).toBe(-1)
    expect(current(pages, null)).toBe(-1)
  })

  it('moves with the keys as the ARIA tree pattern', () => {
    const f = flatten(small)
    let open = firstOpen(f) as ReadonlySet<number>
    let rows = visible(f, open)
    // Down from nothing selects the first row; Down, Up, End, Home.
    expect(step(f, rows, open, -1, 'ArrowDown', true)!.active).toBe(0)
    expect(step(f, rows, open, 0, 'ArrowDown', true)!.active).toBe(1)
    expect(step(f, rows, open, 1, 'ArrowUp', true)!.active).toBe(0)
    expect(step(f, rows, open, 0, 'End', true)!.active).toBe(6)
    expect(step(f, rows, open, 6, 'Home', true)!.active).toBe(0)
    // Right on a folded entry expands it; again goes to its first child.
    let s = step(f, rows, open, 2, 'ArrowRight', true)!
    expect(s.open.has(2)).toBe(true)
    open = s.open
    rows = visible(f, open)
    expect(step(f, rows, open, 2, 'ArrowRight', true)!.active).toBe(3)
    // Left on a child goes to its parent; on an expanded entry folds it.
    expect(step(f, rows, open, 3, 'ArrowLeft', true)!.active).toBe(2)
    s = step(f, rows, open, 2, 'ArrowLeft', true)!
    expect(s.open.has(2)).toBe(false)
    // Right on a leaf does nothing; other keys are not the tree's.
    expect(step(f, rows, open, 0, 'ArrowRight', true)).toEqual({ active: 0, open })
    expect(step(f, rows, open, 0, 'a', true)).toBeNull()
    // While filtering nothing folds: Left goes to the parent.
    expect(step(f, rows, open, 2, 'ArrowLeft', false)!.active).toBe(1)
  })

  it('handles thousands of entries quickly', () => {
    // 10 parts x 20 chapters x 50 sections: 10,210 entries.
    const items = book(10, 20, 50)
    let t = performance.now()
    const f = flatten(items)
    expect(f.items).toHaveLength(10 + 200 + 10_000)
    expect(visible(f, firstOpen(f))).toHaveLength(210)
    const cache: (Folded | undefined)[] = []
    // The first filter folds every title; later ones reuse them.
    expect(filter(f, 'section 7.13.4', cache).count).toBe(11)
    const first = performance.now() - t
    t = performance.now()
    for (let k = 0; k < 20; k++) filter(f, `section ${k % 10}.1`, cache)
    const each = (performance.now() - t) / 20
    // Generous ceilings for a slow test machine: a keystroke's filter of
    // 10,000 titles stays well inside a frame.
    expect(first).toBeLessThan(1000)
    expect(each).toBeLessThan(30)
  })

  it('flattens an outline nested far deeper than the stack would allow', () => {
    let deep: Item = { title: 'leaf' }
    for (let i = 0; i < 20_000; i++) deep = { title: `level ${i}`, children: [deep] }
    const f = flatten([deep])
    expect(f.items).toHaveLength(20_001)
    expect(f.depth[20_000]).toBe(20_000)
    expect(f.end[0]).toBe(20_001)
  })
})
