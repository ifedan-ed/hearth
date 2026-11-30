// What the header's search may know of Passwords: a function over the
// unlocked vault's items, set while it is unlocked and cleared on lock.
// Kept apart from the vault's code so the module's registration (which
// loads with every page) carries only this.
import type { SearchResult } from '../../shell/modules'

let finder: ((term: string) => SearchResult[]) | null = null

export function setFinder(f: typeof finder) {
  finder = f
}

// findItems answers the header's search: nothing while the vault is locked.
export function findItems(term: string): SearchResult[] {
  return finder ? finder(term) : []
}
