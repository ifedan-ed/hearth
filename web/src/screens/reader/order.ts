// Reading order of a PDF page's text: the order a person reads the
// boxes in, column by column, rather than the order the file happens to
// draw them in (some PDFs draw a two-column page line across line, both
// columns at once). Read aloud uses it (layer.ts); selecting text and
// highlights do not need it.
//
// The page is cut as a reader's eye does. Boxes that share a height make
// a band (one line across the page, or several columns' lines side by
// side). Consecutive bands that leave a common vertical channel free,
// at least minGap wide, belong to one region: a run of two-column lines
// shares the gutter, and a line that crosses it (a title, a figure's
// caption, a footnote across the page) ends the region. A region with a
// channel inside it is split there into columns, read left to right,
// and each column is ordered the same way again, so a column with its
// own side by side parts (a table, a two-part heading) is cut again.
// What has no channel is read band by band, top to bottom, and inside a
// band in the file's own order (which also keeps right-to-left lines
// right). A channel is a column's edge only where most lines on its
// right start at one place; a river of word spaces is not. A grid of
// short cells (a form) is read row by row.
//
// The page keeps the file's own order unless that order crosses between
// the columns found far more often than reading them does (measured on
// 355 pages of papers and 819 PDFs of a real library: most are drawn in
// reading order already, and their order also keeps figures and tables
// as their makers meant; decisions.md, "Read aloud: reading order").
//
// It runs in the browser while read aloud starts, on a page's few
// hundred boxes: a sort, then linear passes per level (well under a
// millisecond for a dense page; reader.test.ts).

// Box is a piece of text's place on the page, any unit, y downward;
// turned when its text runs other than left to right along the page
// (a landscape table, a label up a figure's side).
export type Box = { x0: number; y0: number; x1: number; y1: number; turned?: boolean }

// Interval is [from, to] along one axis.
type Interval = [number, number]

// readingOrder is the boxes' indexes in reading order.
export function readingOrder(boxes: Box[]): number[] {
  const ids = boxes.map((_, i) => i)
  if (boxes.length < 3) return ids
  // A page that is much turned text (a table set sideways) is left in
  // the file's order: lines across the page are not its lines.
  if (boxes.filter((b) => b.turned).length * 4 > boxes.length) return ids
  const heights = boxes.map((b) => b.y1 - b.y0).filter((h) => h > 0).sort((a, b) => a - b)
  const h = heights[heights.length >> 1] || 1
  // A column gutter is at least about one line high wide; the widest
  // space between words in justified text is less.
  const minGap = h
  const cut: Cut = { out: [], column: new Array(boxes.length).fill(0), columns: 0 }
  order(ids, boxes, minGap, cut)
  // Most files draw their text in reading order already, and their own
  // order also knows what no layout rule does (a caption with its
  // figure, a table's cells, words a scan's recognition split oddly).
  // So the file's order stays unless it crosses between the columns
  // found here more than twice as often as reading them does: a file
  // drawing two columns line across line crosses at every line.
  const crossings = (seq: number[]) => seq.reduce((n, v, k) => n + (k > 0 && cut.column[v] !== cut.column[seq[k - 1]] ? 1 : 0), 0)
  const mine = crossings(cut.out)
  return crossings(ids) > mine + Math.max(2, mine) ? cut.out : ids
}

// Cut is the work of order: the boxes in reading order, and the column
// each one was last split into (0: never split off).
type Cut = { out: number[]; column: number[]; columns: number }

// order appends ids, in reading order, to cut.out.
function order(ids: number[], boxes: Box[], minGap: number, cut: Cut) {
  if (ids.length < 2) {
    cut.out.push(...ids)
    return
  }
  const lo = Math.min(...ids.map((i) => boxes[i].x0))
  const hi = Math.max(...ids.map((i) => boxes[i].x1))
  for (const region of regions(bands(ids, boxes), boxes, lo, hi, minGap)) {
    const cols = columns(region.flat(), boxes, minGap)
    if (cols.length > 1) {
      for (const c of cols) {
        const n = ++cut.columns
        for (const i of c) cut.column[i] = n
        order(c, boxes, minGap, cut)
      }
    } else for (const band of region) cut.out.push(...band.sort((a, b) => a - b))
  }
}

// bands groups boxes, top to bottom, into runs that overlap in height
// (by more than a quarter of the smaller box, so the touching lines of
// tight text stay apart).
function bands(ids: number[], boxes: Box[]): number[][] {
  const sorted = [...ids].sort((a, b) => boxes[a].y0 - boxes[b].y0 || boxes[a].x0 - boxes[b].x0)
  const out: number[][] = []
  let bottom = -Infinity
  for (const i of sorted) {
    const b = boxes[i]
    const slack = (b.y1 - b.y0) / 4
    if (out.length && b.y0 < bottom - slack) {
      out[out.length - 1].push(i)
      bottom = Math.max(bottom, b.y1)
    } else {
      out.push([i])
      bottom = b.y1
    }
  }
  return out
}

// regions joins consecutive bands while the space they leave free in
// common holds a channel at least minGap wide with text on both sides of
// it: a gutter, never the page's margin (free beside every line, it
// would join the whole page into one region).
function regions(list: number[][], boxes: Box[], lo: number, hi: number, minGap: number): number[][][] {
  const out: number[][][] = []
  let open: Interval[] = []
  let left = 0
  let right = 0
  for (const band of list) {
    const free = wide(complement(covered(band, boxes), lo, hi), minGap)
    const bl = Math.min(...band.map((i) => boxes[i].x0))
    const br = Math.max(...band.map((i) => boxes[i].x1))
    const l = Math.min(left, bl)
    const r = Math.max(right, br)
    const common = out.length ? wide(intersect(open, free), minGap).filter(([a, b]) => a > l && b < r) : []
    if (common.length) {
      out[out.length - 1].push(band)
      open = common
      left = l
      right = r
    } else {
      out.push([band])
      open = free
      left = bl
      right = br
    }
  }
  return out
}

// columns splits boxes at every channel inside their span that no box
// crosses and that is at least minGap wide; one column when there is
// none.
function columns(ids: number[], boxes: Box[], minGap: number): number[][] {
  const cov = covered(ids, boxes)
  if (cov.length < 2) return [ids]
  // The covered runs, joined across gaps narrower than minGap.
  const runs: Interval[] = []
  for (const c of cov) {
    const last = runs[runs.length - 1]
    if (last && c[0] - last[1] < minGap) last[1] = Math.max(last[1], c[1])
    else runs.push([c[0], c[1]])
  }
  // A run narrower than a few words is no column of its own: page
  // numbers beside a table of contents, a draft's line numbers, a
  // table's figures. It joins its nearer neighbour, so those are read
  // with their lines.
  for (let k = narrow(runs, 4 * minGap); k >= 0 && runs.length > 1; k = narrow(runs, 4 * minGap)) {
    const left = k > 0 ? runs[k][0] - runs[k - 1][1] : Infinity
    const right = k < runs.length - 1 ? runs[k + 1][0] - runs[k][1] : Infinity
    const into = left <= right ? k - 1 : k + 1
    runs[into] = [Math.min(runs[into][0], runs[k][0]), Math.max(runs[into][1], runs[k][1])]
    runs.splice(k, 1)
  }
  if (runs.length < 2) return [ids]
  const cols: number[][] = runs.map(() => [])
  for (const i of ids) {
    const x = boxes[i].x0
    let k = runs.findIndex((r) => x >= r[0] && x <= r[1])
    if (k < 0) k = 0
    cols[k].push(i)
  }
  // A column's lines start at its edge. Where few do, the channel is a
  // river of word spaces lining up down justified text (common in a
  // scanned page's recognised words), not a gutter: the two sides are
  // one column.
  for (let k = cols.length - 1; k > 0; k--) {
    if (aligned(cols[k], minGap, boxes)) continue
    cols[k - 1].push(...cols[k])
    cols.splice(k, 1)
  }
  // A grid (a form, a table of short cells) is read row by row: its
  // "columns" are cells whose lines fill little of their width, where
  // text columns run their lines nearly to the edge.
  if (cols.length > 2 && cols.filter((c) => fill(c, boxes) < 0.35).length * 2 > cols.length) return [ids]
  return cols
}

// fill is how much of a column's width its lines cover, the median line.
function fill(ids: number[], boxes: Box[]): number {
  const x0 = Math.min(...ids.map((i) => boxes[i].x0))
  const x1 = Math.max(...ids.map((i) => boxes[i].x1))
  const lines = bands(ids, boxes).map((l) => Math.max(...l.map((i) => boxes[i].x1)) - Math.min(...l.map((i) => boxes[i].x0))).sort((a, b) => a - b)
  return x1 > x0 ? lines[lines.length >> 1] / (x1 - x0) : 1
}

// aligned says whether a column's lines start at one edge: at least two
// of them, and three in five, begin within half a line of each other
// (indented first lines and centred headings are the others). The edge
// is where most lines start, not the column's leftmost point, which may
// be a page number or a figure's label.
function aligned(ids: number[], minGap: number, boxes: Box[]): boolean {
  const starts = bands(ids, boxes).map((l) => Math.min(...l.map((i) => boxes[i].x0))).sort((a, b) => a - b)
  let most = 0
  for (let i = 0, j = 0; j < starts.length; j++) {
    while (starts[j] - starts[i] > minGap * 1.5) i++
    most = Math.max(most, j - i + 1)
  }
  return most >= 2 && most >= starts.length * 0.6
}

// narrow is the first run less than min wide, or -1.
function narrow(runs: Interval[], min: number): number {
  return runs.findIndex(([a, b]) => b - a < min)
}

// covered is the union of the boxes' spans across, sorted.
function covered(ids: number[], boxes: Box[]): Interval[] {
  const spans = ids.map((i): Interval => [boxes[i].x0, boxes[i].x1]).sort((a, b) => a[0] - b[0])
  const out: Interval[] = []
  for (const s of spans) {
    const last = out[out.length - 1]
    if (last && s[0] <= last[1]) last[1] = Math.max(last[1], s[1])
    else out.push([s[0], s[1]])
  }
  return out
}

// complement is what [lo, hi] has outside the covered runs.
function complement(cov: Interval[], lo: number, hi: number): Interval[] {
  const out: Interval[] = []
  let at = lo
  for (const [a, b] of cov) {
    if (a > at) out.push([at, a])
    at = Math.max(at, b)
  }
  if (hi > at) out.push([at, hi])
  return out
}

// intersect is where two sorted lists of intervals overlap.
function intersect(a: Interval[], b: Interval[]): Interval[] {
  const out: Interval[] = []
  let i = 0
  let j = 0
  while (i < a.length && j < b.length) {
    const from = Math.max(a[i][0], b[j][0])
    const to = Math.min(a[i][1], b[j][1])
    if (to > from) out.push([from, to])
    if (a[i][1] < b[j][1]) i++
    else j++
  }
  return out
}

// wide keeps the intervals at least min long.
function wide(list: Interval[], min: number): Interval[] {
  return list.filter(([a, b]) => b - a >= min)
}
