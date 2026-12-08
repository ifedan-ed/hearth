// Fill & Sign's marks (marks.ts): where a new one goes and its drawing.
import { describe, expect, it } from 'vitest'
import { MARK_SIZE, clearOf, markAt, markKinds, strokes, type Mark } from './marks'

describe('markAt', () => {
  it('centres a mark of the usual size on the point', () => {
    expect(markAt(100, 200, 612, 792)).toEqual([100 - MARK_SIZE / 2, 200 - MARK_SIZE / 2, 100 + MARK_SIZE / 2, 200 + MARK_SIZE / 2])
  })
  it('keeps the mark on the page at its edges', () => {
    expect(markAt(1, 2, 612, 792, 10)).toEqual([0, 0, 10, 10])
    expect(markAt(611, 791, 612, 792, 10)).toEqual([602, 782, 612, 792])
  })
})

describe('strokes', () => {
  it('draws every mark inside its square', () => {
    for (const { kind } of markKinds) {
      const s = strokes(kind)
      for (const line of s.lines) for (const [x, y] of line) {
        expect(x).toBeGreaterThanOrEqual(0)
        expect(x).toBeLessThanOrEqual(1)
        expect(y).toBeGreaterThanOrEqual(0)
        expect(y).toBeLessThanOrEqual(1)
      }
      if (s.dot) expect(s.dot.r).toBeLessThanOrEqual(0.5)
    }
  })
  it('a tick is one line, a cross two, a dot none but its disc', () => {
    expect(strokes('tick').lines).toHaveLength(1)
    expect(strokes('cross').lines).toHaveLength(2)
    expect(strokes('dot')).toEqual({ lines: [], dot: { r: 0.3 } })
  })
})

describe('clearOf', () => {
  const at = (x: number, y: number, page = 1): Mark => ({ key: `${x},${y}`, kind: 'tick', page, box: [x, y, x + 10, y + 10] })
  it('keeps a box no other mark covers', () => {
    expect(clearOf([100, 100, 110, 110], 1, [at(200, 100), at(100, 100, 2)], 612)).toEqual([100, 100, 110, 110])
  })
  it('moves a box off the marks already there, to the right', () => {
    expect(clearOf([100, 100, 110, 110], 1, [at(100, 100), at(115, 100)], 612)).toEqual([130, 100, 140, 110])
  })
  it('leaves the gap asked for between marks', () => {
    expect(clearOf([100, 100, 110, 110], 1, [at(100, 100)], 612, 30)).toEqual([140, 100, 150, 110])
  })
  it('goes to the next row at the page\'s edge', () => {
    expect(clearOf([600, 100, 610, 110], 1, [at(600, 100)], 612)).toEqual([0, 115, 10, 125])
  })
})
