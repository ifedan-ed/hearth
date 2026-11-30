// The in-place text editor's geometry and text logic, kept apart from the
// screen so it is tested on its own (model.test.ts). Everything is in view
// space (points from the displayed page's top-left corner) as the engine
// (pdf/text, run in ./worker.ts) measured it: the editor never measures
// text itself, it only reads the engine's caret stops.

// One line of a block or draft as the engine lays it out (pdf/text,
// BlockLine): its text at offset start (UTF-16) in the block's text, the
// baseline point before each character and after the last (stops), the
// unit vector up from the baseline, how far its glyphs reach (ascent
// above, descent below, negative) and the box around its ink.
export type TextLine = {
  start: number
  text: string
  stops: [number, number][]
  up: [number, number]
  ascent: number
  descent: number
  ink: Box
  font: string
  baseFont: string
  size: number
  bold: boolean
  italic: boolean
  color: [number, number, number]
}

export type Box = [number, number, number, number]

// A block of a page (pdf/text, Block): refused says why it cannot be
// edited in place (then it is left alone).
export type TextBlock = {
  index: number
  text: string
  rect: Box
  ink: Box
  rotation: number
  refused: string | null
  invisible: boolean
  lines: TextLine[]
}

// A laid-out draft (pdf/text, Draft): substituted names the face that
// stands in for the characters in missing, which the block's own fonts
// lack; complete is false only if its rows could not be matched to the
// text; save holds the style runs exactly as the save request sends them
// (UTF-8 byte ranges, and the page's face for each or, for a run whose
// face lacks letters, a standard family); shapes are the draft as the page
// will show it, drawn by the PDF renderer from the draft's own copy of the
// file (pdf/text drawn.rs): SVG paths in view space and their RGBA fill.
export type Draft = {
  lines: TextLine[]
  ink: Box
  substituted: string | null
  missing: string
  // Those of missing the block's regular face shows.
  plain: string
  complete: boolean
  save: { range: [number, number]; font_resource?: string; font?: string; bold?: boolean; italic?: boolean }[]
  shapes: Shape[]
  // The glyph outlines the shapes name, by number (glyph space).
  glyphs: Record<string, string>
}

// One shape of a draft (pdf/text drawn.rs): SVG path data in view space
// (d), or a glyph outline of the draft's table (g) placed by the matrix m;
// its paint as RGBA, filled (by the even-odd rule when evenOdd) or stroked
// at stroke's width, and the draft line it draws (null: a cover painted
// over scanned words).
export type Shape = {
  d: string | null
  g: number | null
  m: [number, number, number, number, number, number]
  fill: [number, number, number, number]
  evenOdd: boolean
  stroke: number | null
  row: number | null
}

// drawable says whether a draft can be shown: its rows matched the text,
// and every row with letters has shapes the renderer drew for it. A draft
// that cannot be shown is never drawn over the page (the page's own text
// stays visible).
export function drawable(d: Draft): boolean {
  if (!d.complete) return false
  const drawn = new Set(d.shapes.map((s) => s.row))
  return d.lines.every((l, i) => !l.text.trim() || drawn.has(i))
}

// Which styles the block's font family has embedded on the page: Bold and
// Italic are offered only where they exist.
export type Variants = { family: string; regular: boolean; bold: boolean; italic: boolean; boldItalic: boolean }

// A caret: where it stands (on the baseline) and its line.
export type Caret = { at: [number, number]; line: TextLine; offset: number }

// The point of offset (UTF-16) in the laid-out lines: on the line that
// holds it. An offset between lines (the space a wrap took, a newline)
// stands at the end of the line before it; before every line, at the
// first line's start.
export function caretAt(lines: TextLine[], offset: number): Caret | null {
  if (lines.length === 0) return null
  let best: Caret | null = null
  for (const l of lines) {
    const end = l.start + l.text.length
    if (offset >= l.start && offset <= end) {
      // A boundary shared by two lines of one row belongs to the later.
      best = { at: l.stops[offset - l.start], line: l, offset }
      if (offset < end) return best
    } else if (offset > end) {
      best = best && best.offset > end ? best : { at: l.stops[l.stops.length - 1], line: l, offset }
    }
  }
  return best ?? { at: lines[0].stops[0], line: lines[0], offset }
}

// along is a point's position along the line's baseline direction;
// across, its height above the baseline's line (positive up).
const dirOf = (l: TextLine): [number, number] => [-l.up[1], l.up[0]]
export const along = (l: TextLine, p: [number, number]) => { const d = dirOf(l); return p[0] * d[0] + p[1] * d[1] }
const across = (l: TextLine, p: [number, number]) => p[0] * l.up[0] + p[1] * l.up[1]

// rows groups lines into visual rows (the lines of one row share a
// baseline), top row first, each row's lines in reading order.
export function rows(lines: TextLine[]): TextLine[][] {
  const out: TextLine[][] = []
  for (const l of lines) {
    const h = across(l, l.stops[0])
    const row = out.find((r) => Math.abs(across(r[0], r[0].stops[0]) - h) < Math.max(0.5, l.size * 0.2))
    if (row) row.push(l)
    else out.push([l])
  }
  out.sort((a, b) => across(b[0], b[0].stops[0]) - across(a[0], a[0].stops[0]))
  for (const r of out) r.sort((a, b) => along(a, a.stops[0]) - along(b, b.stops[0]))
  return out
}

// offsetAt is the text offset nearest point p (a click): the row whose
// band (descent to ascent around its baseline) holds p, or the nearest
// row; then the nearest caret stop along it.
export function offsetAt(lines: TextLine[], p: [number, number]): number {
  const rs = rows(lines)
  if (rs.length === 0) return 0
  let row = rs[0]
  let bestDist = Infinity
  for (const r of rs) {
    const l = r[0]
    const h = across(l, p) - across(l, l.stops[0])
    const d = h > l.ascent ? h - l.ascent : h < l.descent ? l.descent - h : 0
    if (d < bestDist) { bestDist = d; row = r }
  }
  return nearestInRow(row, along(row[0], p))
}

// nearestInRow is the offset of the stop in row nearest position x along
// the baseline.
function nearestInRow(row: TextLine[], x: number): number {
  let best = row[0].start
  let bestDist = Infinity
  for (const l of row) {
    l.stops.forEach((s, i) => {
      const d = Math.abs(along(l, s) - x)
      if (d < bestDist) { bestDist = d; best = l.start + i }
    })
  }
  return best
}

// vertical moves an offset one row up (-1) or down (+1), keeping its
// position along the baseline (x, carried between presses as editors do).
// Past the first or last row it goes to the text's start or end.
export function vertical(lines: TextLine[], offset: number, dir: -1 | 1, x?: number, textLength = Infinity): { offset: number; x: number } {
  const rs = rows(lines)
  const c = caretAt(lines, offset)
  if (!c || rs.length === 0) return { offset, x: x ?? 0 }
  const keep = x ?? along(c.line, c.at)
  const i = rs.findIndex((r) => r.includes(c.line))
  const j = i + dir
  if (j < 0) return { offset: 0, x: keep }
  if (j >= rs.length) return { offset: Number.isFinite(textLength) ? textLength : lastOffset(rs[rs.length - 1]), x: keep }
  return { offset: nearestInRow(rs[j], keep), x: keep }
}

const lastOffset = (row: TextLine[]) => { const l = row[row.length - 1]; return l.start + l.text.length }

// rowEdge is the start (Home) or end (End) of the row holding offset.
export function rowEdge(lines: TextLine[], offset: number, end: boolean): number {
  const c = caretAt(lines, offset)
  if (!c) return offset
  const row = rows(lines).find((r) => r.includes(c.line))!
  if (!end) return row[0].start
  // The end of the row: before the spaces a wrap took (they show nothing).
  const l = row[row.length - 1]
  return l.start + l.text.replace(/\s+$/, '').length
}

// selectionBoxes are the highlight quads of [from, to): one per line part,
// each from descent to ascent around the baseline, as four corners.
export function selectionQuads(lines: TextLine[], from: number, to: number): [number, number][][] {
  const out: [number, number][][] = []
  if (to <= from) return out
  for (const l of lines) {
    const a = Math.max(from, l.start)
    const b = Math.min(to, l.start + l.text.length)
    if (b <= a) continue
    const p = l.stops[a - l.start]
    const q = l.stops[b - l.start]
    const lift = (pt: [number, number], h: number): [number, number] => [pt[0] + l.up[0] * h, pt[1] + l.up[1] * h]
    out.push([lift(p, l.ascent), lift(q, l.ascent), lift(q, l.descent), lift(p, l.descent)])
  }
  return out
}

// wordAt is the word (or run of spaces or punctuation) around offset, as
// a double click selects it, by the language's own word rules.
export function wordAt(text: string, offset: number): [number, number] {
  const seg = new Intl.Segmenter(undefined, { granularity: 'word' })
  for (const s of seg.segment(text)) {
    const end = s.index + s.segment.length
    if (offset >= s.index && offset < end) return [s.index, end]
  }
  return [offset, offset]
}

// paragraphAt is the paragraph around offset (a triple click): between
// the newlines the person typed, or the whole block.
export function paragraphAt(text: string, offset: number): [number, number] {
  const a = text.lastIndexOf('\n', offset - 1) + 1
  const b = text.indexOf('\n', offset)
  return [a, b < 0 ? text.length : b]
}

// Style is a character's style the person chose (bold, italic): null
// where the character keeps its source run's style.
export type Style = { bold: boolean; italic: boolean } | null

// restyle carries the per-character styles over an edit from before to
// after: the common start and end keep theirs, typed characters take the
// style of the character before them (as typing does in every editor).
export function restyle(styles: Style[], before: string, after: string): Style[] {
  let a = 0
  while (a < before.length && a < after.length && before[a] === after[a]) a++
  let b = 0
  while (b < before.length - a && b < after.length - a && before[before.length - 1 - b] === after[after.length - 1 - b]) b++
  const typed = after.length - a - b
  const inherit = a > 0 ? styles[a - 1] : null
  return [...styles.slice(0, a), ...Array<Style>(typed).fill(inherit), ...styles.slice(before.length - b)]
}

// runs turns per-character styles into the engine's ranges: maximal runs
// of one chosen style.
export function runs(styles: Style[]): { start: number; end: number; bold: boolean; italic: boolean }[] {
  const out: { start: number; end: number; bold: boolean; italic: boolean }[] = []
  styles.forEach((s, i) => {
    if (!s) return
    const last = out[out.length - 1]
    if (last && last.end === i && last.bold === s.bold && last.italic === s.italic) last.end = i + 1
    else out.push({ start: i, end: i + 1, bold: s.bold, italic: s.italic })
  })
  return out
}

// styleOf is the style a character shows: the person's choice, else its
// line's own.
export function styleOf(styles: Style[], lines: TextLine[], offset: number): { bold: boolean; italic: boolean } {
  const s = styles[offset]
  if (s) return s
  const l = lines.find((x) => offset >= x.start && offset < x.start + x.text.length)
  return { bold: !!l?.bold, italic: !!l?.italic }
}

// inRegular sets the characters of text that are in letters, where they
// are bold or italic now, in the block's regular face: a letter a bold or
// italic subset lacks, which the regular text of the block shows, then
// needs no stand-in face.
export function inRegular(styles: Style[], lines: TextLine[], text: string, letters: string): Style[] {
  // Styles are per UTF-16 unit, as the field's offsets are; a letter
  // outside the basic plane covers both of its units.
  const out = styles.slice(0, text.length)
  for (let i = 0; i < text.length; i++) {
    const c = String.fromCodePoint(text.codePointAt(i)!)
    const s = styleOf(styles, lines, i)
    if (letters.includes(c) && (s.bold || s.italic)) for (let k = 0; k < c.length; k++) out[i + k] = { bold: false, italic: false }
    if (c.length === 2) i++
  }
  return out
}

// union is the box around both boxes.
export const union = (a: Box, b: Box): Box => [Math.min(a[0], b[0]), Math.min(a[1], b[1]), Math.max(a[2], b[2]), Math.max(a[3], b[3])]

// overlaps says whether two boxes share area (more than a hair).
export const overlaps = (a: Box, b: Box, hair = 0.25) => a[0] < b[2] - hair && b[0] < a[2] - hair && a[1] < b[3] - hair && b[1] < a[3] - hair

// runsInto lists the other blocks a draft's grown part overlaps: what
// would sit under or over the new rows if it were saved. Only the part
// below (or past) the block's own ink counts: a block's rows may already
// touch a neighbour's box, which is not new.
export function runsInto(draft: Box, own: Box, others: TextBlock[]): TextBlock[] {
  if (draft[3] <= own[3] + 0.25 && draft[2] <= own[2] + 0.25 && draft[1] >= own[1] - 0.25 && draft[0] >= own[0] - 0.25) return []
  return others.filter((o) => !o.invisible && overlaps(draft, o.ink) && !overlaps(own, o.ink))
}

// Frame is the box a block is laid out in when the editor sets it (pdf/text
// Frame, the save's width, dx and align): its width and its left edge's
// move from the block's own box, in points, and the alignment inside it.
// Only on upright pages that are not turned, where a page's x is the
// file's (singleRow below).
// align is unset for a box dragged by hand: the block keeps its own
// alignment (justified, centred or set left) inside the new width.
export type Frame = { width: number; dx: number; align?: 'left' | 'center' | 'right' }

// The page's margin a line is not widened into, and the room kept from
// text beside it, in points (a fraction of the size, at least this).
const margin = 36
const gap = 6

// singleRow says whether a block is one upright row: the kind a longer
// text keeps on one row by widening its box.
export function singleRow(b: TextBlock): boolean {
  return b.rotation === 0 && b.lines.length > 0 && rows(b.lines).length === 1 && b.lines.every((l) => Math.abs(l.up[0]) < 1e-6 && l.up[1] < 0)
}

// centredRows says whether a block of several rows is set centred, each
// row on one middle (a certificate's title over the line under it, one
// block of two sizes): a row grown longer widens its box both ways too.
export function centredRows(b: TextBlock): boolean {
  if (b.rotation !== 0) return false
  const rs = rows(b.lines)
  if (rs.length < 2) return false
  const mid = (r: TextLine[]) => (Math.min(...r.map((l) => l.ink[0])) + Math.max(...r.map((l) => l.ink[2]))) / 2
  const m0 = mid(rs[0])
  const widths = rs.map((r) => Math.max(...r.map((l) => l.ink[2])) - Math.min(...r.map((l) => l.ink[0])))
  // Rows of one width say nothing of their alignment.
  return Math.max(...widths) - Math.min(...widths) > 4 && rs.every((r) => Math.abs(mid(r) - m0) < Math.max(2, (r[0].size ?? 10) * 0.2))
}

// alignOf is how a one-row block sits: centred when its middle is within
// 2% of the page's width of the page's middle, or of the middle of the
// text above or below it; set right when its right edge lines up with
// another block's and its left edge does not, or when it starts in the
// page's right half and ends at the right margin the page's text keeps;
// else set left.
export function alignOf(b: TextBlock, others: TextBlock[], pageWidth: number): Frame['align'] {
  const mid = (r: Box) => (r[0] + r[2]) / 2
  const near = pageWidth * 0.02
  if (Math.abs(mid(b.ink) - pageWidth / 2) < near) return 'center'
  const stacked = others.filter((o) => o.ink[2] > b.ink[0] && o.ink[0] < b.ink[2])
  if (stacked.some((o) => Math.abs(mid(o.ink) - mid(b.ink)) < near && Math.abs(o.ink[0] - b.ink[0]) > near)) return 'center'
  // By the boxes the letters' advances make (their ink differs by each
  // letter's side bearing): a justified column's right edge is exact.
  if (others.some((o) => Math.abs(o.rect[2] - b.rect[2]) < 2 && Math.abs(o.rect[0] - b.rect[0]) > 10)) return 'right'
  // Or a short line starting in the page's right half and ending at the
  // right margin the page's text keeps (a signature's title across from a
  // date).
  const margin = Math.max(...others.map((o) => o.rect[2]))
  if (b.rect[0] > pageWidth / 2 && Number.isFinite(margin) && Math.abs(margin - b.rect[2]) < 8) return 'right'
  return 'left'
}

// room is the free span beside a block's row, in points: from the nearest
// text to its left that shares its band (or the page's margin, or its own
// left edge when it already sits closer to the edge) to the nearest on its
// right.
export function room(b: TextBlock, others: TextBlock[], pageWidth: number): [number, number] {
  const size = b.lines[0]?.size ?? 10
  const keep = Math.max(gap, size * 0.5)
  let lo = Math.min(margin, b.ink[0])
  let hi = Math.max(pageWidth - margin, b.ink[2])
  for (const o of others) {
    if (o.ink[3] <= b.ink[1] || o.ink[1] >= b.ink[3]) continue
    if (o.ink[2] <= b.ink[0]) lo = Math.max(lo, o.ink[2] + keep)
    else if (o.ink[0] >= b.ink[2]) hi = Math.min(hi, o.ink[0] - keep)
  }
  return [Math.min(lo, b.ink[0]), Math.max(hi, b.ink[2])]
}

// widened is the box that keeps a one-row block on one row as its text
// grows (and each row of a centred block of several rows on its own row): all the free room on the side it grows to (both ways equally for
// centred text, to the right for text set left, to the left for text set
// right), aligned as it was. Null when there is no more room than it has.
export function widened(b: TextBlock, others: TextBlock[], pageWidth: number): Frame | null {
  const [lo, hi] = room(b, others, pageWidth)
  const align = centredRows(b) ? 'center' : alignOf(b, others, pageWidth)
  const [x0, x1] = [b.rect[0], b.rect[2]]
  let left = x0, right = x1
  if (align === 'center') {
    const c = (x0 + x1) / 2
    const half = Math.min(c - lo, hi - c)
    left = c - half
    right = c + half
  } else if (align === 'right') left = Math.min(x0, lo)
  else right = Math.max(x1, hi)
  if (right - left <= x1 - x0 + 0.5) return null
  return { width: right - left, dx: left - x0, align }
}

// dragged is a frame after one of its sides was dragged to x (points): the
// other side stays, and it is never narrower than a size or two.
export function draggedFrame(b: TextBlock, f: Frame | null, side: 'left' | 'right', x: number): Frame {
  const left = b.rect[0] + (f?.dx ?? 0)
  const right = left + (f?.width ?? b.rect[2] - b.rect[0])
  const least = (b.lines[0]?.size ?? 10) * 2
  const [l, r] = side === 'left' ? [Math.min(x, right - least), right] : [left, Math.max(x, left + least)]
  return { width: r - l, dx: l - b.rect[0], align: f?.align }
}
