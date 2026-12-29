// A file found, in the header's box and on the search page alike: it has
// Files' own menu (files/filemenu.tsx). The search is not asked again
// after the menu's work: the row follows what was done (follow).
import type { SearchResult } from '../../shell/modules'
import type { FileMenu } from '../files/filemenu'
import { placeOf, routeOf } from '../files/paths'

// ALL stands for every answer of a view's searches: what the menu did to a
// file holds for its row in each of them.
const ALL = {}

/** fileOf is the id of the file a result is, 0 for anything else. */
export const fileOf = (r: SearchResult) => (r.key?.startsWith('file ') ? Number(r.key.slice(5)) : 0)

/** follow is a result as the menu has left its file: under its new name or
 *  folder, or gone. */
export function follow(menu: FileMenu, r: SearchResult): SearchResult[] {
  const id = fileOf(r)
  if (!id) return [r]
  return menu.fix([{ id, name: r.title, path: '' }], ALL).map((it) => (it.path ? { ...r, title: it.name, href: routeOf(it.path), sub: placeOf(it.path) } : r))
}
