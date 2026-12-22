// A collage as arithmetic: the arrangements for a number of pictures,
// where each cell lies, and how a picture lies in its cell. The screen
// (Collage.tsx) and the worker that draws the saved picture
// (collage.worker.ts) both use it, so what is saved is what was shown.

export type Box = { x: number; y: number; w: number; h: number }
export type Size = { w: number; h: number }

// Layout is rows (or columns) of cells: how many in each, and how high
// (or wide) each is beside the others, all alike when sizes is left out.
export type Layout = { by: 'rows' | 'columns'; counts: number[]; sizes?: number[] }

const rows = (counts: number[], sizes?: number[]): Layout => ({ by: 'rows', counts, sizes })
const columns = (counts: number[], sizes?: number[]): Layout => ({ by: 'columns', counts, sizes })

export const MOST = 16
const LAYOUTS: Record<number, Layout[]> = {
  2: [columns([1, 1]), rows([1, 1]), columns([1, 1], [2, 1]), rows([1, 1], [2, 1])],
  3: [columns([1, 2], [2, 1]), rows([1, 2], [2, 1]), columns([1, 1, 1]), rows([1, 1, 1])],
  4: [rows([2, 2]), columns([1, 3], [2, 1]), rows([1, 3], [2, 1]), columns([1, 2, 1])],
  5: [rows([2, 3]), columns([1, 4], [2, 1]), rows([1, 4], [2, 1]), columns([2, 1, 2])],
  6: [rows([3, 3]), rows([2, 2, 2]), rows([1, 2, 3], [2, 1, 1]), columns([1, 2, 3], [2, 1, 1])],
  7: [rows([2, 3, 2]), rows([3, 4]), rows([1, 3, 3], [2, 1, 1]), columns([2, 3, 2])],
  8: [rows([3, 2, 3]), rows([4, 4]), rows([2, 2, 2, 2]), columns([1, 3, 4], [2, 1, 1])],
  9: [rows([3, 3, 3]), rows([2, 3, 4]), rows([1, 4, 4], [2, 1, 1]), columns([2, 5, 2])],
}

// even shares n pictures over lines of nearly the same length.
const even = (n: number, lines: number) => Array.from({ length: lines }, (_, i) => Math.floor((n + i) / lines))

export function layoutsFor(n: number): Layout[] {
  return LAYOUTS[n] ?? [rows(even(n, 3)), rows(even(n, 4)), columns(even(n, 3)), columns(even(n, 4))]
}

// cells are a layout's cells on a sheet of size, in its units, with a gap
// between them and around them all.
export function cells(l: Layout, { w, h }: Size, gap: number): Box[] {
  const [along, across] = l.by === 'rows' ? [h, w] : [w, h]
  const sizes = l.sizes ?? l.counts.map(() => 1)
  const total = sizes.reduce((a, b) => a + b)
  const room = along - gap * (sizes.length + 1)
  let at = gap
  return l.counts.flatMap((n, i) => {
    const deep = room * sizes[i] / total
    const wide = (across - gap * (n + 1)) / n
    const line = Array.from({ length: n }, (_, k): Box => {
      const from = gap + k * (wide + gap)
      return l.by === 'rows' ? { x: from, y: at, w: wide, h: deep } : { x: at, y: from, w: deep, h: wide }
    })
    at += deep + gap
    return line
  })
}

// View is the part of a picture its cell shows: how much larger than
// just filling the cell, and which part of what sticks out is shown, 0
// the left (top) to 1 the right (bottom).
export type View = { zoom: number; x: number; y: number }
export const MIDDLE: View = { zoom: 1, x: 0.5, y: 0.5 }
export const ZOOM = 4

const clamp = (v: number) => Math.min(1, Math.max(0, v))

// placed is where the whole picture lies, from its cell's corner.
export function placed(pic: Size, cell: Size, v: View): Box {
  const k = Math.max(cell.w / pic.w, cell.h / pic.h) * v.zoom
  const [w, h] = [pic.w * k, pic.h * k]
  return { x: -(w - cell.w) * v.x, y: -(h - cell.h) * v.y, w, h }
}

// pan moves the picture in its cell by dx, dy (the cell's units).
export function pan(pic: Size, cell: Size, v: View, dx: number, dy: number): View {
  const p = placed(pic, cell, v)
  const by = (at: number, d: number, out: number) => (out > 0.5 ? clamp(at - d / out) : at)
  return { ...v, x: by(v.x, dx, p.w - cell.w), y: by(v.y, dy, p.h - cell.h) }
}

// zoomed changes the zoom and keeps what is in the middle of the cell.
export function zoomed(pic: Size, cell: Size, v: View, zoom: number): View {
  const next = { ...v, zoom: Math.min(ZOOM, Math.max(1, zoom)) }
  const [a, b] = [placed(pic, cell, v), placed(pic, cell, next)]
  const keep = (from: number, was: number, is: number, side: number) => {
    const middle = (side / 2 - from) / was
    return is - side > 0.5 ? clamp((middle * is - side / 2) / (is - side)) : 0.5
  }
  return { ...next, x: keep(a.x, a.w, b.w, cell.w), y: keep(a.y, a.h, b.h, cell.h) }
}

export function swapped<T>(list: T[], a: number, b: number): T[] {
  const next = [...list]
  ;[next[a], next[b]] = [next[b], next[a]]
  return next
}

// The shapes a collage is made in, and the pixels it is saved at: within
// what an iPhone's canvas holds (16.7 million pixels).
export type Shape = 'square' | 'portrait' | 'landscape'
export const SHAPES: Record<Shape, Size> = { square: { w: 3000, h: 3000 }, portrait: { w: 2400, h: 3000 }, landscape: { w: 3000, h: 2250 } }

// What the worker is told: the sheet, and each picture's address, cell
// and view. round is the corners' radius.
export type Job = Size & { background: string; round: number; pictures: { url: string; cell: Box; view: View }[] }
