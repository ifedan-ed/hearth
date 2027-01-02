import { describe, expect, it } from 'vitest'
import { add, all, many, arraySource, clear, empty, enter, extend, ordered, prune, rangeSource, selecting, toggle } from './model'

const keys = <K,>(s: { keys: ReadonlySet<K> }) => [...s.keys].sort()

describe('selection model', () => {
  const rows = Array.from({ length: 5000 }, (_, i) => ({ id: `f${i}` }))
  const src = arraySource(rows, (r) => r.id)

  it('toggles one key and anchors there', () => {
    let s = toggle(empty<string>(), 'f3')
    expect(keys(s)).toEqual(['f3'])
    expect(s.anchor).toBe('f3')
    s = toggle(s, 'f3')
    expect(s.keys.size).toBe(0)
    expect(selecting(s)).toBe(false)
  })

  it('extends a range over rows that are not drawn', () => {
    // A virtualised list draws perhaps 40 rows; the range is worked out
    // from the source alone.
    let s = toggle(empty<string>(), 'f10')
    s = extend(s, src, 4010)
    expect(s.keys.size).toBe(4001)
    expect(s.keys.has('f2000')).toBe(true)
    expect(s.anchor).toBe('f10')
  })

  it('extends upwards, and a second range from the same anchor replaces the first', () => {
    let s = toggle(empty<string>(), 'f100')
    s = extend(s, src, 90)
    expect(s.keys.size).toBe(11)
    s = extend(s, src, 95)
    expect(keys(s)).toEqual(['f100', 'f95', 'f96', 'f97', 'f98', 'f99'])
  })

  it('keeps what was chosen before the anchor when extending', () => {
    let s = toggle(empty<string>(), 'f1')
    s = toggle(s, 'f20')
    s = extend(s, src, 22)
    expect(keys(s)).toEqual(['f1', 'f20', 'f21', 'f22'])
  })

  it('extend with no anchor selects just the row', () => {
    const s = extend(empty<string>(), src, 7)
    expect(keys(s)).toEqual(['f7'])
    expect(s.anchor).toBe('f7')
  })

  it('add never unselects (a long press on a selected row)', () => {
    const s = add(add(empty<string>(), 'f1'), 'f1')
    expect(keys(s)).toEqual(['f1'])
  })

  it('selects all, including rows never drawn, and clears', () => {
    const s = all(empty<string>(), src)
    expect(s.keys.size).toBe(5000)
    expect(clear<string>().keys.size).toBe(0)
  })

  it('select all over index keys (the Photos timeline)', () => {
    const s = all(empty<number>(), rangeSource(100000))
    expect(s.keys.size).toBe(100000)
    expect(ordered(s, rangeSource(100000)).slice(0, 3)).toEqual([0, 1, 2])
  })

  it('enters selection mode with nothing selected', () => {
    const s = enter(empty<string>())
    expect(s.keys.size).toBe(0)
    expect(selecting(s)).toBe(true)
    // Unselecting the last row leaves the mode on when entered on purpose.
    expect(selecting(toggle(toggle(s, 'f1'), 'f1'))).toBe(true)
  })

  it('drops nothing while some rows have not been fetched', () => {
    const s = toggle(toggle(empty<string>(), 'f1'), 'f4000')
    const some = arraySource(rows.slice(0, 200), (r) => r.id)
    expect(prune(s, { ...some, partial: true })).toBe(s)
    expect(keys(prune(s, some))).toEqual(['f1'])
  })

  it('drops keys that left the list, and the anchor with them', () => {
    let s = toggle(empty<string>(), 'f1')
    s = toggle(s, 'f2')
    const after = arraySource(rows.filter((r) => r.id !== 'f2'), (r) => r.id)
    const p = prune(s, after)
    expect(keys(p)).toEqual(['f1'])
    expect(p.anchor).toBeNull()
    // A range after the anchor went selects the row alone.
    expect(keys(extend(p, after, 5))).toEqual(['f1', 'f6'])
  })

  it('prune returns the same state when nothing left', () => {
    const s = toggle(empty<string>(), 'f1')
    expect(prune(s, src)).toBe(s)
  })

  it('lists the selected keys in the list order', () => {
    let s = toggle(empty<string>(), 'f9')
    s = toggle(s, 'f2')
    s = toggle(s, 'f5')
    expect(ordered(s, src)).toEqual(['f2', 'f5', 'f9'])
  })

  it('skips rows whose key is not known yet (a page not loaded)', () => {
    const partial = { count: 10, keyAt: (i: number) => (i < 5 ? `k${i}` : undefined), indexOf: (k: string) => Number(k.slice(1)) }
    expect(all(empty<string>(), partial).keys.size).toBe(5)
    expect(extend(toggle(empty<string>(), 'k0'), partial, 9).keys.size).toBe(5)
  })

  it('selects and unselects a group (a day)', () => {
    let s = many(toggle(empty<string>(), 'f1'), ['f2', 'f3'], true)
    expect(keys(s)).toEqual(['f1', 'f2', 'f3'])
    s = many(s, ['f1', 'f2'], false)
    expect(keys(s)).toEqual(['f3'])
  })
})
