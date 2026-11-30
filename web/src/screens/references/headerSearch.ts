// The header's search over References: records in every library the
// person has, as search results. Loaded only when a search runs, so the
// first page carries none of it.
import { api, type Schemas } from '../../api/client'
import type { SearchResult } from '../../shell/modules'

export async function searchRecords(term: string): Promise<SearchResult[]> {
  const r = await api<{ items: Schemas['RefFound'][] }>('GET', `/references/search?q=${encodeURIComponent(term)}&limit=8`)
  return r.items.map((f): SearchResult => ({
    href: `/references/${f.library}/r/${f.id}`, title: f.title || '(no title)',
    sub: [f.authors, f.container, f.year || ''].filter(Boolean).join(' · '), icon: 'references',
  }))
}
