// The editor's state as plain data: one Edit describes everything done
// to the picture, history keeps every Edit for undo and redo, and recipe
// turns an Edit into the server's operations (internal/imageops), in the
// one order both the live preview and the server apply them:
//
//   turn, flip, straighten or turn by any angle, light and colour,
//   redaction, drawings, crop, watermark, resize.
//
// Light and colour come before the crop (a crop changed afterwards keeps
// them), and boxes and drawings are placed on the straightened picture,
// so moving the crop never moves them. Positions are fractions of the
// picture at that step, so an edit made on the screen's copy applies to
// the full picture unchanged.
import type { Op, Recipe } from './api'
import { pixelCrop, resizePlan, type Resize, type ResizePlan, type Size } from './resize'

export type Aspect = 'free' | 'original' | '1:1' | '4:3' | '3:2' | '16:9' | '3:4' | '2:3' | '9:16'
export const ASPECTS: Aspect[] = ['free', 'original', '1:1', '4:3', '3:2', '16:9', '3:4', '2:3', '9:16']

export type Rect = { x: number; y: number; w: number; h: number }
export type Shape =
  | { kind: 'arrow'; x1: number; y1: number; x2: number; y2: number; color: string; width: number }
  | { kind: 'box'; x: number; y: number; w: number; h: number; color: string; width: number }
  | TextShape
  | { kind: 'pen'; points: [number, number][]; color: string; width: number }

// TextShape is a text placed on the picture (the Text tool, TextTool.tsx):
// x, y is the middle of its lines, size in thousandths of the frame's
// longer side, outline a share of the size. lines is text as it is drawn,
// broken to the picture's width by the tool (textShapes.ts), which alone
// can measure letters. at says where it keeps itself until it is dragged.
export type TextShape = {
  kind: 'text'; id: string; at: 'top' | 'bottom' | null; x: number; y: number; text: string; lines: string[]
  color: string; size: number; outline: number; font: TextFont
}
// The letters a text is drawn in: the picture engine's own fonts
// (imageops/fonts), which the tool loads for the preview, with the height
// of their capitals as a share of the size.
export type TextFont = 'meme' | 'plain'
export const TEXT_FONTS: Record<TextFont, { family: string; weight: number; caps: number }> = {
  meme: { family: 'Anton, DejaVu Sans, sans-serif', weight: 400, caps: 0.86 },
  plain: { family: 'DejaVu Sans, sans-serif', weight: 700, caps: 0.73 },
}
export const LINE = 1.16 // from one line to the next, as a share of the size

export type Adjust = { exposure: number; contrast: number; highlights: number; shadows: number; saturation: number; warmth: number; sharpness: number }
export const NO_ADJUST: Adjust = { exposure: 0, contrast: 0, highlights: 0, shadows: 0, saturation: 0, warmth: 0, sharpness: 0 }

// Filters are named starting points for the same sliders (so the server
// needs nothing more, and the sliders still move from there).
export const FILTERS: Record<string, Partial<Adjust>> = {
  Vivid: { saturation: 30, contrast: 12 },
  Warm: { warmth: 35, saturation: 8 },
  Cool: { warmth: -35 },
  Bright: { exposure: 20, shadows: 25 },
  Dramatic: { contrast: 35, highlights: -30, shadows: 20 },
  Faded: { contrast: -25, saturation: -20, shadows: 30 },
  Mono: { saturation: -100, contrast: 10 },
  Sepia: { saturation: -100, warmth: 60 },
}

export type Watermark = {
  text?: string
  file?: { id: number; name: string; url: string }
  anchor: 'tl' | 'tc' | 'tr' | 'cl' | 'c' | 'cr' | 'bl' | 'bc' | 'br' | 'tile'
  size: number
  opacity: number
  color: string
}

// The formats the engine writes. The last four are for copies only
// (internal/imageops: no details or colour profile, GIF in 256 colours,
// an icon squared at 16 to 256 pixels).
export type Format = 'jpeg' | 'png' | 'webp' | 'avif' | 'gif' | 'bmp' | 'tiff' | 'ico'
export const hasQuality = (f: Format) => f === 'jpeg' || f === 'webp' || f === 'avif'
// maxKB: compress to at most this many kilobytes (the engine lowers the
// quality, then the size); null compresses by quality alone.
export type Output = { format: Format; quality: number; metadata: 'all' | 'no_location' | 'none'; maxKB: number | null }

export type Edit = {
  turns: number
  flipH: boolean
  flipV: boolean
  straighten: number
  // angle turns by any angle and keeps the corners, filled with
  // angleFill (#rrggbb or #rrggbbaa); straighten instead cuts them off.
  // The Rotate tool sets one or the other, never both.
  angle: number
  angleFill: string
  crop: Rect
  aspect: Aspect | number // A custom pixel size locks the frame to width / height.
  adjust: Adjust
  filter: string | null
  redactions: Rect[]
  shapes: Shape[]
  watermark: Watermark | null
  resize: Resize | null
  output: Output
}

export const FULL: Rect = { x: 0, y: 0, w: 1, h: 1 }

export function initialEdit(format: Format): Edit {
  return {
    turns: 0, flipH: false, flipV: false, straighten: 0, angle: 0, angleFill: '#ffffff00', crop: FULL, aspect: 'free', adjust: NO_ADJUST, filter: null,
    redactions: [], shapes: [], watermark: null, resize: null, output: { format, quality: 85, metadata: 'all', maxKB: null },
  }
}

// effectiveAdjust is the sliders plus the filter's starting point.
export function effectiveAdjust(e: Edit): Adjust {
  const f = e.filter ? FILTERS[e.filter] ?? {} : {}
  const out = { ...NO_ADJUST }
  for (const k of Object.keys(out) as (keyof Adjust)[]) {
    const lo = k === 'sharpness' ? 0 : -100
    out[k] = Math.max(lo, Math.min(100, e.adjust[k] + (f[k] ?? 0)))
  }
  return out
}

// straightenedSize mirrors imageops/src/ops.rs straightened_size: the
// largest rectangle of the same proportions inside the turned picture.
export function straightenedSize(w: number, h: number, deg: number): [number, number] {
  const t = Math.abs(deg) * Math.PI / 180
  const c = Math.cos(t)
  const s = Math.sin(t)
  const k = Math.min(w / (w * c + h * s), h / (w * s + h * c))
  return [Math.max(1, Math.round(w * k)), Math.max(1, Math.round(h * k))]
}

// turnedSize mirrors imageops/src/ops.rs angled_size: the box around the
// picture turned by deg, its corners kept.
export function turnedSize(w: number, h: number, deg: number): [number, number] {
  const t = deg * Math.PI / 180
  const c = Math.abs(Math.cos(t))
  const s = Math.abs(Math.sin(t))
  return [Math.max(1, Math.round(w * c + h * s)), Math.max(1, Math.round(w * s + h * c))]
}

// frameSize is the picture's size after turn, straighten and angle (where
// the crop, boxes and drawings are placed), for a source of w x h.
export function frameSize(e: Edit, w: number, h: number): [number, number] {
  const [tw, th] = e.turns % 2 ? [h, w] : [w, h]
  const [sw, sh] = straightenedSize(tw, th, e.straighten)
  return e.angle ? turnedSize(sw, sh, e.angle) : [sw, sh]
}

// pictureSize uses the full file's dimensions, even though the canvas
// draws a smaller copy. source is the selection before resizing.
export type PictureSize = ResizePlan & { source: Size; selection: Rect }

export function pictureSize(e: Edit, w: number, h: number): PictureSize {
  const [fw, fh] = frameSize(e, w, h)
  const crop = pixelCrop(e.crop, fw, fh)
  const source = { width: crop.w, height: crop.h }
  const selection = { x: crop.x / fw, y: crop.y / fh, w: crop.w / fw, h: crop.h / fh }
  return { ...resizePlan(e.resize, source, e.output.format), source, selection }
}

// aspectRatio is the width over height a crop must keep (null: free).
export function aspectRatio(a: Edit['aspect'], frameW: number, frameH: number): number | null {
  if (typeof a === 'number') return a
  if (a === 'free') return null
  if (a === 'original') return frameW / frameH
  const [x, y] = a.split(':').map(Number)
  return x / y
}

// fitAspect is the largest rectangle of ratio r (in pixels: width over
// height) centred in the crop, in fractions of a frameW x frameH frame.
export function fitAspect(crop: Rect, r: number, frameW: number, frameH: number): Rect {
  const cw = crop.w * frameW
  const ch = crop.h * frameH
  let w = cw
  let h = cw / r
  if (h > ch) {
    h = ch
    w = ch * r
  }
  const x = crop.x + (crop.w - w / frameW) / 2
  const y = crop.y + (crop.h - h / frameH) / 2
  return { x, y, w: w / frameW, h: h / frameH }
}

// Part is one SVG element of the drawings, as data: written out as text
// for the server's layer (overlaySvg) and drawn as elements by the editor
// (the page's Trusted Types policy allows no HTML strings), so both come
// from this one description.
export type Part = { tag: 'rect' | 'line' | 'polygon' | 'polyline' | 'text'; attrs: Record<string, string | number>; text?: string }

// shapeParts describes the drawings over a frame of w x h units (the
// straightened picture). Line widths are in thousandths of the frame's
// longer side, so they look the same on the preview and the full picture.
// Redaction boxes are not here: the server burns them into the pixels
// (redact), they are never a layer.
export function shapeParts(shapes: Shape[], w: number, h: number): Part[] {
  const u = Math.max(w, h) / 1000
  return shapes.flatMap((s): Part[] => {
    switch (s.kind) {
      case 'box':
        return [{ tag: 'rect', attrs: { x: s.x * w, y: s.y * h, width: s.w * w, height: s.h * h, fill: 'none', stroke: s.color, 'stroke-width': s.width * u, 'stroke-linejoin': 'round' } }]
      case 'arrow': {
        const [x1, y1, x2, y2] = [s.x1 * w, s.y1 * h, s.x2 * w, s.y2 * h]
        const a = Math.atan2(y2 - y1, x2 - x1)
        const head = s.width * u * 4
        const p = (da: number) => `${x2 - head * Math.cos(a + da)},${y2 - head * Math.sin(a + da)}`
        return [
          { tag: 'line', attrs: { x1, y1, x2: x2 - Math.cos(a) * head * 0.6, y2: y2 - Math.sin(a) * head * 0.6, stroke: s.color, 'stroke-width': s.width * u, 'stroke-linecap': 'round' } },
          { tag: 'polygon', attrs: { points: `${x2},${y2} ${p(0.45)} ${p(-0.45)}`, fill: s.color, stroke: s.color, 'stroke-width': s.width * u, 'stroke-linejoin': 'round' } },
        ]
      }
      case 'text': {
        const f = TEXT_FONTS[s.font]
        const px = s.size * u
        // Its outline is black, or white around dark letters.
        return s.lines.map((text, i) => ({
          tag: 'text', text, attrs: {
            x: s.x * w, y: s.y * h + ((i - (s.lines.length - 1) / 2) * LINE + f.caps / 2) * px, 'text-anchor': 'middle', 'font-family': f.family, 'font-weight': f.weight, 'font-size': px, fill: s.color,
            ...(s.outline ? { stroke: isDark(s.color) ? '#ffffff' : '#000000', 'stroke-width': s.outline * px * 2, 'stroke-linejoin': 'round', 'paint-order': 'stroke' } : {}),
          },
        }))
      }
      case 'pen':
        return [{ tag: 'polyline', attrs: { points: s.points.map(([x, y]) => `${x * w},${y * h}`).join(' '), fill: 'none', stroke: s.color, 'stroke-width': s.width * u, 'stroke-linecap': 'round', 'stroke-linejoin': 'round' } }]
    }
  })
}

// isDark is a #rrggbb colour nearer black than white, as the eye weighs it.
const isDark = (c: string) => {
  const n = parseInt(c.slice(1), 16)
  return (n >> 16) * 0.3 + ((n >> 8) & 255) * 0.59 + (n & 255) * 0.11 < 110
}

const esc = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')

// overlaySvg writes the drawings as one SVG document over a frame of
// w x h units, for the server (internal/imageops, overlay).
export function overlaySvg(shapes: Shape[], w: number, h: number): string {
  const body = shapeParts(shapes, w, h).map((p) => {
    const attrs = Object.entries(p.attrs).map(([k, v]) => ` ${k}="${esc(String(v))}"`).join('')
    return p.text === undefined ? `<${p.tag}${attrs}/>` : `<${p.tag}${attrs}>${esc(p.text)}</${p.tag}>`
  }).join('')
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${w} ${h}" preserveAspectRatio="none">${body}</svg>`
}

export const isFull = (r: Rect) => r.x <= 0 && r.y <= 0 && r.w >= 1 && r.h >= 1
const isZero = (a: Adjust) => Object.values(a).every((v) => v === 0)

// recipe turns an Edit into the server's operations for a source of
// w x h pixels (the full picture's size, for the drawings' units).
export function recipe(e: Edit, w: number, h: number): Recipe {
  const ops: Op[] = []
  if (e.turns % 4) ops.push({ op: 'rotate', turns: e.turns % 4 })
  if (e.flipH) ops.push({ op: 'flip', axis: 'h' })
  if (e.flipV) ops.push({ op: 'flip', axis: 'v' })
  if (e.straighten) ops.push({ op: 'straighten', degrees: e.straighten })
  if (e.angle) ops.push({ op: 'angle', degrees: e.angle, fill: e.angleFill })
  const a = effectiveAdjust(e)
  if (!isZero(a)) ops.push({ op: 'adjust', adjust: a })
  if (e.redactions.length) ops.push({ op: 'redact', rects: e.redactions, color: '#000000' })
  // A text without words yet draws nothing.
  const drawn = e.shapes.filter((s) => s.kind !== 'text' || s.lines.length)
  if (drawn.length) {
    const [fw, fh] = frameSize(e, w, h)
    ops.push({ op: 'overlay', layer: overlaySvg(drawn, fw, fh) })
  }
  if (!isFull(e.crop)) ops.push({ op: 'crop', ...e.crop })
  const wm = e.watermark
  if (wm && (wm.text?.trim() || wm.file)) {
    ops.push({ op: 'watermark', watermark: { anchor: wm.anchor, size: wm.size, opacity: wm.opacity, color: wm.color, ...(wm.file ? { file: wm.file.id } : { text: wm.text!.trim() }) } })
  }
  const size = pictureSize(e, w, h)
  if (size.error) throw new RangeError(size.error)
  if (size.op) ops.push(size.op)
  const o = e.output
  // An icon's size is its sides: it takes no size limit.
  const maxBytes = o.maxKB && o.maxKB > 0 && o.format !== 'ico' ? Math.round(o.maxKB * 1024) : undefined
  return { ops, output: { format: o.format, quality: o.quality, metadata: o.metadata, ...(maxBytes ? { maxBytes } : {}) } }
}

// History is undo and redo over Edits: a change made while dragging a
// slider replaces the last step instead of adding one per move.
export type History = { initial: Edit; past: Edit[]; now: Edit; future: Edit[] }

export const start = (e: Edit): History => ({ initial: e, past: [], now: e, future: [] })

export function change(h: History, patch: Partial<Edit>, merge = false): History {
  const next = { ...h.now, ...patch }
  if (merge && h.past.length) return { ...h, now: next, future: [] }
  return { ...h, past: [...h.past, h.now].slice(-100), now: next, future: [] }
}

export function undo(h: History): History {
  if (!h.past.length) return h
  return { ...h, past: h.past.slice(0, -1), now: h.past[h.past.length - 1], future: [h.now, ...h.future] }
}

export function redo(h: History): History {
  if (!h.future.length) return h
  return { ...h, past: [...h.past, h.now], now: h.future[0], future: h.future.slice(1) }
}

// Reset size can put every field back while retaining undo. Compare
// just the top-level fields, which are replaced on edit. This also
// works after the initial state drops out of the last 100 undo steps.
export function changed(h: History): boolean {
  return (Object.keys(h.initial) as (keyof Edit)[]).some((key) => h.now[key] !== h.initial[key])
}
