// The ink editor's stroke logic: the eraser (whole and cutting), the
// lasso, moving, undo and redo, the palm rule, and the points kept.
import { describe, expect, it } from 'vitest'
import { fromSVG, merge, outline, outlinePoints, toSVG, emptyInk, type Ink, type Point, type Stroke } from '../ink'
import { History, addPoint, applyOp, combine, eraseWhole, erasePart, inside, lassoPick, mayDraw, moveOp, pressureOf, samples } from './strokes'

// line is a stroke along x at height y, a point every step units.
const line = (id: string, x0: number, x1: number, y: number, step = 10, s = 4): Stroke => {
  const p: Point[] = []
  for (let x = x0; x <= x1; x += step) p.push([x, y, 0.5])
  return { id, c: '#1d1d1f', s, p }
}

const ids = () => {
  let n = 0
  return () => `n${++n}`
}

describe('the stroke eraser', () => {
  it('takes whole strokes the eraser touches, and only those', () => {
    const strokes = [line('a', 0, 100, 20), line('b', 0, 100, 200)]
    const op = eraseWhole(strokes, [[50, 22]], 8)
    expect(op.remove.map((s) => s.id)).toEqual(['a'])
    expect(op.add).toEqual([])
  })
  it('reaches a thick stroke at its edge, not only its middle', () => {
    const thick = line('t', 0, 100, 20, 10, 30)
    expect(eraseWhole([thick], [[50, 40]], 8).remove).toHaveLength(1)
    expect(eraseWhole([line('t', 0, 100, 20)], [[50, 40]], 8).remove).toHaveLength(0)
  })
  it('catches a stroke crossed between two far-apart eraser points', () => {
    // A fast flick: the eraser jumps from above the line to below it.
    const op = eraseWhole([line('a', 0, 100, 50)], [[50, 0], [50, 100]], 6)
    expect(op.remove).toHaveLength(1)
    expect(samples([[0, 0], [0, 100]], 6).length).toBeGreaterThan(30)
  })
  it('catches a segment drawn with points far apart', () => {
    const sparse: Stroke = { id: 's', c: '#1d1d1f', s: 2, p: [[0, 0, 0.5], [200, 0, 0.5]] }
    expect(eraseWhole([sparse], [[100, 3]], 4).remove).toHaveLength(1)
  })
})

describe('the cutting eraser', () => {
  it('splits a stroke in two around the cut, keeping the rest as drawn', () => {
    const a = line('a', 0, 200, 50)
    const op = erasePart([a], [[100, 50]], 10, ids())
    expect(op.remove.map((s) => s.id)).toEqual(['a'])
    expect(op.add.map((s) => s.id)).toEqual(['n1', 'n2'])
    const [left, right] = op.add
    // Nothing within the eraser's reach (10 + half the width) is left.
    for (const s of op.add) for (const [x] of s.p) expect(Math.abs(x - 100)).toBeGreaterThan(12)
    expect(left.p[0]).toEqual([0, 50, 0.5])
    expect(right.p[right.p.length - 1]).toEqual([200, 50, 0.5])
    expect(left.c).toBe(a.c)
    expect(left.s).toBe(a.s)
  })
  it('cuts as wide as the eraser across a long segment, with the pressure in between', () => {
    const long: Stroke = { id: 'l', c: '#0070ad', s: 2, p: [[0, 0, 0.2], [400, 0, 0.8]] }
    const op = erasePart([long], [[200, 0]], 8, ids())
    expect(op.add).toHaveLength(2)
    const [left, right] = op.add
    const end = left.p[left.p.length - 1], start = right.p[0]
    // The gap is about the eraser's reach either side (9 units), not the
    // whole 400-unit segment.
    expect(start[0] - end[0]).toBeLessThan(25)
    expect(end[0]).toBeGreaterThan(180)
    expect(end[2]).toBeCloseTo(0.2 + 0.6 * (end[0] / 400), 1)
  })
  it('takes a stroke wholly under the eraser, and leaves no specks', () => {
    const short = line('s', 0, 10, 0, 5)
    const op = erasePart([short], [[5, 0]], 20, ids())
    expect(op.remove).toHaveLength(1)
    expect(op.add).toEqual([])
  })
  it('leaves strokes it does not touch alone', () => {
    const op = erasePart([line('far', 0, 100, 500)], [[50, 0]], 8, ids())
    expect(op).toEqual({ add: [], remove: [] })
  })
})

describe('the lasso', () => {
  const square: [number, number][] = [[0, 0], [100, 0], [100, 100], [0, 100]]
  it('knows inside from outside', () => {
    expect(inside(50, 50, square)).toBe(true)
    expect(inside(150, 50, square)).toBe(false)
  })
  it('takes strokes mostly inside its loop, not those it only crosses', () => {
    const strokes = [line('in', 10, 90, 50), line('mostly', 20, 120, 30), line('across', -300, 300, 70), line('out', 200, 300, 50)]
    expect(lassoPick(strokes, square)).toEqual(['in', 'mostly'])
  })
  it('takes nothing with a loop of under three points', () => {
    expect(lassoPick([line('a', 0, 10, 0)], [[0, 0], [10, 10]])).toEqual([])
  })
  it('moves a selection as new strokes, which undo puts back', () => {
    const a = line('a', 0, 20, 0)
    const op = moveOp([a], 10, 5, ids())
    expect(op.remove).toEqual([a])
    expect(op.add[0].id).toBe('n1')
    expect(op.add[0].p[0]).toEqual([10, 5, 0.5])
    const h = new History()
    let strokes = applyOp([a], op)
    h.push(op)
    strokes = applyOp(strokes, h.undo()!)
    expect(strokes).toEqual([a])
  })
})

describe('undo and redo', () => {
  it('step back and forward through drawing and erasing', () => {
    const h = new History()
    const a = line('a', 0, 10, 0), b = line('b', 0, 10, 50)
    let strokes: Stroke[] = []
    for (const op of [{ add: [a], remove: [] }, { add: [b], remove: [] }, { add: [], remove: [a] }]) {
      strokes = applyOp(strokes, op)
      h.push(op)
    }
    expect(strokes.map((s) => s.id)).toEqual(['b'])
    strokes = applyOp(strokes, h.undo()!)
    expect(strokes.map((s) => s.id).sort()).toEqual(['a', 'b'])
    strokes = applyOp(strokes, h.undo()!)
    expect(strokes.map((s) => s.id)).toEqual(['a'])
    strokes = applyOp(strokes, h.redo()!)
    expect(strokes.map((s) => s.id).sort()).toEqual(['a', 'b'])
    // Something new clears what was undone.
    h.push({ add: [line('c', 0, 1, 0)], remove: [] })
    expect(h.canRedo).toBe(false)
    expect(h.canUndo).toBe(true)
  })
  it('make one gesture one step: a piece cut and erased again is gone from it', () => {
    const a = line('a', 0, 200, 0)
    const first = erasePart([a], [[100, 0]], 10, ids())
    const second = { add: [], remove: [first.add[0]] }
    const whole = combine(first, second)
    expect(whole.remove.map((s) => s.id)).toEqual(['a'])
    expect(whole.add.map((s) => s.id)).toEqual([first.add[1].id])
  })
})

describe('palm rejection', () => {
  const off = { drawing: false, penOnly: false, penDown: false, touches: 1, contact: 0 }
  it('lets a pen draw at any time, a mouse once Draw is on', () => {
    expect(mayDraw('pen', off)).toBe(true)
    expect(mayDraw('mouse', off)).toBe(false)
    expect(mayDraw('mouse', { ...off, drawing: true })).toBe(true)
  })
  it('lets one finger draw in Draw, as a pen does', () => {
    expect(mayDraw('touch', { ...off, drawing: true })).toBe(true)
    expect(mayDraw('touch', off)).toBe(false)
  })
  it('never lets two fingers or a palm draw', () => {
    expect(mayDraw('touch', { ...off, drawing: true, touches: 2 })).toBe(false)
    expect(mayDraw('touch', { ...off, drawing: true, contact: 60 })).toBe(false)
  })
  it('lets no finger draw with Pen only', () => {
    expect(mayDraw('touch', { ...off, drawing: true, penOnly: true })).toBe(false)
    expect(mayDraw('pen', { ...off, drawing: true, penOnly: true })).toBe(true)
  })
  it('lets nothing but the pen draw while the pen is down', () => {
    expect(mayDraw('touch', { ...off, drawing: true, penDown: true })).toBe(false)
    expect(mayDraw('mouse', { ...off, drawing: true, penDown: true })).toBe(false)
  })
})

describe('points as drawn', () => {
  it('keep a pen\'s pressure, and 0.5 for a pointer without one', () => {
    expect(pressureOf('pen', 0.734)).toBe(0.73)
    expect(pressureOf('pen', 0.001)).toBe(0.05)
    expect(pressureOf('pen', 0)).toBe(0.5)
    expect(pressureOf('pen', 0.5)).toBe(0.51)
    expect(pressureOf('mouse', 0.5)).toBe(0.5)
    expect(pressureOf('touch', 1)).toBe(0.5)
  })
  it('skip a point at the same place, keeping the stronger pressure', () => {
    const pts: Point[] = [[1, 1, 0.3]]
    expect(addPoint(pts, [1, 1, 0.6])).toBe(false)
    expect(addPoint(pts, [2, 1, 0.6])).toBe(true)
    expect(pts).toEqual([[1, 1, 0.6], [2, 1, 0.6]])
  })
  it('round-trip through the file as vectors, points and pressure exactly', () => {
    const pen: Stroke = { id: 'abcdef012345', c: '#c90000', s: 4, p: [[10.5, 20.1, 0.31], [30, 25.7, 0.62], [55.2, 22, 0.9]] }
    const hl: Stroke = { id: '0123456789ab', c: '#ffd400', s: 18, p: [[0, 0, 0.5], [90, 0, 0.5]], hl: true }
    const ink: Ink = { ...emptyInk(400, 200), strokes: [pen, hl] }
    const svg = toSVG(ink)
    expect(fromSVG(svg)).toEqual(ink)
    // The highlighter is written first, under the pen's line.
    expect(svg.indexOf('#ffd400" fill-opacity')).toBeLessThan(svg.indexOf('fill="#c90000"'))
    expect(outline(pen, false, true)).toMatch(/^M/)
  })
  it('read a stroke with broken points as absent, keeping the rest', () => {
    const text = '<metadata id="hearth-ink">{"v":1,"w":300,"h":100,"strokes":[{"id":"a","c":"#1d1d1f","s":4,"p":[[1,2,0.5]]},{"id":"b","c":"#1d1d1f","s":4,"p":[["x",2,0.5]]}]}</metadata>'
    expect(fromSVG(text).strokes.map((s) => s.id)).toEqual(['a'])
  })
})

describe('merging with others\' saves', () => {
  it('keeps their strokes, adds mine, and does not bring back what they erased', () => {
    const file: Ink = { ...emptyInk(), strokes: [line('kept', 0, 10, 0), line('theirs', 0, 10, 10)] }
    // This tab still shows "gone", which another person erased; it drew
    // "mine" and erased "kept".
    const mine: Ink = { ...emptyInk(), h: 500, strokes: [line('gone', 0, 10, 20), line('mine', 0, 10, 30)] }
    const m = merge(file, mine, new Set(['mine']), new Set(['kept']))
    expect(m.strokes.map((s) => s.id).sort()).toEqual(['mine', 'theirs'])
    expect(m.h).toBe(500)
  })
})

describe('stroke shape', () => {
  // width is a stroke outline's mean width: its area over its length.
  const width = (s: Stroke, simulate: boolean) => {
    const poly = outlinePoints(s, simulate)
    let a = 0
    for (let i = 0; i < poly.length; i++) {
      const [x0, y0] = poly[i], [x1, y1] = poly[(i + 1) % poly.length]
      a += x0 * y1 - x1 * y0
    }
    return Math.abs(a / 2) / Math.hypot(s.p[s.p.length - 1][0] - s.p[0][0], s.p[s.p.length - 1][1] - s.p[0][1])
  }
  const straight = (step: number, pressure = 0.5): Stroke => {
    const p: Point[] = []
    for (let x = 0; x <= 300; x += step) p.push([x, 0, pressure])
    return { id: 's', c: '#1d1d1f', s: 4, p }
  }
  it('is thinner for a fast finger stroke than a slow one, never a hairline', () => {
    const slow = width(straight(1), true), fast = width(straight(12), true), faster = width(straight(25), true)
    expect(fast).toBeLessThan(slow * 0.85)
    // At least 60% of the chosen width (4), however fast.
    expect(faster).toBeGreaterThan(4 * 0.6)
  })
  it('gives a finger about the weight of a pen at the same width', () => {
    const finger = width(straight(4), true), pen = width(straight(4, 0.6), false)
    expect(Math.abs(finger - pen) / pen).toBeLessThan(0.15)
  })
  it('follows a pen\'s real pressure', () => {
    expect(width(straight(3, 0.2), false)).toBeLessThan(width(straight(3, 0.9), false) * 0.8)
  })
  it('tapers a finger stroke to a point at both ends', () => {
    const poly = outlinePoints(straight(3), true)
    // The outline near each end is narrower than in the middle.
    const at = (x: number) => {
      const ys = poly.filter(([px]) => Math.abs(px - x) < 1.5).map(([, y]) => Math.abs(y))
      return ys.length ? Math.max(...ys) : 0
    }
    expect(at(1)).toBeLessThan(at(150) * 0.6)
    expect(at(298)).toBeLessThan(at(150) * 0.6)
  })
  it('keeps a highlighter even', () => {
    expect(width(straight(1, 0.5), false)).toBeGreaterThan(0)
    const hl = (step: number) => width({ ...straight(step), s: 18, hl: true }, false)
    expect(Math.abs(hl(1) - hl(12)) / hl(1)).toBeLessThan(0.1)
  })
})
