// The Edit mode's geometry for pictures and new text, kept apart from the
// screen so it is tested on its own (pictures.test.ts). Boxes are in
// points from the displayed page's top-left corner, as the server's
// picture listing (page_images) and its edits take them.
import type { Picture } from './api'
import type { Box } from './viewer'
import type { TextBlock, TextLine } from './textedit/model'

// shownBox is the part of a picture the page shows: its crop when it has
// one, else its whole box. Selection, hover and handles go around this.
export function shownBox(p: Picture): Box {
  const v = p.visible_rect
  return v && v.length === 4 ? [v[0], v[1], v[2], v[3]] : p.rect
}

// A picture that covers most of its page (a scanned page, a full-page
// background) is the page itself to a person clicking on it: a click
// there adds text, as on paper, instead of selecting the scan.
const backgroundShare = 0.8

export function isBackground(p: Picture, page: { w: number; h: number }) {
  const [x0, y0, x1, y1] = shownBox(p)
  const w = Math.min(x1, page.w) - Math.max(x0, 0)
  const h = Math.min(y1, page.h) - Math.max(y0, 0)
  return w > 0 && h > 0 && (w * h) / (page.w * page.h) >= backgroundShare
}

// pictureAt is the picture a click at pt selects: the topmost (drawn
// last) whose shown box holds the point, backgrounds left out. Its number
// is the picture's in the listing (1-based, as the edits take it).
export function pictureAt(pics: Picture[], pt: [number, number], page: { w: number; h: number }): Picture | null {
  for (let i = pics.length - 1; i >= 0; i--) {
    const p = pics[i]
    if (isBackground(p, page)) continue
    const [x0, y0, x1, y1] = shownBox(p)
    if (pt[0] >= x0 && pt[0] <= x1 && pt[1] >= y0 && pt[1] <= y1) return p
  }
  return null
}

// Corner is one of the four handles of a selected picture.
export type Corner = 'nw' | 'ne' | 'sw' | 'se'

// The smallest a picture is made by its handles, in points.
export const minSide = 8

// dragged is the box after a drag of (dx, dy) points: the whole box for a
// move, or one corner, the opposite corner staying. keep holds the box's
// shape (a picture's corners keep it, as in every editor; a crop's do
// not). within, when given, bounds a crop: what shows can only be made
// smaller than the whole picture.
export function dragged(b: Box, dx: number, dy: number, corner: Corner | null, keep: boolean, within?: Box): Box {
  if (!corner) return [b[0] + dx, b[1] + dy, b[2] + dx, b[3] + dy]
  const left = corner === 'nw' || corner === 'sw'
  const top = corner === 'nw' || corner === 'ne'
  // The fixed corner and the moving one.
  const fx = left ? b[2] : b[0], fy = top ? b[3] : b[1]
  let mx = (left ? b[0] : b[2]) + dx, my = (top ? b[1] : b[3]) + dy
  if (within) {
    mx = Math.min(Math.max(mx, within[0]), within[2])
    my = Math.min(Math.max(my, within[1]), within[3])
  }
  let w = Math.max(minSide, left ? fx - mx : mx - fx)
  let h = Math.max(minSide, top ? fy - my : my - fy)
  if (keep) {
    // The side that changed more leads; the other follows the shape.
    const w0 = Math.max(1e-6, b[2] - b[0]), h0 = Math.max(1e-6, b[3] - b[1])
    const k = Math.max(minSide / Math.min(w0, h0), Math.abs(w / w0 - 1) >= Math.abs(h / h0 - 1) ? w / w0 : h / h0)
    w = w0 * k
    h = h0 * k
  }
  const x0 = left ? fx - w : fx, y0 = top ? fy - h : fy
  return [x0, y0, x0 + w, y0 + h]
}

// placement turns a change of what shows (from -> to: a move or a resize
// of the shown box) into the picture's whole new box, what the server's
// move takes: the same scale and shift applied to the whole box, so a
// cropped picture keeps its crop.
export function placement(whole: Box, from: Box, to: Box): Box {
  const sx = (to[2] - to[0]) / Math.max(1e-6, from[2] - from[0])
  const sy = (to[3] - to[1]) / Math.max(1e-6, from[3] - from[1])
  const x = (v: number) => to[0] + (v - from[0]) * sx
  const y = (v: number) => to[1] + (v - from[1]) * sy
  return [x(whole[0]), y(whole[1]), x(whole[2]), y(whole[3])]
}

// same says whether two boxes are the same to a hundredth of a point
// (a drag that ended where it began changes nothing).
export const same = (a: Box, b: Box) => a.every((v, i) => Math.abs(v - b[i]) < 0.01)

// TextStyle is how new text is set: one of the engine's standard
// families, size, weight, slant and colour (#rrggbb).
export type TextStyle = { font: 'helvetica' | 'times' | 'courier'; size: number; bold: boolean; italic: boolean; color: string }

// familyOf maps a PDF font's name to the standard family that looks most
// like it: serif faces to Times, fixed-width ones to Courier, the rest to
// Helvetica.
export function familyOf(baseFont: string): TextStyle['font'] {
  const n = baseFont.replace(/^[A-Z]{6}\+/, '').toLowerCase()
  if (/courier|mono|consol|code|typewriter|menlo|cmtt|lmmono|inconsolata/.test(n)) return 'courier'
  if (/sans|helvet|arial|verdana|tahoma|calibri|segoe|roboto|inter|gothic|frutiger|myriad|futura|univers|lato|avenir/.test(n)) return 'helvetica'
  if (/times|roman|serif|georgia|garamond|minion|palatino|antiqua|cambria|baskerville|caslon|cmr|lmroman|charter|utopia|bodoni|didot|nimbusrom|libertin|stix|cmbx|cmti/.test(n)) return 'times'
  return 'helvetica'
}

// A new text's size is kept to what a page's body and headings use.
const sizes = { min: 6, max: 36, plain: 11 }

// styleNear is how text added at pt should look: like the page's text
// nearest to it (its largest line kind by letters, so a block's body and
// not a word in bold), or plain 11-point Helvetica on a page with none.
// The nearest block counts its distance from the point to its box, rows
// above and below weighing as much as beside.
export function styleNear(blocks: TextBlock[], pt: [number, number]): TextStyle {
  let best: TextBlock | null = null
  let bestD = Infinity
  for (const b of blocks) {
    if (b.invisible || b.lines.length === 0) continue
    const dx = Math.max(b.ink[0] - pt[0], 0, pt[0] - b.ink[2])
    const dy = Math.max(b.ink[1] - pt[1], 0, pt[1] - b.ink[3])
    const d = Math.hypot(dx, dy)
    if (d < bestD) { best = b; bestD = d }
  }
  if (!best) return { font: 'helvetica', size: sizes.plain, bold: false, italic: false, color: '#000000' }
  // The line style holding most of the block's letters.
  const count = new Map<string, { n: number; line: TextLine }>()
  for (const l of best.lines) {
    const k = [l.baseFont, l.size.toFixed(1), l.bold, l.italic, l.color.join()].join('|')
    const c = count.get(k)
    count.set(k, { n: (c?.n ?? 0) + l.text.length, line: c?.line ?? l })
  }
  const line = [...count.values()].sort((a, b) => b.n - a.n)[0].line
  const hex = (c: number) => Math.round(Math.min(1, Math.max(0, c)) * 255).toString(16).padStart(2, '0')
  return {
    font: familyOf(line.baseFont || line.font),
    size: Math.round(Math.min(sizes.max, Math.max(sizes.min, line.size)) * 2) / 2,
    bold: line.bold,
    italic: line.italic,
    color: '#' + line.color.map(hex).join(''),
  }
}

// cssFamily is the browser's look-alike of a standard family, for the
// field new text is typed in on the page.
export const cssFamily: Record<TextStyle['font'], string> = {
  helvetica: 'Helvetica, Arial, "Liberation Sans", sans-serif',
  times: '"Times New Roman", Times, "Liberation Serif", serif',
  courier: '"Courier New", Courier, "Liberation Mono", monospace',
}

// wrapWidth is how wide new text at x may run before it wraps: to the
// page's right margin (as far from the edge as the text nearest to it
// keeps, at least 36 points), never under 72 points.
export function wrapWidth(x: number, pageWidth: number, blocks: TextBlock[]): number {
  const right = blocks.reduce((m, b) => (b.invisible ? m : Math.max(m, b.ink[2])), 0)
  const margin = right > 0 && right < pageWidth ? Math.max(36, pageWidth - right) : 36
  return Math.max(72, pageWidth - margin - x)
}

// newPicture finds the picture an Add a picture made: the one in after
// that has no twin (same box) in before, else the last drawn.
export function newPicture(before: Picture[], after: Picture[]): Picture | null {
  const had = (p: Picture) => before.some((q) => same(q.rect, p.rect) && q.pixels[0] === p.pixels[0] && q.pixels[1] === p.pixels[1])
  return [...after].reverse().find((p) => !had(p)) ?? after[after.length - 1] ?? null
}
