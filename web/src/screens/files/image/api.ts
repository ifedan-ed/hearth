// The picture tools' API (internal/httpapi/pictures.go), as the viewer,
// the editor, the SVG code view and the batch dialog use it.
import { api, type Schemas } from '../../../api/client'
import type { Item } from '../fapi'

export type PictureInfo = Schemas['PictureInfo']
export type Recipe = Schemas['Recipe']
export type Op = Schemas['Op']
export type BatchState = Schemas['BatchState']
export type BatchRequest = Schemas['BatchRequest']

export const picturesApi = {
  info: (id: number) => api<PictureInfo>('GET', `/pictures/${id}`),
  edit: (id: number, etag: string, recipe: Recipe, save: { copy: boolean; name?: string }) =>
    api<Item>('POST', `/pictures/${id}/edit`, { etag, recipe, save }),
  estimate: (id: number, recipe: Recipe) => api<Schemas['Estimate']>('POST', `/pictures/${id}/estimate`, { recipe }),
  strip: (id: number, etag: string, what: 'location' | 'all') => api<Item>('POST', `/pictures/${id}/strip`, { etag, what }),
  cleanText: (text: string) => api<Schemas['SvgCleanOutputBody']>('POST', '/pictures/svg/clean', { text }),
  cleanFile: (id: number, etag: string) => api<Schemas['SvgCleanFileOutputBody']>('POST', `/pictures/${id}/svg/clean`, { etag }),
  exportSvg: (id: number, width: number, format: 'png' | 'jpeg' | 'webp' | 'avif') => api<Item>('POST', `/pictures/${id}/svg/export`, { width, format }),
  batch: (req: BatchRequest) => api<BatchState>('POST', '/pictures/batch', req),
  batchState: (id: string) => api<BatchState>('GET', `/pictures/batch/${id}`),
}

export const isSvg = (it: Item) => it.mime.toLowerCase() === 'image/svg+xml'

// Kinds a browser may not draw from the original file: shown from the
// server's copies (every browser draws those).
const serverOnly = new Set(['image/heic', 'image/heif', 'image/tiff'])
export const needsServerCopy = (it: Item) => serverOnly.has(it.mime.toLowerCase())

// The format a new version keeps (the engine writes these four); other
// kinds are saved as copies.
export function ownFormat(it: Item): 'jpeg' | 'png' | 'webp' | 'avif' | null {
  switch (it.mime.toLowerCase()) {
    case 'image/jpeg': return 'jpeg'
    case 'image/png': return 'png'
    case 'image/webp': return 'webp'
    case 'image/avif': return 'avif'
  }
  return null
}

// Sizes people make pictures for: the social sites' own recommended
// sizes, screens and prints at 300 pixels to the inch. Resize uses them
// as a width and height to fill (the middle kept), Crop as an exact
// frame, and the batch dialog as a box. One list, so the three agree;
// kept in this module, which the editor and the batch dialog already
// share, so it adds no chunk (a new chunk's name in the first page's
// preload map costs bytes the first page does not have).
export type SizePreset = { id: string; group: 'Social' | 'Screens' | 'Print'; label: string; width: number; height: number }

export const SIZE_PRESETS: SizePreset[] = [
  { id: 'ig-square', group: 'Social', label: 'Instagram post', width: 1080, height: 1080 },
  { id: 'ig-portrait', group: 'Social', label: 'Instagram portrait', width: 1080, height: 1350 },
  { id: 'story', group: 'Social', label: 'Story or reel', width: 1080, height: 1920 },
  { id: 'fb-post', group: 'Social', label: 'Facebook post', width: 1200, height: 630 },
  { id: 'fb-cover', group: 'Social', label: 'Facebook cover', width: 851, height: 315 },
  { id: 'x-post', group: 'Social', label: 'X post', width: 1600, height: 900 },
  { id: 'x-header', group: 'Social', label: 'X header', width: 1500, height: 500 },
  { id: 'li-post', group: 'Social', label: 'LinkedIn post', width: 1200, height: 627 },
  { id: 'li-banner', group: 'Social', label: 'LinkedIn banner', width: 1584, height: 396 },
  { id: 'yt-thumb', group: 'Social', label: 'YouTube thumbnail', width: 1280, height: 720 },
  { id: 'yt-banner', group: 'Social', label: 'YouTube banner', width: 2560, height: 1440 },
  { id: 'pin', group: 'Social', label: 'Pinterest pin', width: 1000, height: 1500 },
  { id: 'avatar', group: 'Social', label: 'Profile picture', width: 400, height: 400 },
  { id: 'fhd', group: 'Screens', label: 'Full HD', width: 1920, height: 1080 },
  { id: '4k', group: 'Screens', label: '4K', width: 3840, height: 2160 },
  { id: 'a4', group: 'Print', label: 'A4', width: 2480, height: 3508 },
  { id: 'letter', group: 'Print', label: 'US Letter', width: 2550, height: 3300 },
  { id: 'photo-4x6', group: 'Print', label: '4 × 6 in photo', width: 1200, height: 1800 },
  { id: 'passport', group: 'Print', label: 'Passport 2 × 2 in', width: 600, height: 600 },
]

export const PRESET_GROUPS = ['Social', 'Screens', 'Print'] as const

// presetOf is the preset with exactly this width and height, if any.
export function presetOf(width: number | null | undefined, height: number | null | undefined): SizePreset | undefined {
  return SIZE_PRESETS.find((p) => p.width === width && p.height === height)
}
