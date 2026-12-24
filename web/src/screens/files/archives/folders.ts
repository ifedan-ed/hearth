// Many programs write a zip without entries for its folders.
import type { Listing } from './api'

type Item = Listing['items'][number]

// withFolders gives each such folder a row of its own, before the first
// item in it. An item that is not extracted brings none: its folders may
// lie outside the archive.
export function withFolders(items: Item[]): Item[] {
  const have = new Set(items.map((r) => r.path))
  return items.flatMap((r) => {
    if (r.skipped) return [r]
    const above: Item[] = []
    for (let at = r.path.indexOf('/'); at > 0; at = r.path.indexOf('/', at + 1)) {
      const path = r.path.slice(0, at)
      if (have.has(path)) continue
      have.add(path)
      above.push({ path, name: path, dir: true, size: 0, mtime: '' })
    }
    return [...above, r]
  })
}
