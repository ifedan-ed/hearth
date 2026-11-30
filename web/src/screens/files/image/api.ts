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
