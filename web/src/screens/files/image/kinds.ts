// Which files are pictures: the one test the module registration needs on
// the first page (modules/pictures.ts), kept apart from the API client so
// that stays in the screens' own chunks.
import type { Item } from '../fapi'

// The kinds of picture the engine reads (internal/pictures).
const pictureTypes = new Set(['image/jpeg', 'image/png', 'image/gif', 'image/webp', 'image/tiff', 'image/bmp', 'image/x-ms-bmp',
  'image/heic', 'image/heif', 'image/avif', 'image/svg+xml'])

export const isPicture = (it: Item) => !it.isDir && pictureTypes.has(it.mime.toLowerCase())
