// The header's search over References: records in every library the
// person has, as search results. Loaded only when a search runs, so the
// first page carries none of it.
import { api, type Schemas } from '../../api/client'
import type { PageAsk, SearchPage, SearchResult } from '../../shell/modules'
import { pageQuery } from '../search/remotes'

export async function searchRecords(term: string, ask: PageAsk): Promise<SearchPage> {
  const r = await api<{ items: Schemas['RefFound'][]; next?: string }>('GET', `/references/search?q=${encodeURIComponent(term)}${pageQuery(ask)}`)
  return {
    items: r.items.map((f): SearchResult => ({
      href: `/references/${f.library}/r/${f.id}`, title: f.title || '(no title)',
      sub: [f.authors, f.container, f.year || ''].filter(Boolean).join(' · '), icon: 'references',
    })),
    next: r.next,
  }
}
