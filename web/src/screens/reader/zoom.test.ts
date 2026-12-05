// Unit tests for the PDF reader's zoom (layout.ts's zoom sums, zoom.ts's
// column finder): the buttons' stops, the two fits, a kept zoom read
// back, a double tap's column on one- and two-column pages, and the
// wheel's notches that come before the view has laid out the last.
import { describe, expect, it, vi } from 'vitest'
import { asZoom, clampZoom, fits, MAX_ZOOM, MIN_ZOOM, PAD, resolveZoom, stepZoom } from './layout'
import type { Box } from './order'
import { attachZoom, columnAt, type Jump } from './zoom'

const a4 = { w: 595, h: 842 }

describe('zoom sums', () => {
  it('steps through the stops and stays in the range', () => {
    expect(stepZoom(1, 1)).toBe(1.25)
    expect(stepZoom(1, -1)).toBe(0.75)
    // From a factor between stops (a pinch's), to the next one.
    expect(stepZoom(1.33, 1)).toBe(1.5)
    expect(stepZoom(1.33, -1)).toBe(1.25)
    expect(stepZoom(MAX_ZOOM, 1)).toBe(MAX_ZOOM)
    expect(stepZoom(MIN_ZOOM, -1)).toBe(MIN_ZOOM)
    expect(clampZoom(9)).toBe(MAX_ZOOM)
    expect(clampZoom(0.1)).toBe(MIN_ZOOM)
  })

  it('fits the width and the page', () => {
    // A phone: the column is narrower than the reading width, so the
    // page at zoom 1 is already as wide as it.
    const phone = fits(a4, 390, 780, 8)
    expect(phone.width).toBe(1)
    expect(phone.page).toBeCloseTo(Math.min(1, (780 - 16) / ((374 * 842) / 595)), 2)
    // A wide window: zoom 1 is 900 px; Fit width is the whole column.
    const wide = fits(a4, 1440, 840)
    expect(wide.width).toBeCloseTo((1440 - 2 * PAD) / 900, 2)
    // Fit page shows the whole page's height.
    expect(wide.page * ((900 * 842) / 595)).toBeLessThanOrEqual(840 - 2 * PAD + 1)
    expect(resolveZoom('width', wide)).toBe(wide.width)
    expect(resolveZoom('page', wide)).toBe(wide.page)
    expect(resolveZoom(2, wide)).toBe(2)
  })

  it('reads a kept zoom, and nothing else', () => {
    expect(asZoom('width')).toBe('width')
    expect(asZoom('page')).toBe('page')
    expect(asZoom(1.5)).toBe(1.5)
    expect(asZoom(12)).toBe(MAX_ZOOM)
    expect(asZoom(undefined)).toBeNull()
    expect(asZoom('huge')).toBeNull()
    expect(asZoom(Number.NaN)).toBeNull()
  })
})

// lines makes a column of text lines from x0 to x1, from y 0.1 to 0.9.
const lines = (x0: number, x1: number): Box[] => Array.from({ length: 40 }, (_, i) => ({ x0, x1: x1 - (i % 3) * 0.02, y0: 0.1 + i * 0.02, y1: 0.1 + i * 0.02 + 0.012 }))

describe('columnAt', () => {
  it('finds the column under a tap on a two-column page', () => {
    const boxes = [...lines(0.08, 0.47), ...lines(0.53, 0.92)]
    const left = columnAt(boxes, 0.3, 0.5)!
    expect(left[0]).toBeCloseTo(0.08, 1)
    expect(left[1]).toBeCloseTo(0.47, 1)
    const right = columnAt(boxes, 0.7, 0.5)!
    expect(right[0]).toBeCloseTo(0.53, 1)
    expect(right[1]).toBeCloseTo(0.92, 1)
  })

  it('is not fooled by a heading across both columns elsewhere', () => {
    const boxes = [{ x0: 0.08, x1: 0.92, y0: 0.05, y1: 0.08 }, ...lines(0.08, 0.47), ...lines(0.53, 0.92)]
    const left = columnAt(boxes, 0.3, 0.6)!
    expect(left[1]).toBeLessThan(0.5)
  })

  it('takes a one-column page\'s text block, and a tap just off a line', () => {
    const boxes = lines(0.12, 0.88)
    const col = columnAt(boxes, 0.885, 0.5)!
    expect(col[0]).toBeCloseTo(0.12, 1)
    expect(col[1]).toBeCloseTo(0.88, 1)
  })

  it('has nothing where there is no text', () => {
    expect(columnAt([], 0.5, 0.5)).toBeNull()
    expect(columnAt(lines(0.1, 0.4), 0.8, 0.5)).toBeNull()
  })
})

describe('the wheel with Ctrl', () => {
  // Two notches further apart than a gesture's pause, the second before
  // the view has laid out the first's zoom (Safari's engine sends them
  // so): one stretch around the first point, laid out at the two
  // notches' zoom; started afresh, the second measured its point on the
  // old layout and the place moved sideways (reader-zoom.spec).
  it('goes on from a stretch the view has not laid out yet', () => {
    vi.useFakeTimers()
    try {
      const sc = document.createElement('div')
      const col = document.createElement('div')
      sc.append(col)
      document.body.append(sc)
      const commits: Jump<number>[] = []
      let shown = 1
      const stop = attachZoom<number>(sc, () => col, {
        shown: () => shown, range: () => [0.25, 8], scroll: () => ({ left: 0, top: 0 }),
        commit: (j) => commits.push(j as Jump<number>), tap2: () => null, factor: (z) => z,
      })
      const notch = (x: number) => sc.dispatchEvent(new WheelEvent('wheel', { ctrlKey: true, deltaY: -40, clientX: x, clientY: 50, cancelable: true }))
      notch(100)
      vi.advanceTimersByTime(200)
      notch(300)
      vi.advanceTimersByTime(200)
      expect(commits).toHaveLength(2)
      const one = Math.exp(40 / 200)
      expect(commits[1].from).toEqual(commits[0].from)
      expect(commits[1].z).toBeCloseTo(Math.round(one * one * 100) / 100, 2)
      // Laid out, the next notch starts afresh where it is.
      shown = commits[1].z
      notch(300)
      vi.advanceTimersByTime(200)
      expect(commits[2].from.x).toBe(300)
      stop()
      sc.remove()
    } finally {
      vi.useRealTimers()
    }
  })
})
