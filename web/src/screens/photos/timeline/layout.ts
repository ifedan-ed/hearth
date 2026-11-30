// The timeline's layout: every photo's place, computed at once from the
// spine (each day's count and each photo's shape), so the page has its
// true height from the first frame, nothing shifts as pictures arrive,
// and the scrubber jumps to an exact place (docs/photos.md 10.2, 10.4).
//
// Justified rows, as Google Photos and Immich lay out: each day starts
// with its heading; its photos fill rows at their own shapes, each row
// scaled so it meets the width exactly, the last row of a day left at the
// target height. One pass over the shapes: a hundred thousand photos in
// a few milliseconds (layout.test.ts holds it under the 20 ms budget).

// shapeRatio is a shape byte's aspect ratio (width over height): the
// server's ShapeOf and photo_shape, backwards.
export function shapeRatio(b: number): number {
  return Math.pow(2, (b / 255) * 6 - 3)
}

export type Layout = {
  // Per photo: left, top, width, height (CSS pixels).
  x: Float32Array
  y: Float32Array
  w: Float32Array
  h: Float32Array
  // Rows: their top, height and first photo; rowStart has rows+1 entries
  // (the last is the count), so row r holds photos rowStart[r] to
  // rowStart[r+1]-1.
  rowTop: Float32Array
  rowHeight: Float32Array
  rowStart: Int32Array
  rows: number
  // Days: the heading's top, and the first photo of the day.
  dayTop: Float32Array
  dayStart: Int32Array
  height: number
}

export type LayoutOptions = { width: number; target: number; gap: number; heading: number; padding: number }

// RATIO_TABLE turns shape bytes into ratios without a pow per photo.
const RATIO_TABLE = Float32Array.from({ length: 256 }, (_, b) => shapeRatio(b))

export function layout(counts: ArrayLike<number>, shapes: Uint8Array, o: LayoutOptions): Layout {
  const n = shapes.length
  const x = new Float32Array(n), y = new Float32Array(n), w = new Float32Array(n), h = new Float32Array(n)
  // At most one row per photo.
  const rowTop = new Float32Array(n + 1), rowHeight = new Float32Array(n + 1), rowStart = new Int32Array(n + 2)
  const days = counts.length
  const dayTop = new Float32Array(days), dayStart = new Int32Array(days)
  const inner = Math.max(1, o.width - 2 * o.padding)
  let top = o.padding
  let rows = 0
  let i = 0
  for (let d = 0; d < days; d++) {
    dayTop[d] = top
    dayStart[d] = i
    top += o.heading
    const end = i + counts[d]
    while (i < end) {
      // Take photos until the row at target height is at least as wide as
      // the space, then scale the row to fit exactly.
      let sum = 0
      let j = i
      while (j < end) {
        sum += RATIO_TABLE[shapes[j]]
        j++
        if (sum * o.target + (j - i - 1) * o.gap >= inner) break
      }
      const count = j - i
      const gaps = (count - 1) * o.gap
      let rh = (inner - gaps) / sum
      // The last row of a day is not stretched past the target (a single
      // photo would otherwise fill the width at a giant height).
      if (j === end && rh > o.target) rh = o.target
      let left = o.padding
      for (let k = i; k < j; k++) {
        const pw = RATIO_TABLE[shapes[k]] * rh
        x[k] = left
        y[k] = top
        w[k] = pw
        h[k] = rh
        left += pw + o.gap
      }
      rowTop[rows] = top
      rowHeight[rows] = rh
      rowStart[rows] = i
      rows++
      top += rh + o.gap
      i = j
    }
  }
  rowStart[rows] = n
  return { x, y, w, h, rowTop, rowHeight, rowStart, rows, dayTop, dayStart, height: top + o.padding }
}

// rowAt is the first row whose bottom is below y (binary search).
export function rowAt(l: Layout, y: number): number {
  let lo = 0, hi = l.rows
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (l.rowTop[mid] + l.rowHeight[mid] < y) lo = mid + 1
    else hi = mid
  }
  return lo
}

// dayAt is the day whose section holds y.
export function dayAt(l: Layout, y: number): number {
  let lo = 0, hi = l.dayTop.length - 1
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1
    if (l.dayTop[mid] <= y) lo = mid
    else hi = mid - 1
  }
  return lo
}
