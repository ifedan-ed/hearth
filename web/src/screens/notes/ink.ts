// Stylus ink: the drawing's data and its file. An ink block is an SVG
// file beside the page (<notebook>/_resources/<id>.ink.svg): the strokes
// drawn as filled outlines, so any viewer shows them, and the raw points
// (with pen pressure) kept in the file's <metadata> as JSON, so Hearth can
// go on editing them. Outlines come from perfect-freehand (MIT), the
// library Excalidraw and tldraw draw pen strokes with.
//
// Two people inking the same block at once both keep their strokes: a
// save reads the file first and merges by stroke id (strokes are only
// ever added or erased whole), then writes.
//
// Coordinates: a drawing is w by h units, and a unit is one CSS pixel at
// the drawing's natural size, as OneNote keeps ink in page units. The
// block is shown at that size whenever the column has room for it and
// scaled down evenly (never cropped, never stretched) when it has not, so
// handwriting keeps its size beside the text at every window width: a
// wider window, a rotated tablet or a collapsed navigation never blows a
// drawing up. Every ink file Hearth or its OneNote import ever wrote is
// already in these units (w and h on the file, points from its top left
// corner), so old files are read as they are and nothing is rewritten.
import { getStroke } from 'perfect-freehand'
import { api } from '../../api/client'

export type Point = [number, number, number]
export type Stroke = { id: string; c: string; s: number; p: Point[]; hl?: boolean }
export type Ink = { v: 1; w: number; h: number; strokes: Stroke[] }

export const emptyInk = (w = 800, h = 280): Ink => ({ v: 1, w, h, strokes: [] })

// newInkWidth is a new drawing's width: the column it is drawn in, so a
// drawing started on a phone is phone-sized and one started on a page set
// to full width spans it. A floor keeps a drawing usable when it is
// started in a very narrow column.
export function newInkWidth(column: number): number {
  return Math.max(240, Math.round(column))
}

// toInk maps a pointer's position on the screen to the drawing's units:
// box is where the drawing is drawn now (its bounding box, which already
// includes any page zoom), w its width in units. Asked at every pointer
// event, so a resize or rotation between two strokes, or in the middle
// of one, maps correctly.
export function toInk(clientX: number, clientY: number, box: { left: number; top: number; width: number }, w: number): [number, number] {
  const k = w / box.width
  return [Math.round((clientX - box.left) * k * 10) / 10, Math.round((clientY - box.top) * k * 10) / 10]
}

export const inkColors = ['#1d1d1f', '#0070ad', '#c90000', '#066e03', '#7a3cc4']

export function strokeID(): string {
  const b = crypto.getRandomValues(new Uint8Array(6))
  return Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
}

// outline is a stroke's filled shape as SVG path data.
export function outline(s: Stroke, simulate: boolean): string {
  const pts = getStroke(s.p, { size: s.s, thinning: s.hl ? 0 : 0.55, smoothing: 0.5, streamline: 0.45, simulatePressure: simulate, last: true })
  if (pts.length < 2) return ''
  const r = (n: number) => Math.round(n * 10) / 10
  let d = `M${r(pts[0][0])},${r(pts[0][1])} Q`
  for (let i = 0; i < pts.length; i++) {
    const [x0, y0] = pts[i]
    const [x1, y1] = pts[(i + 1) % pts.length]
    d += `${r(x0)},${r(y0)} ${r((x0 + x1) / 2)},${r((y0 + y1) / 2)} `
  }
  return d + 'Z'
}

// simulated says whether a stroke was drawn without real pressure (a
// mouse or finger give 0.5 throughout).
export function simulated(s: Stroke): boolean {
  return s.p.every((p) => p[2] === 0.5)
}

// toSVG writes the ink file. Only numbers, colours from a fixed list and
// hex ids go in, so the text is safe as it is.
export function toSVG(ink: Ink): string {
  const meta = JSON.stringify(ink).replace(/</g, '\\u003c').replace(/&/g, '\\u0026')
  const paths = ink.strokes.map((s) => {
    const d = outline(s, simulated(s))
    const color = /^#[0-9a-f]{6}$/i.test(s.c) ? s.c : '#1d1d1f'
    return d ? `<path d="${d}" fill="${color}"${s.hl ? ' fill-opacity="0.35"' : ''}/>` : ''
  }).join('')
  return `<svg xmlns="http://www.w3.org/2000/svg" width="${ink.w}" height="${ink.h}" viewBox="0 0 ${ink.w} ${ink.h}"><metadata id="hearth-ink">${meta}</metadata>${paths}</svg>\n`
}

// fromSVG reads the strokes back from an ink file.
export function fromSVG(text: string): Ink {
  const m = /<metadata id="hearth-ink">([\s\S]*?)<\/metadata>/.exec(text)
  if (!m) return emptyInk()
  try {
    const ink = JSON.parse(m[1]) as Ink
    if (!Array.isArray(ink.strokes)) return emptyInk()
    return { v: 1, w: Number(ink.w) || 800, h: Number(ink.h) || 280, strokes: ink.strokes.filter((s) => Array.isArray(s.p)) }
  } catch {
    return emptyInk()
  }
}

// merge joins what is in the file with this tab's changes: strokes added
// here, strokes erased here, and everything others added meanwhile.
export function merge(file: Ink, mine: Ink, erased: Set<string>): Ink {
  const byId = new Map<string, Stroke>()
  for (const s of file.strokes) byId.set(s.id, s)
  for (const s of mine.strokes) byId.set(s.id, s)
  for (const id of erased) byId.delete(id)
  return { v: 1, w: Math.max(file.w, mine.w), h: Math.max(file.h, mine.h), strokes: [...byId.values()] }
}

// readInk fetches an ink file.
export async function readInk(path: string): Promise<Ink> {
  const res = await fetch('/api/v1/files/content?path=' + encodeURIComponent(path), { credentials: 'same-origin', cache: 'no-store' })
  if (!res.ok) return emptyInk()
  return fromSVG(await res.text())
}

// writeInk merges this tab's ink into the file and writes it.
export async function writeInk(path: string, mine: Ink, erased: Set<string>): Promise<Ink> {
  const merged = merge(await readInk(path), mine, erased)
  await api('PUT', '/files/content?path=' + encodeURIComponent(path) + '&overwrite=true', undefined,
    { raw: new Blob([toSVG(merged)], { type: 'image/svg+xml' }), type: 'image/svg+xml' })
  return merged
}

// erasedBy are the strokes a point (the eraser) touches.
export function erasedBy(ink: Ink, x: number, y: number, radius: number): string[] {
  const r2 = radius * radius
  return ink.strokes.filter((s) => s.p.some(([px, py]) => (px - x) ** 2 + (py - y) ** 2 <= r2 + (s.s / 2) ** 2)).map((s) => s.id)
}
