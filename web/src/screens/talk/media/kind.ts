// What a file in a chat is: by the type its sender's browser gave, else by
// its name, else by its first bytes. A browser gives no type to much it
// does not know (a HEIC on Windows, a picture without an ending), and
// files sent so are named here again when they are shown.
//
// The type is the sender's word. safeType is what may stand on an address
// this page makes: only media, so that no file becomes a page of Hearth's.
import { sealedKind, type SealedKind } from '../../files/sealedKinds'

const GENERIC = /^$|^(application|binary)\/(octet-stream|x-unknown|unknown|binary)$|^application\/x-(download|binary)$/
const SAME: Record<string, string> = {
  'image/jpg': 'image/jpeg', 'image/pjpeg': 'image/jpeg', 'image/x-png': 'image/png', 'image/x-ms-bmp': 'image/bmp', 'image/x-bmp': 'image/bmp',
  'image/vnd.microsoft.icon': 'image/x-icon', 'image/svg': 'image/svg+xml',
}
const ENDINGS: Record<string, string> = {
  png: 'image/png', jpg: 'image/jpeg', jpeg: 'image/jpeg', jfif: 'image/jpeg', gif: 'image/gif', webp: 'image/webp', avif: 'image/avif', bmp: 'image/bmp', ico: 'image/x-icon',
  svg: 'image/svg+xml', heic: 'image/heic', heif: 'image/heif',
  mp4: 'video/mp4', m4v: 'video/mp4', webm: 'video/webm', mov: 'video/quicktime',
  mp3: 'audio/mpeg', m4a: 'audio/mp4', aac: 'audio/aac', wav: 'audio/wav', ogg: 'audio/ogg', oga: 'audio/ogg', flac: 'audio/flac',
  pdf: 'application/pdf',
}

// HEAD is how many first bytes byBytes wants.
export const HEAD = 512

// byBytes is the type a file's first bytes say, or ''.
export function byBytes(b: Uint8Array): string {
  const at = (o: number, s: string) => [...s].every((c, i) => b[o + i] === c.charCodeAt(0))
  if (at(0, '\x89PNG\r\n\x1a\n')) return 'image/png'
  if (at(0, '\xff\xd8\xff')) return 'image/jpeg'
  if (at(0, 'GIF87a') || at(0, 'GIF89a')) return 'image/gif'
  if (at(0, 'RIFF')) return at(8, 'WEBP') ? 'image/webp' : at(8, 'WAVE') ? 'audio/wav' : ''
  if (at(4, 'ftyp')) {
    const brand = String.fromCharCode(...b.subarray(8, 12))
    if (/^avi[fs]$/.test(brand)) return 'image/avif'
    if (/^(hei[cxms]|hev[cxms]|mif1|msf1)$/.test(brand)) return 'image/heic'
    if (/^M4[AB] $/.test(brand)) return 'audio/mp4'
    return brand === 'qt  ' ? 'video/quicktime' : 'video/mp4'
  }
  // BMP: two letters are few, so the four reserved bytes must be zero too.
  if (at(0, 'BM') && b.length > 14 && !b[6] && !b[7] && !b[8] && !b[9]) return 'image/bmp'
  if (at(0, '%PDF-')) return 'application/pdf'
  if (at(0, '\x1a\x45\xdf\xa3')) return 'video/webm'
  if (at(0, 'ID3')) return 'audio/mpeg'
  if (at(0, 'OggS')) return 'audio/ogg'
  if (at(0, 'fLaC')) return 'audio/flac'
  const text = new TextDecoder().decode(b.subarray(0, HEAD))
  if (/^\ufeff?\s*(<\?xml[^>]*>\s*)?(<!--[\s\S]*?-->\s*|<!DOCTYPE svg[^>]*>\s*)*<svg[\s>]/i.test(text)) return 'image/svg+xml'
  return ''
}

// typeOf is a file's type; without head, as far as its type and name say
// ('' when they say nothing).
export function typeOf(name: string, mime: string, head?: Uint8Array): string {
  const m = mime.toLowerCase().split(';')[0].trim()
  if (!GENERIC.test(m)) return SAME[m] ?? m
  const end = /\.([a-z0-9]+)$/i.exec(name)?.[1].toLowerCase() ?? ''
  return ENDINGS[end] ?? (head ? byBytes(head) : '')
}

// kindOfFile is how a file opens over the chat; null: it is saved.
// 'unknown': only its bytes can say.
export function kindOfFile(name: string, mime: string, head?: Uint8Array): SealedKind | 'unknown' | null {
  const type = typeOf(name, mime, head)
  const k = sealedKind(name, type)
  // An ending nobody has claimed here may still be a picture's.
  return k ?? (type || head || KNOWN.test(name) ? null : 'unknown')
}
const KNOWN = /\.(docx?|xlsx?|pptx?|od[tspg]|rtf|epub|zip|7z|rar|tar|t?gz|bz2|xz|exe|msi|dmg|pkg|deb|rpm|apk|ipa|iso|jar)$/i

// EVERYWHERE are the pictures every browser and both apps draw: sent as a
// picture. The others go as a file, which each reader shows as it can.
export const EVERYWHERE = /^image\/(png|jpeg|gif|webp|avif)$/
// INLINE are the ones drawn in the message when the sender measured them:
// what a browser may not draw (HEIC) stays a file to open.
export const INLINE = /^image\/(png|jpeg|gif|webp|avif|bmp|x-icon|svg\+xml)$/

export const safeType = (mime: string) => (/^(image|video|audio)\/[\w.+-]+$/.test(mime) ? mime : 'application/octet-stream')
