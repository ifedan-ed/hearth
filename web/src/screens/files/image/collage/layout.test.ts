// The collage's arithmetic: every arrangement fills its sheet, and a
// picture always covers its cell however it is moved and zoomed.
import { describe, expect, it } from 'vitest'
import { cells, layoutsFor, MIDDLE, MOST, pan, placed, SHAPES, swapped, zoomed, type Size, type View } from './layout'

describe('cells', () => {
  const sheet = { w: 1000, h: 800 }
  it('gives every number of pictures its cells, apart by the gap and inside the sheet', () => {
    for (let n = 2; n <= MOST; n++) {
      expect(layoutsFor(n).length).toBeGreaterThan(1)
      for (const l of layoutsFor(n)) {
        const got = cells(l, sheet, 10)
        expect(got.length, `${n} ${JSON.stringify(l)}`).toBe(n)
        const area = got.reduce((a, c) => a + (c.w + 10) * (c.h + 10), 0)
        expect(area, `${n} ${JSON.stringify(l)}`).toBeCloseTo(990 * 790, 3)
        for (const c of got) {
          expect(Math.min(c.x, c.y)).toBeGreaterThanOrEqual(10)
          expect(c.x + c.w).toBeLessThanOrEqual(990.001)
          expect(c.y + c.h).toBeLessThanOrEqual(790.001)
        }
      }
    }
  })
  it('makes the large cell twice the others', () => {
    const [big, a, b] = cells(layoutsFor(3)[0], { w: 900, h: 600 }, 0)
    expect([big.w, a.w, b.h]).toEqual([600, 300, 300])
  })
})

describe('a picture in its cell', () => {
  const cell = { w: 100, h: 100 }
  const wide = { w: 400, h: 200 }
  const covers = (pic: Size, v: View) => {
    const p = placed(pic, cell, v)
    expect(p.x).toBeLessThanOrEqual(0.001)
    expect(p.y).toBeLessThanOrEqual(0.001)
    expect(p.x + p.w).toBeGreaterThanOrEqual(99.999)
    expect(p.y + p.h).toBeGreaterThanOrEqual(99.999)
  }
  it('covers it, from the middle', () => {
    expect(placed(wide, cell, MIDDLE)).toEqual({ x: -50, y: -0, w: 200, h: 100 })
  })
  it('goes with the finger and stops at its edge', () => {
    const v = pan(wide, cell, MIDDLE, 20, 30)
    expect(placed(wide, cell, v).x).toBeCloseTo(-30)
    expect(v.y).toBe(0.5)
    covers(wide, pan(wide, cell, v, 500, 0))
    covers(wide, pan(wide, cell, v, -500, 0))
  })
  it('zooms around the middle of the cell', () => {
    const v = pan(wide, cell, MIDDLE, 20, 0)
    const z = zoomed(wide, cell, v, 2)
    const middle = (p: { x: number; w: number }) => (50 - p.x) / p.w
    expect(middle(placed(wide, cell, z))).toBeCloseTo(middle(placed(wide, cell, v)))
    covers(wide, z)
    covers(wide, zoomed(wide, cell, pan(wide, cell, z, -900, -900), 1))
    expect(zoomed(wide, cell, v, 99).zoom).toBe(4)
  })
})

it('swaps two and leaves the rest', () => {
  expect(swapped(['a', 'b', 'c'], 0, 2)).toEqual(['c', 'b', 'a'])
})

it('stays within the pixels an iPhone draws', () => {
  for (const s of Object.values(SHAPES)) expect(s.w * s.h).toBeLessThan(16_700_000)
})
