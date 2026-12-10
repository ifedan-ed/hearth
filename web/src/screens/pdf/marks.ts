// Fill & Sign's marks: a tick, a cross or a dot put anywhere on a page,
// for a box the form prints but holds no field for (Maintainer, 2026-12-08:
// "no option to add checkboxes for special cases"). A mark is drawn here
// as a picture with a clear background and placed on Done with the same
// change as a signature (internal/pdfops add_image), so it is page
// content every reader shows, and it can be moved, resized and removed
// until then.
import type { Box } from './viewer'

export type MarkKind = 'tick' | 'cross' | 'dot'

// Mark is one mark waiting for Done: where it is (points from the page's
// top-left corner) and which.
export type Mark = { key: string; kind: MarkKind; page: number; box: Box }

// markKinds are the marks offered, in the guide's order: each with its
// name on the page and the label and icon of the button that adds it.
export const markKinds: { kind: MarkKind; name: string; label: string; icon: 'check' | 'x' | 'dot' }[] = [
  { kind: 'tick', name: 'Tick', label: 'Add a tick', icon: 'check' },
  { kind: 'cross', name: 'Cross', label: 'Add a cross', icon: 'x' },
  { kind: 'dot', name: 'Dot', label: 'Add a dot', icon: 'dot' },
]

// The size a new mark gets, in points: that of a form's usual tick box.
export const MARK_SIZE = 12

// markAt is a new mark's box, centred on a point of a page and kept on
// it (w and h: the page's size in points).
export function markAt(x: number, y: number, w: number, h: number, size = MARK_SIZE): Box {
  const half = size / 2
  const cx = Math.min(Math.max(x, half), w - half), cy = Math.min(Math.max(y, half), h - half)
  return [cx - half, cy - half, cx + half, cy + half]
}

// strokes is a mark's drawing in a unit square (0 to 1, from the top
// left): lines drawn with round ends, or the dot's centre and radius.
export function strokes(kind: MarkKind): { lines: [number, number][][]; dot?: { r: number } } {
  if (kind === 'tick') return { lines: [[[0.14, 0.55], [0.4, 0.8], [0.88, 0.2]]] }
  if (kind === 'cross') return { lines: [[[0.18, 0.18], [0.82, 0.82]], [[0.82, 0.18], [0.18, 0.82]]] }
  return { lines: [], dot: { r: 0.3 } }
}

// The picture's side in pixels: sharp when printed at a box's size (12
// points at 256 pixels is over 1,500 dots an inch) and still small.
const SIDE = 256

// markPicture draws a mark as a PNG with a clear background, in black
// (the ink of what is filled in on paper): its data address, for the
// preview and, without its prefix, for add_image.
export function markPicture(kind: MarkKind): string {
  const c = document.createElement('canvas')
  c.width = c.height = SIDE
  const g = c.getContext('2d')
  if (!g) return ''
  g.fillStyle = g.strokeStyle = '#000'
  g.lineWidth = SIDE * 0.13
  g.lineCap = g.lineJoin = 'round'
  const s = strokes(kind)
  for (const line of s.lines) {
    g.beginPath()
    line.forEach(([x, y], i) => (i ? g.lineTo(x * SIDE, y * SIDE) : g.moveTo(x * SIDE, y * SIDE)))
    g.stroke()
  }
  if (s.dot) {
    g.beginPath()
    g.arc(SIDE / 2, SIDE / 2, s.dot.r * SIDE, 0, Math.PI * 2)
    g.fill()
  }
  return c.toDataURL('image/png')
}

// clearOf moves a new mark's box to the right, a mark and a gap at a
// time, until it lies on no other mark of the page (wrapping to the next
// row at the page's edge, w points wide), so marks added one after
// another never hide each other and each can be taken. gap is in points:
// the caller gives room for the picked mark's resize handle (44 screen
// pixels on a touch screen, many points on a phone's small page).
export function clearOf(box: Box, page: number, marks: Mark[], w: number, gap = (box[2] - box[0]) / 2): Box {
  const size = box[2] - box[0]
  const step = size + gap
  const near = (b: Box) => [b[0] - gap / 2, b[1] - gap / 2, b[2] + gap / 2, b[3] + gap / 2]
  const overlaps = (b: Box) => marks.some((m) => {
    const [x0, y0, x1, y1] = near(m.box)
    return m.page === page && b[0] < x1 && x0 < b[2] && b[1] < y1 && y0 < b[3]
  })
  let b = box
  for (let i = 0; i < 200 && overlaps(b); i++) {
    b = b[2] + step <= w ? [b[0] + step, b[1], b[2] + step, b[3]] : [0, b[1] + step, size, b[3] + step]
  }
  return b
}
