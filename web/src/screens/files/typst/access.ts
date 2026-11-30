// Where the browser's compiler may read files from: the document's own
// folder and the folders under it, through Hearth's file API as the
// person (or, for a visitor of a shared folder, through the share's link).
// The compiler asks for a path inside its project ("/img/a.png"); this
// is the one place that turns it into an address, and it refuses
// anything that is not a plain path inside the folder. Typst clamps ".."
// at its root itself; this does not rely on it.
//
// Pure functions, no worker or DOM, so the rules are tested on their own
// (access.test.ts) and the server's (internal/typst, Clean) match them.

// Where a compile's files come from. prefix is the content address up to
// its path parameter ("/api/v1/files/content?path=", or a share's);
// folder is the document's folder in that address's terms ("/Docs/CV");
// null when nothing beside the document may be read (a single file
// shared on its own).
export type FileSource = {
  prefix: string
  folder: string | null
  // fonts: the person's own font files, paths inside the folder.
  fonts?: string[]
}

// projectPath cleans a path the compiler asked for into one relative to
// the folder ("img/a.png"), or null when it is not a plain path inside it
// (it climbs above, holds a backslash, NUL or a scheme) or names a hidden
// file. Any kind of file is usable, as on the server (typst.Usable):
// pictures, data, plugins, syntaxes, text for read().
export function projectPath(p: string): string | null {
  if (!p || /[\\\u0000]/.test(p) || p.includes('://')) return null
  const parts: string[] = []
  for (const seg of p.split('/')) {
    if (seg === '' || seg === '.') continue
    if (seg === '..') {
      if (!parts.length) return null
      parts.pop()
    } else if (seg.startsWith('.')) return null
    else parts.push(seg)
  }
  return parts.length ? parts.join('/') : null
}

// fileURL is the address the compiler's path is read from, or null when
// it may not be read.
export function fileURL(src: FileSource, p: string): string | null {
  if (src.folder === null) return null
  const rel = projectPath(p)
  if (rel === null) return null
  const dir = src.folder.replace(/\/+$/, '')
  return src.prefix + encodeURIComponent(`${dir}/${rel}`)
}
