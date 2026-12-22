// The last step in the picture editor. Resize keeps the selected picture
// intact. Only an explicit size under Crop has already cut a frame to match.
// These are the engine's existing operations, with display dimensions for
// the editor's local preview (imageops/src/resize.rs and frame.rs).
import type { Op } from './api'
import type { Format, Rect } from './editState'

// A cleared field stays empty, including across tool changes and undo.
// A linked pair keeps only the side the person changed. The other side
// always follows the picture, even after turning it or moving a crop.
export type Resize =
  | { kind: 'width' | 'height' | 'percent'; value: number | null }
  | { kind: 'box'; width: number | null; height: number | null; fit: BoxFit; fill: string }
  | { kind: 'crop'; width: number; height: number }

// How a picture takes a width and height of its own: Fit keeps all of it
// and fills around it (contain), Fill covers the box and cuts the middle
// out (cover, as social sizes want), Stretch changes its shape (exact).
export type BoxFit = 'contain' | 'cover' | 'exact'

// width and height are the file's final dimensions. image is the pixel
// rectangle occupied by the picture within that file, excluding padding.
export type Size = { width: number; height: number }
export type ResizePlan = Size & { image: Rect; fill?: string; op?: Op; error?: string }

export const maxSide = (format: Format) => format === 'webp' ? 16383 : 30000
export const MAX_PERCENT = 1000

// pixelCrop clamps a rounded rectangle to the remaining pixels at the
// right and bottom edges, as imageops/src/ops.rs pixel_rect does.
export function pixelCrop(crop: Rect, w: number, h: number): Rect {
  const x = Math.min(w - 1, Math.max(0, Math.round(crop.x * w)))
  const y = Math.min(h - 1, Math.max(0, Math.round(crop.y * h)))
  return {
    x, y,
    w: Math.min(w - x, Math.max(1, Math.round(crop.w * w))),
    h: Math.min(h - y, Math.max(1, Math.round(crop.h * h))),
  }
}

// A problem leaves the natural preview in place. Save and the estimate
// both wait for valid dimensions, including the automatically linked side.
export function resizePlan(size: Resize | null, source: Size, format: Format): ResizePlan {
  const { width: w, height: h } = source
  const side = maxSide(format)
  const natural = { width: w, height: h, image: { x: 0, y: 0, w, h } }
  const invalid = (error: string) => ({ ...natural, error })
  const limit = format === 'webp' ? 'WebP allows up to 16,383 pixels per side.' : 'The maximum is 30,000 pixels per side.'
  if (!size) return format === 'webp' && Math.max(w, h) > side ? invalid(limit) : natural
  const pixel = (n: number | null): n is number => n !== null && Number.isInteger(n) && n > 0
  const rounded = (n: number) => Math.max(1, Math.round(n))
  const whole = 'Enter a whole number of pixels above zero.'
  let width: number, height: number, op: Op
  if (size.kind === 'crop' || size.kind === 'box') {
    if (!pixel(size.width) || !pixel(size.height)) return invalid(whole)
    width = size.width
    height = size.height
    if (width > side || height > side) return invalid(limit)
    if (size.kind === 'box' && size.fit === 'contain') {
      const k = Math.min(width / w, height / h)
      const iw = Math.min(width, rounded(w * k))
      const ih = Math.min(height, rounded(h * k))
      return {
        width, height, fill: size.fill,
        image: { x: Math.round((width - iw) / 2), y: Math.round((height - ih) / 2), w: iw, h: ih },
        op: { op: 'resize', fit: 'contain', width, height, fill: size.fill },
      }
    }
    if (size.kind === 'box' && size.fit === 'cover') {
      // The picture scaled to cover the box, centred; the view clips the
      // rest (imageops/src/resize.rs cuts it out before scaling).
      const k = Math.max(width / w, height / h)
      const iw = rounded(w * k)
      const ih = rounded(h * k)
      return {
        width, height,
        image: { x: Math.round((width - iw) / 2), y: Math.round((height - ih) / 2), w: iw, h: ih },
        op: { op: 'resize', fit: 'cover', width, height },
      }
    }
    op = { op: 'resize', fit: 'exact', width, height }
  } else {
    const { kind, value } = size
    let scale: number
    if (kind === 'percent') {
      if (value === null || !(value > 0 && value <= MAX_PERCENT)) return invalid('Enter a percentage above 0 and up to 1,000.')
      scale = value / 100
      op = { op: 'resize', percent: value }
    } else {
      if (!pixel(value)) return invalid(whole)
      scale = value / (kind === 'width' ? w : h)
      op = { op: 'resize', fit: 'inside', [kind]: value }
    }
    width = rounded(w * scale)
    height = rounded(h * scale)
    if (width > side || height > side) return invalid(limit)
  }
  return { width, height, image: { x: 0, y: 0, w: width, h: height }, op }
}

// An independent box keeps its other side and fit. A linked field takes
// over from any earlier sizing choice, including an exact Crop size.
export function setSide(size: Resize | null, side: 'width' | 'height', value: number | null): Resize {
  return size?.kind === 'box' ? { ...size, [side]: value } : { kind: side, value }
}

// Keep the numbers already typed beside “Resize without cropping”.
// A single side keeps the proportions. Two sides fit the whole picture.
export function resizeFromCropFields(size: Resize | null, width: number | null, height: number | null): Resize | null {
  if (width === null && height === null) return size
  if (size?.kind === 'crop' && size.width === width && size.height === height) return size
  if (width === null) return { kind: 'height', value: height }
  if (height === null) return { kind: 'width', value: width }
  return { kind: 'box', width, height, fit: 'contain', fill: size?.kind === 'box' ? size.fill : '#ffffff' }
}
