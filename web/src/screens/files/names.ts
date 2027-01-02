// Names of files and folders, for the screens that make and rename them.
// Apart from paths.ts, which the first page holds.

export function validName(name: string): boolean {
  return name.trim() !== '' && name !== '.' && name !== '..' && !/[/\\]/.test(name) && name.length <= 250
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

/** A folder's path as words: "Files" for the top, "Documents › Taxes" below it. */
export const folderWords = (p: string) => (p === '/' ? 'Files' : p.split('/').filter(Boolean).join(' › '))
