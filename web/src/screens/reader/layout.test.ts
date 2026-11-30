// Unit tests for the PDF reader's layout (layout.ts) and the canvas cap
// (lib/pdfpixels.ts): mixed page sizes, finding pages by height, keeping a
// place across a zoom, the order pages are drawn in, and the cap.
import { describe, expect, it } from 'vitest'
import { drawScale, MAX_PIXELS } from '../../lib/pdfpixels'
import { keepCount, layout, near, pageAt, pointOf, spotAt, FOOT, GAP, PAD } from './layout'

const a4 = { w: 595, h: 842 }
const land = { w: 842, h: 595 }

describe('layout', () => {
  it('gives each page its own size, fitted to the first page', () => {
    const l = layout([a4, land, a4], 924, 1)
    expect(l.width[0]).toBeCloseTo(900)
    // The landscape page is fitted on its own: as wide, less tall.
    expect(l.width[1]).toBeCloseTo(900)
    expect(l.height[1]).toBeCloseTo(900 * 595 / 842)
    expect(l.top[0]).toBe(PAD)
    expect(l.top[1]).toBeCloseTo(PAD + l.height[0] + GAP)
    expect(l.total).toBeCloseTo(l.top[2] + l.height[2] + FOOT)
    // Centred.
    expect(l.left[0]).toBeCloseTo((l.span - l.width[0]) / 2)
  })

  it('finds the page at a height', () => {
    const l = layout(Array(100).fill(a4), 600, 1)
    expect(pageAt(l, 0)).toBe(0)
    expect(pageAt(l, l.top[42] + 1)).toBe(42)
    expect(pageAt(l, l.top[42] - 1)).toBe(41)
    expect(pageAt(l, 1e9)).toBe(99)
  })

  it('keeps a place across a zoom', () => {
    const sizes = [a4, land, a4, a4]
    const one = layout(sizes, 800, 1)
    const two = layout(sizes, 800, 2.5)
    const s = spotAt(one, one.left[2] + 100, one.top[2] + 300)
    expect(s.page).toBe(2)
    const p = pointOf(two, s)
    const back = spotAt(two, p.x, p.y)
    expect(back.page).toBe(2)
    expect(back.y).toBeCloseTo(s.y, 9)
    expect(back.x).toBeCloseTo(s.x, 9)
    expect(p.y).toBeCloseTo(two.top[2] + 300 * 2.5)
  })

  it('draws the page in the middle first, then the way one is going', () => {
    const l = layout(Array(50).fill(a4), 600, 1)
    const h = l.height[0]
    const order = near(l, l.top[10], h * 1.5, 1, true)
    expect(order[0]).toBe(pageAt(l, l.top[10] + h * 0.75))
    expect(order.indexOf(12)).toBeLessThan(order.indexOf(9))
    expect(new Set(order).size).toBe(order.length)
    const up = near(l, l.top[10], h * 1.5, 1, false)
    expect(up.indexOf(9)).toBeLessThan(up.indexOf(12))
  })
})

describe('the canvas cap', () => {
  it('draws at the screen density until the cap', () => {
    expect(drawScale(595, 842, 1.5, 2)).toBe(3)
  })
  it('never makes a canvas larger than 2^24 pixels', () => {
    // An A4 page at zoom 3 on a 2x screen (iPad): 37.7 million pixels.
    const at = drawScale(595, 842, 900 / 595 * 3, 2)
    expect(595 * at * 842 * at).toBeLessThanOrEqual(MAX_PIXELS * 1.0001)
    expect(at).toBeLessThan(900 / 595 * 3 * 2)
  })
  it('keeps fewer pages the larger each is', () => {
    expect(keepCount(1e6, 3 * MAX_PIXELS)).toBe(12)
    expect(keepCount(MAX_PIXELS, 3 * MAX_PIXELS)).toBe(3)
  })
})
