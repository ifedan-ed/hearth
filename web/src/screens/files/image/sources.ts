// Which copy of a picture the viewer draws, sharpest last: a quick first
// copy, then sharper ones only when the person zooms past it. The
// server's copies are upright and drawn by every browser; the original
// is used when the browser can draw it (and keeps an animated GIF moving).
import { urls, type Item } from '../fapi'
import { needsServerCopy } from './api'

// Below this a picture's own file is quicker than any copy.
const SMALL = 1_500_000

export type Tier = { url: string; server: boolean }

// tiers lists the copies to try, first to last.
export function tiers(it: Item, pictures: boolean): Tier[] {
  const v = '&v=' + encodeURIComponent(it.etag)
  const original: Tier = { url: urls.content(it.path) + v, server: false }
  const copy = (size: number): Tier => ({ url: urls.preview(it.path, size) + v, server: true })
  const mime = it.mime.toLowerCase()
  // An SVG is drawn from its own file at any size; a GIF moves only there.
  if (mime === 'image/svg+xml' || mime === 'image/gif' || !pictures) return [original]
  if (needsServerCopy(it)) return [copy(2048), copy(4096)]
  if (it.size <= SMALL) return [original]
  return [copy(2048), original]
}

// thumbUrl is the small copy the folder list has already loaded, drawn
// at once while the first real copy arrives.
export function thumbUrl(it: Item): string {
  return urls.preview(it.path, 256) + '&v=' + encodeURIComponent(it.etag)
}
