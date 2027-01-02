import { describe, expect, it, vi } from 'vitest'
import { layout } from '../photos/timeline/layout'
import type { Items } from './api'
import { FLAG, Found, ImmichLibrary } from './library'

const items = (from: number, n: number, ratio = 1.5): Items => ({
  ids: Array.from({ length: n }, (_, j) => `p${from + j}`), ratios: Array(n).fill(ratio), hashes: Array(n).fill('h'), taken: Array(n).fill(0),
  flags: Array.from({ length: n }, (_, j) => (j === 1 ? FLAG.others | FLAG.stack : 0)), duration: Array(n).fill(0), stack: Array(n).fill(0),
})
const months = [{ bucket: '2026-11-01', count: 5 }, { bucket: '2026-10-01', count: 200 }, { bucket: '2026-08-01', count: 300 }]
const opts = { width: 1000, target: 220, gap: 4, heading: 48, padding: 4 }

describe('ImmichLibrary', () => {
  it('has every photo in its place before its month is here, and asks for a month once', async () => {
    const get = vi.fn(async () => items(5, 200))
    const lib = new ImmichLibrary(months, get, () => {}, [items(0, 5)])
    expect(lib.count).toBe(505)
    expect(lib.at(4)?.id).toBe('p4')
    expect(lib.at(5)).toBeUndefined()
    const rev = lib.rev
    await Promise.all([lib.load(5), lib.load(100), lib.load(204)])
    expect(get.mock.calls).toEqual([['2026-10-01']])
    expect(lib.at(204)?.id).toBe('p204')
    expect(lib.rev).toBeGreaterThan(rev)
  })

  it("marks someone else's photos and leaves a stack's bit out of the timeline's marks", () => {
    const lib = new ImmichLibrary(months, async () => items(5, 200), () => {}, [items(0, 5)])
    expect(lib.at(0)).toMatchObject({ mine: true, flags: 0 })
    expect(lib.at(1)).toMatchObject({ mine: false, flags: 0 })
  })

  it('keeps what is on screen where it is when a month above gets its shapes', async () => {
    const lib = new ImmichLibrary(months, async () => items(5, 200, 0.6), () => {}, [items(0, 5)])
    const before = layout(lib.spine.counts, lib.shapes, opts)
    // The screen starts 10 px into photo 300's row.
    const row = before.y[300]
    await lib.load(5)
    const after = layout(lib.spine.counts, lib.shapes, opts)
    expect(after.y[300]).not.toBe(row)
    const top = lib.keep(before, after, row + 10, 800, new Set())
    expect(Math.abs(top - (after.y[before.rowStart[before.rowTop.findIndex((t) => t === row)]] + 10))).toBeLessThan(1)
    expect(lib.keep(before, after, 0, 800, new Set())).toBe(0)
  })

  it('holds a photo already drawn, not the grey end of the month above it', async () => {
    const lib = new ImmichLibrary(months, async (b) => (b === '2026-10-01' ? items(5, 200, 0.6) : items(205, 300)), () => {}, [items(0, 5)])
    await lib.load(205)
    const before = layout(lib.spine.counts, lib.shapes, opts)
    // Two rows of October, still grey, over August's first photos.
    const top = before.y[205] - 500
    await lib.load(5)
    const after = layout(lib.spine.counts, lib.shapes, opts)
    const now = lib.keep(before, after, top, 800, new Set([205, 206, 207]))
    expect(after.y[205] - now).toBeCloseTo(500, 1)
    // Drawn, but below the screen: the first place on screen holds.
    expect(lib.keep(before, after, top, 300, new Set([205]))).toBe(lib.keep(before, after, top, 300, new Set()))
  })

  it('takes a month Immich changed meanwhile as it is now, and shifts what follows', async () => {
    let now: ImmichLibrary | undefined
    const lib = new ImmichLibrary(months, async () => items(5, 198), (l) => { now = l }, [items(0, 5)])
    await lib.load(5)
    expect(now?.count).toBe(503)
    expect(now?.at(202)?.id).toBe('p202')
    expect(now?.at(0)?.id).toBe('p0')
    // Photos picked in such a month are never left out without a word.
    const other = new ImmichLibrary(months, async () => items(5, 198), () => {}, [items(0, 5)])
    await expect(other.picsOf([0, 6])).rejects.toThrow('Select them again')
  })

  it('leaves out photos moved to the trash, and a month left empty', async () => {
    const lib = new ImmichLibrary(months, async () => items(5, 200), () => {}, [items(0, 5)])
    await lib.load(5)
    const less = lib.without(new Set(['p0', 'p1', 'p2', 'p3', 'p4', 'p5']))
    expect(less.months.map((m) => m.count)).toEqual([199, 300])
    expect((await less.picsOf([1, 0])).map((p) => p.id)).toEqual(['p6', 'p7'])
  })

  it('lets go of months beyond its bound, not of their shapes', async () => {
    const many = Array.from({ length: 5 }, (_, k) => ({ bucket: `20${20 - k}-01-01`, count: 10_000 }))
    const get = vi.fn(async (b: string) => items(Number(b.slice(2, 4)) * 100_000, 10_000, 2))
    const lib = new ImmichLibrary(many, get, () => {})
    for (let k = 0; k < 5; k++) await lib.load(k * 10_000)
    expect(lib.window(0)).toBeUndefined()
    expect(lib.window(49_999)).toBeDefined()
    expect(lib.shapes[0]).toBe(lib.shapes[49_999])
  })
})

describe('Found', () => {
  it('stands one place for the next page and never shows a photo twice', async () => {
    const more = vi.fn()
    const lib = new Found(async () => ({ items: items(4, 5), next: 0 }), { items: items(0, 5), next: 2 }, more)
    expect([lib.count, lib.known]).toEqual([6, 5])
    await lib.load()
    expect(more).toHaveBeenCalledOnce()
    expect([lib.count, lib.known]).toEqual([9, 9])
    expect(lib.shapes.length).toBe(9)
    const less = lib.without(new Set(['p0']))
    expect(less.at(0)?.id).toBe('p1')
    expect(less.count).toBe(8)
  })
})
