// The batch dialog's settings as plain data, and how they become the
// server's request (internal/pictures, BatchRequest) and the recipe the
// size estimate renders. Kept apart from the dialog so the rules (which
// size mode sends what, when a batch must save copies, what a preset
// sets) are tested without a browser.
import { SIZE_PRESETS, type BatchRequest, type Op, type Recipe } from './api'

// Convert also compresses: its format "Same" keeps each picture's own.
export type Action = 'resize' | 'convert' | 'frame' | 'watermark' | 'rotate' | 'strip'
export type SizeMode = 'long' | 'box' | 'percent'
export type Fit = 'inside' | 'contain' | 'cover' | 'exact'
export type Format = 'jpeg' | 'png' | 'webp' | 'avif' | 'gif' | 'bmp' | 'tiff' | 'ico'
export type Anchor = 'tl' | 'tc' | 'tr' | 'cl' | 'c' | 'cr' | 'bl' | 'bc' | 'br'
export type Meta = 'all' | 'no_location' | 'none'

export type Form = {
  action: Action
  // Resize
  mode: SizeMode
  long: number
  width: number | null
  height: number | null
  fit: Fit
  position: Anchor
  percent: number
  noEnlarge: boolean
  sharpen: boolean
  // Convert and compress: by quality, or to a file size (also offered
  // with Resize)
  bySize: boolean
  maxKB: number | null
  quality: number
  // Format ("" keeps each picture's own), colours, details, saving
  format: Format | ''
  srgb: boolean
  metadata: Meta
  copy: boolean
  // The colour around a picture (fit and pad, frame): #rrggbb, or
  // #ffffff00 for transparent
  fill: string
  // Frame: pad to a ratio ("" none) and a border (percent of the shorter
  // side, 0 none)
  ratio: '' | '1:1' | '4:5' | '3:2' | '4:3' | '16:9' | '9:16'
  border: number
  // Turn: by quarter turns, or by any angle with the corners kept in
  // fill (angle 0 is not complete)
  turnBy: 'quarter' | 'angle'
  angle: number
  // Turn, watermark, remove details
  turns: number
  text: string
  markFile: { id: number; name: string } | null
  markAnchor: Anchor | 'tile'
  markSize: number
  markOpacity: number
  strip: 'no_location' | 'none'
}

export const initialForm: Form = {
  action: 'resize', mode: 'long', long: 1920, width: null, height: null, fit: 'inside', position: 'c', percent: 50,
  noEnlarge: true, sharpen: true, bySize: false, maxKB: null, quality: 82, format: '', srgb: false, metadata: 'all',
  copy: true, fill: '#ffffff', ratio: '', border: 0, turnBy: 'quarter', angle: 15, turns: 1, text: '', markFile: null, markAnchor: 'br', markSize: 0.3, markOpacity: 0.7,
  strip: 'no_location',
}

// Presets: the sizes people send pictures at most. Each sets the longest
// side and what suits where the picture goes: sRGB, as browsers and mail
// assume it, and the place removed from pictures that leave the server.
export type Preset = { id: string; label: string; patch: Partial<Form> }
// The social, screen and print sizes (api.ts, SIZE_PRESETS) fill their box, the
// middle kept, as the editor's Resize does.
export const PRESETS: Preset[] = [
  { id: 'web', label: 'Web 1920', patch: { mode: 'long', long: 1920, quality: 82, srgb: true, metadata: 'no_location', sharpen: true, noEnlarge: true } },
  { id: 'email', label: 'Email 1280', patch: { mode: 'long', long: 1280, quality: 78, srgb: true, metadata: 'no_location', sharpen: true, noEnlarge: true } },
  { id: 'thumb', label: 'Thumbnail 400', patch: { mode: 'long', long: 400, quality: 80, srgb: true, metadata: 'none', sharpen: true, noEnlarge: true } },
  ...SIZE_PRESETS.map((p) => ({ id: p.id, label: `${p.label} · ${p.width} × ${p.height}`, patch: { mode: 'box' as const, width: p.width, height: p.height, fit: 'cover' as const, position: 'c' as const } })),
]

// activePreset is the preset the form matches, if any.
export function activePreset(f: Form): string | null {
  for (const p of PRESETS) {
    if (Object.entries(p.patch).every(([k, v]) => f[k as keyof Form] === v)) return p.id
  }
  return null
}

// resizeOp is the resize the form asks for, or null when the sizes given
// are not usable yet (an empty field while typing).
export function resizeOp(f: Form): Op | null {
  const common = { op: 'resize' as const, ...(f.noEnlarge ? { noEnlarge: true } : {}), ...(f.sharpen ? { sharpen: true } : {}) }
  const ok = (n: number | null): n is number => n !== null && Number.isFinite(n) && n >= 1 && n <= 30000
  switch (f.mode) {
    case 'long':
      return ok(f.long) ? { ...common, longSide: Math.round(f.long) } : null
    case 'percent':
      return f.percent > 0 && f.percent <= 1000 ? { ...common, percent: f.percent } : null
    case 'box': {
      const w = ok(f.width) ? Math.round(f.width) : 0
      const h = ok(f.height) ? Math.round(f.height) : 0
      if (f.fit !== 'inside') {
        if (!w || !h) return null
        const placed = f.fit === 'cover' || f.fit === 'contain'
        return { ...common, width: w, height: h, fit: f.fit, ...(placed && f.position !== 'c' ? { position: f.position } : {}), ...(f.fit === 'contain' ? { fill: f.fill } : {}) }
      }
      if (!w && !h) return null
      return { ...common, ...(w ? { width: w } : {}), ...(h ? { height: h } : {}), fit: 'inside' }
    }
  }
}

// convertsFormat says whether the batch changes the pictures' format,
// which only copies can do (a version keeps its file's kind).
export const convertsFormat = (f: Form) => (f.action === 'resize' || f.action === 'convert') && f.format !== ''

// The output options an action uses.
export const usesOutput = (f: Form) => f.action === 'resize' || f.action === 'convert'

// maxBytes is the size limit asked for, in bytes (0: none).
function maxBytes(f: Form): number {
  // An icon's size is its sides.
  if (f.format === 'ico') return 0
  const limited = f.action === 'convert' ? f.bySize : f.action === 'resize'
  return limited && f.maxKB && f.maxKB > 0 ? Math.round(f.maxKB * 1024) : 0
}

// request builds the batch request; null when the form is not complete.
export function request(f: Form, files: number[]): BatchRequest | null {
  const req: BatchRequest = { files, ops: [], copy: convertsFormat(f) ? true : f.copy }
  switch (f.action) {
    case 'resize': {
      const op = resizeOp(f)
      if (!op) return null
      req.ops = [op]
      break
    }
    case 'convert':
      if (f.bySize && f.format !== 'ico' && !maxBytes(f)) return null
      break
    case 'rotate':
      if (f.turnBy === 'angle') {
        if (!(Number.isFinite(f.angle) && f.angle !== 0 && Math.abs(f.angle) <= 180)) return null
        req.ops = [{ op: 'angle', degrees: f.angle, fill: f.fill }]
      } else req.ops = [{ op: 'rotate', turns: f.turns }]
      return req
    case 'watermark': {
      const mark = { anchor: f.markAnchor, size: f.markSize, opacity: f.markOpacity }
      if (f.markFile) req.ops = [{ op: 'watermark', watermark: { ...mark, file: f.markFile.id } }]
      else if (f.text.trim()) req.ops = [{ op: 'watermark', watermark: { ...mark, text: f.text.trim(), color: '#ffffff' } }]
      else return null
      return req
    }
    case 'frame': {
      const ops: Op[] = []
      if (f.ratio) {
        const [rw, rh] = f.ratio.split(':').map(Number)
        ops.push({ op: 'pad', ratioW: rw, ratioH: rh, fill: f.fill })
      }
      if (f.border > 0) ops.push({ op: 'border', border: f.border / 100, fill: f.fill })
      if (!ops.length) return null
      req.ops = ops
      return req
    }
    case 'strip':
      req.metadata = f.strip
      return req
  }
  if (usesOutput(f)) {
    if (f.format) req.format = f.format
    if (!['png', 'gif', 'bmp', 'tiff', 'ico'].includes(f.format)) req.quality = f.quality
    if (f.srgb) req.srgb = true
    if (f.metadata !== 'all') req.metadata = f.metadata
    const mb = maxBytes(f)
    if (mb) req.maxBytes = mb
  }
  return req
}

// estimateRecipe is what the size estimate renders for one picture of
// the batch (own: that picture's format, null when the engine cannot
// write it, in which case JPEG stands in).
export function estimateRecipe(req: BatchRequest, own: Format | null): Recipe {
  return {
    ops: req.ops ?? [],
    output: {
      format: (req.format as Format | undefined) ?? own ?? 'jpeg',
      quality: req.quality ?? 85,
      metadata: req.metadata ?? 'all',
      ...(req.srgb ? { srgb: true } : {}),
      ...(req.maxBytes ? { maxBytes: req.maxBytes } : {}),
    },
  }
}
