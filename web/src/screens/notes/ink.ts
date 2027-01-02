// Stylus ink: the drawing's data and its file. An ink block is an SVG
// file beside the page (<notebook>/_resources/<id>.ink.svg): the strokes
// drawn as filled outlines, so any viewer shows them, and the raw points
// (with pen pressure) kept in the file's <metadata> as JSON, so Hearth can
// go on editing them. Outlines come from perfect-freehand (MIT), the
// library Excalidraw and tldraw draw pen strokes with.
//
// This module is the format and the drawing of strokes, which a page that
// only shows ink needs; the tools that change a drawing (pen, eraser,
// lasso, undo) are in ink/ and load when a drawing can be edited.
//
// A stroke is never changed in place: erasing part of one, or moving it,
// takes it away and adds new strokes with new ids. So two people inking
// the same block at once both keep their work: a save reads the file
// first and merges by stroke id (the strokes this tab added, less the
// ones it took away), then writes.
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
import { api, ApiError } from '../../api/client'
import { on, onCatchUp } from '../../lib/events'

// Point is x and y in the drawing's units and the pen's pressure (0 to 1;
// 0.5 throughout when the pointer has none: a mouse or a finger).
export type Point = [number, number, number]
// Stroke: its id (12 hex digits), colour (#rrggbb), width in units, the
// points as drawn, and hl for a highlighter's (drawn see-through, under
// the pen's).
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

// The pens' and highlighters' colours and widths: fixed lists, so a file
// only ever holds colours the page can show in both themes.
export const inkColors = ['#1d1d1f', '#0070ad', '#c90000', '#066e03', '#7a3cc4']
export const inkColorNames = ['Black', 'Blue', 'Red', 'Green', 'Purple']
export const highlightColors = ['#ffd400', '#7bd148', '#ff7eb6', '#5ec8ff', '#ffa14a']
export const highlightColorNames = ['Yellow', 'Green', 'Pink', 'Blue', 'Orange']
export const penWidths = [1.5, 3, 5]
export const highlightWidths = [12, 18, 28]
export const widthNames = ['Thin', 'Medium', 'Thick']

export function strokeID(): string {
  const b = crypto.getRandomValues(new Uint8Array(6))
  return Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
}

// outlinePoints is a stroke's filled shape as a polygon, by the pen it
// was drawn with (the look Saber's pens have, learnt by using it, built
// on perfect-freehand's outline):
//   - a pen with real pressure: the pressure thins and swells the line
//     (a light touch still leaves a line), short tapers at both ends;
//   - a finger or a mouse (simulate): pressure from the hand's speed, so
//     a quick stroke is a little thinner than a slow one (never under
//     about three quarters of the width), and both ends taper to a point over a few
//     widths instead of ending in a round blob;
//   - a highlighter: an even width, round ends, see-through.
// live is the stroke still being drawn: its end is left open (no taper
// yet), as more points come; the taper appears when the pen lifts.
export function outlinePoints(s: Stroke, simulate: boolean, live = false): number[][] {
  const common = { smoothing: 0.62, streamline: 0.5, last: !live }
  if (s.hl) return getStroke(s.p, { ...common, size: s.s, thinning: 0, streamline: 0.6, simulatePressure: false })
  // perfect-freehand's width runs from size x (1 - thinning) at no
  // pressure to size x (1 + thinning) at full pressure.
  if (simulate) {
    // A finger or mouse: speed thins the line only a little, from 1.1
    // times the chosen width at a slow hand to about 0.74 of it at an
    // ordinary or fast one (never a hairline: the floor is well above
    // 60%), so its weight is about a pen's at the same width (a pen at
    // its usual pressure draws about 0.8 of it).
    const thinning = 0.2
    return getStroke(s.p, {
      ...common, size: s.s * 0.92, thinning, simulatePressure: true,
      start: { taper: s.s * 3, easing: (t) => t * (2 - t) },
      end: { taper: live ? 0 : s.s * 5, easing: (t) => t * (2 - t) },
    })
  }
  // A pen: the strongest line is 1.2 times the chosen width and an
  // average one about its width, never a line twice as thick as chosen.
  const thinning = 0.65
  return getStroke(s.p, {
    ...common, size: (s.s * 1.2) / (1 + thinning), thinning, simulatePressure: false,
    start: { taper: s.s * 1.5 },
    end: { taper: live ? 0 : s.s * 2.5 },
  })
}

// outline is outlinePoints as SVG path data: quadratic curves through the
// polygon's midpoints, so the edge is smooth at any zoom (the drawing is
// SVG: vectors, never a picture scaled up).
export function outline(s: Stroke, simulate: boolean, live = false): string {
  const pts = outlinePoints(s, simulate, live)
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

// dark says whether a colour is so dark that it is drawn light on a dark
// page, as text is: the pens' black, and the black or near-black ink of
// imported OneNote drawings. The file keeps the colour as drawn.
export function dark(c: string): boolean {
  const m = /^#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})$/i.exec(c)
  if (!m) return false
  // Every channel low: black and dark greys, never a deep red or blue,
  // which read on a dark page as they are.
  return Math.max(...[m[1], m[2], m[3]].map((x) => parseInt(x, 16))) < 0x50
}

// The outlines of strokes already drawn, by what makes them: strokes are
// never changed in place, so a stroke's id with its point count, width
// and kind names one outline for good. Kept for the strokes on screen, so
// a page with thousands of strokes computes each outline once, not on
// every change of its drawing (a reload after a save makes new objects of
// the same strokes).
const outlines = new Map<string, string>()

// cachedOutline is outline for a stroke that is drawn and will not change.
export function cachedOutline(s: Stroke): string {
  const key = `${s.id}:${s.p.length}:${s.s}:${s.hl ? 1 : 0}`
  let d = outlines.get(key)
  if (d === undefined) {
    d = outline(s, simulated(s))
    // A bound on what is kept: a long session of drawing and erasing
    // makes many strokes that are gone again.
    if (outlines.size > 20_000) outlines.clear()
    outlines.set(key, d)
  }
  return d
}

// toSVG writes the ink file. Only numbers, colours from a fixed list and
// hex ids go in, so the text is safe as it is.
export function toSVG(ink: Ink): string {
  const meta = JSON.stringify(ink).replace(/</g, '\\u003c').replace(/&/g, '\\u0026')
  // Highlighters first, so the pen's lines lie over them in any viewer.
  const ordered = [...ink.strokes.filter((s) => s.hl), ...ink.strokes.filter((s) => !s.hl)]
  const paths = ordered.map((s) => {
    const d = cachedOutline(s)
    const color = /^#[0-9a-f]{6}$/i.test(s.c) ? s.c : '#1d1d1f'
    return d ? `<path d="${d}" fill="${color}"${s.hl ? ' fill-opacity="0.35"' : ''}/>` : ''
  }).join('')
  return `<svg xmlns="http://www.w3.org/2000/svg" width="${ink.w}" height="${ink.h}" viewBox="0 0 ${ink.w} ${ink.h}"><metadata id="hearth-ink">${meta}</metadata>${paths}</svg>\n`
}

// emptyInkFile is a new drawing's file (no strokes yet).
export const emptyInkFile = (w: number) => toSVG(emptyInk(w))

// Keep as much as possible for display. Saving requires the complete
// drawing, since dropping unreadable strokes would change the file.
function decode(text: string, saving: boolean): Ink | null {
  const m = /<metadata id="hearth-ink">([\s\S]*?)<\/metadata>/.exec(text)
  if (!m) return null
  try {
    const ink = JSON.parse(m[1]) as Ink
    if (!Array.isArray(ink.strokes)) return null
    const ok = (s: Stroke) => Array.isArray(s.p) && s.p.every((p) => Array.isArray(p) && p.length === 3 && p.every((n) => typeof n === 'number' && Number.isFinite(n)))
    const strokes = ink.strokes.filter(ok)
    if (saving && (ink.v !== 1 || strokes.length !== ink.strokes.length || !strokes.every(s => typeof s.id === 'string' && s.id) ||
        new Set(strokes.map(s => s.id)).size !== strokes.length)) return null
    return { v: 1, w: Number(ink.w) || 800, h: Number(ink.h) || 280, strokes }
  } catch {
    return null
  }
}

// fromSVG shows the readable strokes even if a point is damaged.
export function fromSVG(text: string): Ink {
  return decode(text, false) ?? emptyInk()
}

// merge joins what is in the file with this tab's changes since its last
// save: the strokes it added (by id: their content is this tab's) and the
// ones it took away. Everything else is the file's, so strokes others
// added meanwhile stay, and a stroke another person erased is not brought
// back by this tab still showing it.
export function merge(file: Ink, mine: Ink, added: Set<string>, erased: Set<string>): Ink {
  const byId = new Map<string, Stroke>()
  for (const s of file.strokes) byId.set(s.id, s)
  for (const s of mine.strokes) if (added.has(s.id)) byId.set(s.id, s)
  for (const id of erased) byId.delete(id)
  return { v: 1, w: Math.max(file.w, mine.w), h: Math.max(file.h, mine.h), strokes: [...byId.values()] }
}

// Fetch the bytes and the version that goes with them in one request.
const fetchInk = (path: string) => fetch('/api/v1/files/content?path=' + encodeURIComponent(path), { credentials: 'same-origin', cache: 'no-store' })

// A drawing that could not be read is the one before, for a refresh, and
// null without one: never an empty one, which says the strokes are gone.
export async function readInk<P extends Ink | null = null>(path: string, previous: P = null as P): Promise<Ink | P> {
  try {
    const res = await fetchInk(path)
    if (res.status === 200) return decode(await res.text(), false) ?? previous
  } catch { /* the next file event or reconnection refreshes it */ }
  return previous
}

// Refresh an open drawing on a change and when the stream catches up
// after a gap. Older servers send a name without a version.
export function followInk(path: string, refresh: (etag?: string) => void) {
  const name = path.split('/').pop()
  const off = on('files', (d: { name?: string; etag?: string }) => {
    if (d.name === name) refresh(d.etag)
  })
  const back = onCatchUp(() => refresh())
  return () => { off(); back() }
}

// Write only against the version read for this merge. On a confirmed
// conflict merge the same immutable stroke changes into the newer file.
// Leave a failed or repeatedly contested save in the local pending set.
export async function writeInk(path: string, mine: Ink, added: Set<string>, erased: Set<string>): Promise<{ ink: Ink; etag: string }> {
  for (let attempt = 0; ; attempt++) {
    const res = await fetchInk(path)
    // Require one concrete file version, never a wildcard. A weak tag
    // (W/"…") is a compressing proxy's mark on that same version, so its
    // bare form is what the save must still find.
    const etag = res.headers.get('ETag')?.replace(/^W\//, '')
    if (res.status !== 200 || !etag || !/^"[^"*]+"$/.test(etag)) throw new Error('The saved drawing could not be read')
    const file = decode(await res.text(), true)
    if (!file) throw new Error('The saved drawing could not be read')
    const merged = merge(file, mine, added, erased)
    try {
      const saved = await api<{ etag: string }>('PUT', '/files/content?path=' + encodeURIComponent(path) + '&overwrite=true', undefined,
        { raw: new Blob([toSVG(merged)], { type: 'image/svg+xml' }), type: 'image/svg+xml', headers: { 'If-Match': etag } })
      return { ink: merged, etag: saved.etag }
    } catch (e) {
      if (!(e instanceof ApiError) || e.status !== 412 || attempt >= 2) throw e
    }
  }
}
