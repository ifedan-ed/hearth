// The ink editor's logic over strokes, with no DOM: what the eraser
// touches and what is left of a stroke it cuts through, what a lasso
// takes, moving a selection, undo and redo, and which pointer may draw
// (palm rejection). InkEditor.tsx wires it to the pointer; strokes.test.ts
// holds it.
//
// Every change is an Op: strokes taken away and strokes added. A stroke
// is never changed in place (ink.ts): a part erased leaves new strokes
// for the pieces, a moved stroke is a new one where it lands. So undo is
// the Op turned round, and a save merges by stroke id with whatever
// others drew meanwhile.
import type { Point, Stroke } from '../ink'

export type Op = { add: Stroke[]; remove: Stroke[] }

export const noOp = (): Op => ({ add: [], remove: [] })

// applyOp is the strokes after an Op: its removals taken out, its
// additions put on top (drawn last, so above the others).
export function applyOp(strokes: Stroke[], op: Op): Stroke[] {
  if (!op.remove.length && !op.add.length) return strokes
  const gone = new Set(op.remove.map((s) => s.id))
  const added = new Set(op.add.map((s) => s.id))
  return [...strokes.filter((s) => !gone.has(s.id) && !added.has(s.id)), ...op.add]
}

// invert is the Op that undoes op.
export const invert = (op: Op): Op => ({ add: op.remove, remove: op.add })

// combine adds the next step of one gesture to what the gesture did so
// far, so a whole erase or move is one Op to undo: a stroke the gesture
// itself added and then took away again (a piece cut and then erased)
// simply disappears from it.
export function combine(op: Op, next: Op): Op {
  const add = [...op.add]
  const remove = [...op.remove]
  for (const s of next.remove) {
    const i = add.findIndex((a) => a.id === s.id)
    if (i >= 0) add.splice(i, 1)
    else remove.push(s)
  }
  add.push(...next.add)
  return { add, remove }
}

// History keeps the Ops done in this drawing for undo and redo. A new Op
// clears what was undone, as in every editor; the oldest are dropped past
// a limit (a long session of drawing).
export class History {
  private done: Op[] = []
  private undone: Op[] = []
  constructor(private limit = 300) {}
  push(op: Op) {
    if (!op.add.length && !op.remove.length) return
    this.done.push(op)
    if (this.done.length > this.limit) this.done.shift()
    this.undone = []
  }
  // undo answers the Op to apply to go back one step, or null.
  undo(): Op | null {
    const op = this.done.pop()
    if (!op) return null
    this.undone.push(op)
    return invert(op)
  }
  // redo answers the Op to apply to go forward again, or null.
  redo(): Op | null {
    const op = this.undone.pop()
    if (!op) return null
    this.done.push(op)
    return op
  }
  get canUndo() { return this.done.length > 0 }
  get canRedo() { return this.undone.length > 0 }
}

// Box is an axis-aligned box in the drawing's units.
export type Box = { x0: number; y0: number; x1: number; y1: number }

// A stroke's box, its width included, kept per stroke object: the eraser
// asks for every stroke at every step, and strokes never change in place.
const boxes = new WeakMap<Stroke, Box>()

export function boxOf(s: Stroke): Box {
  let b = boxes.get(s)
  if (!b) {
    let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity
    for (const [x, y] of s.p) {
      if (x < x0) x0 = x
      if (x > x1) x1 = x
      if (y < y0) y0 = y
      if (y > y1) y1 = y
    }
    const r = s.s / 2
    b = { x0: x0 - r, y0: y0 - r, x1: x1 + r, y1: y1 + r }
    boxes.set(s, b)
  }
  return b
}

// boundsOf is the box around several strokes (a lasso's selection), or
// null for none.
export function boundsOf(strokes: Stroke[]): Box | null {
  if (!strokes.length) return null
  const b = { x0: Infinity, y0: Infinity, x1: -Infinity, y1: -Infinity }
  for (const s of strokes) {
    const o = boxOf(s)
    b.x0 = Math.min(b.x0, o.x0)
    b.y0 = Math.min(b.y0, o.y0)
    b.x1 = Math.max(b.x1, o.x1)
    b.y1 = Math.max(b.y1, o.y1)
  }
  return b
}

// dist2 is the squared distance from a point to the segment a-b.
export function dist2(px: number, py: number, ax: number, ay: number, bx: number, by: number): number {
  const dx = bx - ax, dy = by - ay
  const len = dx * dx + dy * dy
  let t = len ? ((px - ax) * dx + (py - ay) * dy) / len : 0
  t = t < 0 ? 0 : t > 1 ? 1 : t
  const x = ax + t * dx - px, y = ay + t * dy - py
  return x * x + y * y
}

// samples spreads the eraser's path (the points it passed through since
// the last step) so no gap between two samples is wider than half its
// radius: a fast flick of the eraser still erases everything it crossed.
export function samples(path: [number, number][], radius: number): [number, number][] {
  if (path.length < 2) return path
  const step = Math.max(0.5, radius / 2)
  const out: [number, number][] = [path[0]]
  for (let i = 1; i < path.length; i++) {
    const [ax, ay] = path[i - 1], [bx, by] = path[i]
    const n = Math.ceil(Math.hypot(bx - ax, by - ay) / step)
    for (let k = 1; k <= n; k++) out.push([ax + ((bx - ax) * k) / n, ay + ((by - ay) * k) / n])
  }
  return out
}

// near says whether a stroke passes within the eraser's reach of a
// sample: its radius plus half the stroke's width, so a thick stroke is
// erased where its ink is, not only along its middle.
function near(s: Stroke, pts: [number, number][], radius: number): boolean {
  const b = boxOf(s)
  const r = radius + s.s / 2
  const r2 = r * r
  for (const [x, y] of pts) {
    if (x < b.x0 - radius || x > b.x1 + radius || y < b.y0 - radius || y > b.y1 + radius) continue
    if (s.p.length === 1) {
      if ((s.p[0][0] - x) ** 2 + (s.p[0][1] - y) ** 2 <= r2) return true
      continue
    }
    for (let i = 1; i < s.p.length; i++) {
      if (dist2(x, y, s.p[i - 1][0], s.p[i - 1][1], s.p[i][0], s.p[i][1]) <= r2) return true
    }
  }
  return false
}

// eraseWhole is the stroke eraser: every stroke the eraser's path
// touches goes, whole.
export function eraseWhole(strokes: Stroke[], path: [number, number][], radius: number): Op {
  const pts = samples(path, radius)
  return { add: [], remove: strokes.filter((s) => near(s, pts, radius)) }
}

// erasePart is the eraser that cuts: only the part of a stroke under the
// eraser goes, and what is left either side becomes strokes of their own
// (new ids, the same colour, width and pressure). Where the eraser
// crosses between two points far apart, the segment is filled with
// points (their pressure in between) so the cut is as wide as the eraser,
// not as wide as the gap between the points drawn. A piece of a single
// point stays a dot; nothing shorter than that is kept.
export function erasePart(strokes: Stroke[], path: [number, number][], radius: number, newID: () => string): Op {
  const pts = samples(path, radius)
  const op = noOp()
  for (const s of strokes) {
    if (!near(s, pts, radius)) continue
    const r = radius + s.s / 2
    const r2 = r * r
    const hit = (x: number, y: number) => pts.some(([ex, ey]) => (ex - x) ** 2 + (ey - y) ** 2 <= r2)
    // The stroke's points, with points added inside the segments the
    // eraser reaches (no closer than a quarter of its radius).
    const dense: Point[] = [s.p[0]]
    for (let i = 1; i < s.p.length; i++) {
      const a = s.p[i - 1], b = s.p[i]
      const len = Math.hypot(b[0] - a[0], b[1] - a[1])
      const crossed = pts.some(([ex, ey]) => dist2(ex, ey, a[0], a[1], b[0], b[1]) <= r2)
      const n = crossed ? Math.floor(len / Math.max(0.5, radius / 4)) : 0
      for (let k = 1; k < n; k++) {
        const t = k / n
        dense.push([round1(a[0] + (b[0] - a[0]) * t), round1(a[1] + (b[1] - a[1]) * t), round2(a[2] + (b[2] - a[2]) * t)])
      }
      dense.push(b)
    }
    const pieces: Point[][] = []
    let cur: Point[] = []
    for (const p of dense) {
      if (hit(p[0], p[1])) {
        if (cur.length) pieces.push(cur)
        cur = []
      } else cur.push(p)
    }
    if (cur.length) pieces.push(cur)
    op.remove.push(s)
    for (const p of pieces) {
      // A lone point left at the end of a cut is a speck, not a dot the
      // person drew: kept only when the stroke itself was a dot.
      if (p.length < 2 && s.p.length > 1) continue
      op.add.push({ ...s, id: newID(), p })
    }
  }
  return op
}

const round1 = (n: number) => Math.round(n * 10) / 10
const round2 = (n: number) => Math.round(n * 100) / 100

// inside says whether a point is inside a polygon (even-odd rule): the
// lasso's loop, closed from its last point back to its first.
export function inside(x: number, y: number, poly: [number, number][]): boolean {
  let yes = false
  for (let i = 0, j = poly.length - 1; i < poly.length; j = i++) {
    const [xi, yi] = poly[i], [xj, yj] = poly[j]
    if ((yi > y) !== (yj > y) && x < ((xj - xi) * (y - yi)) / (yj - yi) + xi) yes = !yes
  }
  return yes
}

// lassoPick is what a lasso takes: the strokes with most of their points
// inside its loop, so a loop drawn roughly round a word takes the word
// even where a letter pokes out, and not a long line it only crosses.
export function lassoPick(strokes: Stroke[], poly: [number, number][]): string[] {
  if (poly.length < 3) return []
  let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity
  for (const [x, y] of poly) {
    x0 = Math.min(x0, x); y0 = Math.min(y0, y); x1 = Math.max(x1, x); y1 = Math.max(y1, y)
  }
  return strokes.filter((s) => {
    const b = boxOf(s)
    if (b.x1 < x0 || b.x0 > x1 || b.y1 < y0 || b.y0 > y1) return false
    let n = 0
    for (const [x, y] of s.p) if (inside(x, y, poly)) n++
    return n * 2 > s.p.length
  }).map((s) => s.id)
}

// moveOp moves strokes by dx, dy: each is taken away and drawn again
// where it lands, under a new id.
export function moveOp(strokes: Stroke[], dx: number, dy: number, newID: () => string): Op {
  if (!dx && !dy) return noOp()
  return {
    remove: strokes,
    add: strokes.map((s) => ({ ...s, id: newID(), p: s.p.map(([x, y, p]) => [round1(x + dx), round1(y + dy), p] as Point) })),
  }
}

// pressureOf is a pointer's pressure as kept in a point: a pen's own
// (above a floor, so the lightest touch still leaves a line; a pen that
// reports none gives 0.5), and 0.5 for a mouse or a finger, which
// simulated() reads as "no pressure". Two decimals are all a hand gives.
export function pressureOf(pointerType: string, pressure: number): number {
  if (pointerType !== 'pen' || !(pressure > 0)) return 0.5
  const p = round2(Math.min(1, Math.max(0.05, pressure)))
  // 0.5 exactly would read as no pressure: a hair off it keeps the
  // stroke a pen's.
  return p === 0.5 ? 0.51 : p
}

// addPoint adds a point to a stroke being drawn, unless it is where the
// last one is (a pen at rest sends the same place again and again).
export function addPoint(points: Point[], p: Point): boolean {
  const last = points[points.length - 1]
  if (last && last[0] === p[0] && last[1] === p[1]) {
    // The same place pressed harder: keep the stronger pressure.
    if (p[2] > last[2]) last[2] = p[2]
    return false
  }
  points.push(p)
  return true
}

// Who may draw (palm rejection), as Saber has it. A pen always draws. A
// mouse draws once Draw is on. One finger draws in Draw too, unless the
// person chose Pen only; two fingers never draw (they scroll and zoom the
// page), and neither does a touch as large as a palm. While a pen is on
// the screen nothing else draws: the hand holding it rests there.
export type Palm = {
  drawing: boolean
  // penOnly: the person's choice that only a pen draws (fingers scroll).
  penOnly: boolean
  // penDown: a pen stroke is under way.
  penDown: boolean
  // touches: the fingers on the drawing now, this one included.
  touches: number
  // contact: the touch's size in CSS pixels (its larger side), 0 when
  // the browser does not say.
  contact: number
}

// palmContact is the contact size from which a touch is a palm, not a
// finger: a fingertip is about 10 to 20 CSS pixels across.
export const palmContact = 44

export function mayDraw(pointerType: string, palm: Palm): boolean {
  if (pointerType === 'pen') return true
  if (palm.penDown) return false
  if (pointerType === 'touch') return palm.drawing && !palm.penOnly && palm.touches <= 1 && palm.contact < palmContact
  return palm.drawing
}
