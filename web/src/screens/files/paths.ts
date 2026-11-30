// Paths in a person's tree ("/Docs/a.pdf", "/" the root) and the routes
// the Files app shows them at ("/files/all/Docs/a.pdf").

export function join(dir: string, name: string): string {
  return (dir === '/' ? '' : dir.replace(/\/+$/, '')) + '/' + name
}

export function parent(p: string): string {
  const i = p.replace(/\/+$/, '').lastIndexOf('/')
  return i <= 0 ? '/' : p.slice(0, i)
}

// TEXT_MAX: the largest text file opened in the browser (the viewer and
// the Markdown view); larger ones are offered as a download.
export const TEXT_MAX = 2 * 1024 * 1024

// isMarkdown: a file Files opens formatted (by name: ".markdown" files
// often have no Markdown type of their own).
export function isMarkdown(name: string): boolean {
  return /\.(md|markdown)$/i.test(name)
}

// The archives Files extracts and lists (internal/archive KindOf): the
// name's ending, longest first; archiveBase is the name without it, the
// folder "Extract to" makes ("Photos.tar.gz": "Photos").
const ARCHIVE = /\.(tar\.gz|tar\.bz2|tar\.xz|tgz|tbz2|tbz|txz|zip|tar|rar)$/i

export function isArchive(name: string): boolean {
  const m = ARCHIVE.exec(name)
  return !!m && m.index > 0
}

export function archiveBase(name: string): string {
  return isArchive(name) ? name.replace(ARCHIVE, '') : name
}

export function basename(p: string): string {
  const t = p.replace(/\/+$/, '')
  return t.slice(t.lastIndexOf('/') + 1)
}

// splitExt splits "a.tar.gz" as "a.tar" + ".gz", leaves ".bashrc" whole.
export function splitExt(name: string): [string, string] {
  const i = name.lastIndexOf('.')
  return i > 0 ? [name.slice(0, i), name.slice(i)] : [name, '']
}

// uniqueName is name, or "name (2).ext", "name (3).ext"... the first not in
// taken (compared without case, as most file systems do).
export function uniqueName(name: string, taken: Iterable<string>): string {
  const set = new Set([...taken].map((t) => t.toLowerCase()))
  if (!set.has(name.toLowerCase())) return name
  const [base, ext] = splitExt(name)
  for (let i = 2; ; i++) {
    const c = `${base} (${i})${ext}`
    if (!set.has(c.toLowerCase())) return c
  }
}

// routeOf is the app route of a path; pathOf reads it back.
export function routeOf(p: string): string {
  const parts = p.split('/').filter(Boolean).map(encodeURIComponent)
  return '/files/all' + (parts.length ? '/' + parts.join('/') : '')
}

export function pathOf(route: string): string {
  const rest = route.replace(/^\/files(\/all)?(\/|$)/, '')
  const parts = rest.split('/').filter(Boolean).map((s) => {
    try {
      return decodeURIComponent(s)
    } catch {
      return s
    }
  })
  return '/' + parts.join('/')
}

// SHARED is where things shared with one but not added to one's files
// are reached ("/:shared/<share id>/<name>", internal/files pending.go):
// shown as "Shared with you", the share's number never.
export const SHARED = '/:shared'

// crumbs are the folders from the root down to p, for the breadcrumb.
export function crumbs(p: string): { name: string; path: string }[] {
  const out = [{ name: 'Files', path: '/' }]
  let acc = ''
  p.split('/').filter(Boolean).forEach((part, i) => {
    acc += '/' + part
    if (acc === SHARED) out.push({ name: 'Shared with you', path: acc })
    else if (!(i === 1 && out[1].path === SHARED)) out.push({ name: part, path: acc })
  })
  return out
}

// placeOf is the folder an item is in, as words ("Documents › Taxes",
// "Shared with you", "My files" at the top), for lists from all over.
export function placeOf(p: string): string {
  return crumbs(parent(p)).slice(1).map((c) => c.name).join(' › ') || 'My files'
}

export function validName(name: string): boolean {
  return name.trim() !== '' && name !== '.' && name !== '..' && !/[/\\]/.test(name) && name.length <= 250
}

const units = ['B', 'KB', 'MB', 'GB', 'TB']
export function size(n: number): string {
  if (n < 1024) return `${n} B`
  let i = 0
  let v = n
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v < 10 ? v.toFixed(1) : Math.round(v)} ${units[i]}`
}

// kind groups a type for its icon and viewer.
import type { IconName } from '../../ui/icons'

export type Kind = 'folder' | 'image' | 'video' | 'audio' | 'text' | 'code' | 'pdf' | 'archive' | 'doc' | 'sheet' | 'slides' | 'file'
// Source and markup types, by subtype with any "x-" dropped, plus the
// "+json" and "+xml" structured suffixes.
const codeTypes = new Set(['json', 'xml', 'javascript', 'ecmascript', 'typescript', 'sh', 'shellscript', 'yaml', 'toml', 'python',
  'go', 'csrc', 'c++src', 'chdr', 'java', 'java-source', 'rust', 'php', 'ruby', 'sql', 'css', 'html'])
function isCode(mime: string): boolean {
  const sub = (mime.split(';')[0].split('/')[1] ?? '').replace(/^x-/, '')
  return codeTypes.has(sub) || sub.endsWith('+json') || sub.endsWith('+xml')
}

export function kindOf(mime: string, isDir = false): Kind {
  if (isDir) return 'folder'
  if (mime.startsWith('image/')) return 'image'
  if (mime.startsWith('video/')) return 'video'
  if (mime.startsWith('audio/')) return 'audio'
  if (mime === 'application/pdf') return 'pdf'
  // Spreadsheets and slides before the generic document test: their
  // OpenDocument and OOXML types also contain "document"-like words.
  if (/spreadsheet|ms-excel|sheet|text\/csv|tab-separated/.test(mime)) return 'sheet'
  if (/presentation|powerpoint/.test(mime)) return 'slides'
  if (isCode(mime)) return 'code'
  if (mime.startsWith('text/')) return 'text'
  if (/zip|tar|gzip|x-7z|rar|xz|zstd|bzip|compress/.test(mime)) return 'archive'
  if (/word|document|opendocument|rtf|epub|msword/.test(mime)) return 'doc'
  return 'file'
}

// kindIcons is the icon each kind of file shows when it has no thumbnail.
// Every Kind must have one: the Record type makes a missing entry a
// compile error.
const kindIcons: Record<Kind, IconName> = {
  folder: 'folder', image: 'image', video: 'film', audio: 'music', text: 'doc', code: 'code', pdf: 'pdf',
  archive: 'archive', doc: 'doc', sheet: 'sheet', slides: 'slides', file: 'file',
}

// iconOf is the icon for a file's type.
export function iconOf(mime: string, isDir = false): IconName {
  return kindIcons[kindOf(mime, isDir)]
}

/** A folder's path as words: "Files" for the top, "Documents › Taxes" below it. */
export const folderWords = (p: string) => (p === '/' ? 'Files' : p.split('/').filter(Boolean).join(' › '))
