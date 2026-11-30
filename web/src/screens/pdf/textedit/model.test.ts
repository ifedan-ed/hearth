// The in-place editor's text and caret logic (model.ts), on lines laid
// out as the engine lays them out: two rows of a justified paragraph.
import { describe, expect, it } from 'vitest'
import { caretAt, centredRows, drawable, widened, inRegular, offsetAt, paragraphAt, restyle, rowEdge, runs, runsInto, selectionQuads, vertical, wordAt, type Draft, type TextBlock, type TextLine } from './model'

// A line of text whose characters are each 5 points wide, starting at x
// with its baseline at y.
function line(text: string, start: number, x: number, y: number, bold = false): TextLine {
  return {
    start, text, stops: [...Array(text.length + 1)].map((_, i) => [x + i * 5, y] as [number, number]),
    up: [0, -1], ascent: 9, descent: -3, ink: [x, y - 9, x + text.length * 5, y + 3], font: 'F1', baseFont: 'Serif', size: 10, bold, italic: false, color: [0, 0, 0],
  }
}

const text = 'Methods: We compared three months'
// "Methods:" bold and the rest on row one, "three months" on row two.
const lines = [line('Methods:', 0, 50, 100, true), line(' We compared', 8, 90, 100), line('three months', 21, 50, 112)]

describe('carets', () => {
  it('stand on the stop of their offset; a wrap space at the end of the row before', () => {
    expect(caretAt(lines, 0)!.at).toEqual([50, 100])
    expect(caretAt(lines, 10)!.at).toEqual([100, 100])
    expect(caretAt(lines, 22)!.at).toEqual([55, 112])
    // Offset 20 is the space the wrap took: the end of row one.
    expect(caretAt(lines, 20)!.at).toEqual([150, 100])
  })
  it('go where a click lands: the row whose band holds it, the nearest stop', () => {
    expect(offsetAt(lines, [62, 98])).toBe(2)
    expect(offsetAt(lines, [57, 110])).toBe(22)
    // Below the last row: still the last row.
    expect(offsetAt(lines, [57, 200])).toBe(22)
  })
  it('move up and down by rows, keeping their place along the row', () => {
    const down = vertical(lines, 2, 1, undefined, text.length)
    expect(down.offset).toBe(23)
    expect(vertical(lines, down.offset, -1, down.x, text.length).offset).toBe(2)
    expect(vertical(lines, 2, -1, undefined, text.length).offset).toBe(0)
    expect(vertical(lines, 23, 1, undefined, text.length).offset).toBe(text.length)
  })
  it('go to a row\'s start and end', () => {
    expect(rowEdge(lines, 12, false)).toBe(0)
    expect(rowEdge(lines, 12, true)).toBe(20)
    expect(rowEdge(lines, 25, true)).toBe(33)
  })
})

describe('selections', () => {
  it('are drawn per line part, from descent to ascent', () => {
    const q = selectionQuads(lines, 6, 23)
    expect(q).toHaveLength(3)
    expect(q[0][0]).toEqual([80, 91])
    expect(q[0][2]).toEqual([90, 103])
  })
  it('take words and paragraphs on double and triple clicks', () => {
    expect(wordAt(text, 10)).toEqual([9, 11])
    expect(paragraphAt('One.\nTwo two.', 7)).toEqual([5, 13])
  })
})

describe('styles', () => {
  it('follow the text through an edit: typed letters take the style before them', () => {
    const b = { bold: true, italic: false }
    const before = 'ab cd'
    const s = restyle([b, b, null, null, null], before, 'abX cd')
    expect(s).toEqual([b, b, b, null, null, null])
    expect(runs(s)).toEqual([{ start: 0, end: 3, bold: true, italic: false }])
  })
})

describe('growing into the text below', () => {
  const block = (index: number, ink: [number, number, number, number]): TextBlock => ({ index, text: '', rect: ink, ink, rotation: 0, refused: null, invisible: false, lines: [] })
  it('is found only for the part that grew', () => {
    const own: [number, number, number, number] = [50, 90, 300, 115]
    const below = block(2, [50, 120, 300, 140])
    const beside = block(3, [310, 90, 500, 115])
    expect(runsInto(own, own, [below, beside])).toEqual([])
    expect(runsInto([50, 90, 300, 127], own, [below, beside])).toEqual([below])
  })
})

describe('drafts shown over the page', () => {
  const draft = (shapes: number, complete = true, rows = lines): Draft => ({
    lines: rows, ink: [50, 91, 150, 115], substituted: null, missing: '', plain: '', complete, save: [],
    shapes: [...Array(shapes)].map((_, i) => ({ d: null, g: 0, m: [1, 0, 0, 1, 0, 0] as [number, number, number, number, number, number], fill: [0, 0, 0, 1] as [number, number, number, number], evenOdd: false, stroke: null, row: i % rows.length })),
    glyphs: { 0: 'M0 0L1 1Z' },
  })
  it('are drawn only when the renderer drew their letters', () => {
    expect(drawable(draft(30))).toBe(true)
    // No shapes for rows with letters: the page's own text stays visible.
    expect(drawable(draft(0))).toBe(false)
    // Rows not matched to the text are never shown.
    expect(drawable(draft(30, false))).toBe(false)
  })
  it('are not drawn when one row with letters has no shapes', () => {
    const d = draft(30)
    d.shapes = d.shapes.filter((s) => s.row !== 1)
    expect(drawable(d)).toBe(false)
  })
  it('of nothing but spaces need no shapes', () => {
    expect(drawable(draft(0, true, [line('   ', 0, 50, 100)]))).toBe(true)
  })
})

describe('letters set in the regular face', () => {
  it('only where they are bold or italic now', () => {
    // "Methods:" is bold (line 0); "p" typed after it, and "p" in "compared".
    const t = 'Methods:p We compared'
    const ls = [line('Methods:p', 0, 50, 100, true), line(' We compared', 9, 95, 100)]
    const out = inRegular(Array(t.length).fill(null), ls, t, 'p')
    expect(out[8]).toEqual({ bold: false, italic: false })
    expect(out[17]).toBeNull()
    expect(out[0]).toBeNull()
  })
})

describe('a line kept on one row', () => {
  const blk = (index: number, r: [number, number, number, number], size = 13): TextBlock => ({
    index, text: 'x', rect: r, ink: r, rotation: 0, refused: null, invisible: false,
    lines: [{ ...line('x', 0, r[0], r[3] - 3), size, ink: r }],
  })
  const W = 595
  it('widens a centred line both ways, to the nearest text or the margin', () => {
    const name = blk(3, [227, 242, 367, 269], 24)
    const f = widened(name, [blk(2, [266, 196, 328, 211])], W)!
    expect(f.align).toBe('center')
    expect(f.dx + name.rect[0] + f.width / 2).toBeCloseTo((227 + 367) / 2)
    expect(name.rect[0] + f.dx).toBeGreaterThanOrEqual(36)
  })
  it('widens a line set left to the right, up to the text beside it', () => {
    const date = blk(5, [70, 367, 200, 382])
    const secretary = blk(6, [474, 367, 524, 382])
    const f = widened(date, [secretary, blk(7, [70, 433, 527, 482])], W)!
    expect(f.align).toBe('left')
    expect(f.dx).toBe(0)
    expect(date.rect[0] + f.width).toBeLessThan(474 - 6 + 0.01)
  })
  it('widens a line set right to the left', () => {
    const date = blk(5, [70, 367, 200, 382])
    const secretary = blk(6, [474, 367, 524, 382])
    const f = widened(secretary, [date, blk(7, [70, 433, 527, 482])], W)!
    expect(f.align).toBe('right')
    expect(secretary.rect[0] + f.dx + f.width).toBeCloseTo(524)
    expect(secretary.rect[0] + f.dx).toBeGreaterThan(200)
  })
  it('keeps a centred block of rows centred', () => {
    const title: TextBlock = { ...blk(1, [178, 62, 416, 146], 34), lines: [
      { ...line('Garden Club', 0, 228, 100), size: 34, ink: [228, 70, 366, 104] },
      { ...line('Certificate of Membership', 12, 178, 140), size: 20, ink: [178, 124, 416, 146] }] }
    expect(centredRows(title)).toBe(true)
    expect(widened(title, [], W)!.align).toBe('center')
  })
})
