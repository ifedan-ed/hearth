// The search's All view, as the header's box and the search page
// (/search) both show it: every provider asked for its first few, each
// group knowing whether more follow, so it can offer its own page
// (/search?group=<id>). Kept apart from both so they ask alike.
import type { SearchContext, SearchProvider, SearchResult } from './modules'

// A group of results under its provider's name (Files, Mail, Notes);
// more: the provider has more than shown (its group view pages on).
export type Group = { id: string; name: string; items: SearchResult[]; more: boolean }

// FEW is how many of a provider's results the All view shows, unless the
// provider says (few).
export const FEW = 8

// localGroups are the providers that answer at once (no request), cut to
// their few.
export function localGroups(providers: SearchProvider[], term: string, ctx: SearchContext): Group[] {
  return providers.filter((p) => p.local).map((p) => {
    const all = p.local!(term, ctx)
    const few = p.few ?? FEW
    return { id: p.id, name: p.name, items: all.slice(0, few), more: all.length > few }
  }).filter((g) => g.items.length)
}

// allGroups asks every provider at once for its first few; one that
// fails is left out, the others still show.
export async function allGroups(providers: SearchProvider[], term: string, ctx: SearchContext): Promise<Group[]> {
  const local = new Map(localGroups(providers, term, ctx).map((g) => [g.id, g]))
  const found = await Promise.all(providers.map(async (p): Promise<Group | undefined> => {
    if (p.local) return local.get(p.id)
    try {
      const page = await p.remote!(term, ctx, { limit: p.few ?? FEW })
      return { id: p.id, name: p.name, items: page.items, more: !!page.next }
    } catch {
      return undefined
    }
  }))
  return found.filter((g): g is Group => !!g && g.items.length > 0)
}

// groupHref is the search page's address for a term, and a group of it.
export function groupHref(term: string, group?: string): string {
  return `/search?q=${encodeURIComponent(term)}${group ? `&group=${encodeURIComponent(group)}` : ''}`
}
