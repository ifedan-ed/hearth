// The header search's "In contents" results (modules/files.ts loads this
// when the search box first asks, so none of it is on the first page):
// the content index's word and title finders over everything it holds
// (files, notes, events, tasks, contacts, space pages and rows), the
// matched words marked; a PDF hit opens the PDF workspace at its page.
// Mail is left to the header's own Mail results (modules/mail.ts), which
// ask the mail servers and the index together: the same message is never
// listed twice.
import { api, type Schemas } from '../../api/client'
import type { PageAsk, SearchPage } from '../../shell/modules'
import { pageQuery } from './remotes'
import { placeOf } from '../files/paths'
import type { IconName } from '../../ui/icons'

// Each kind of thing the index holds, by the icon of the app it opens in
// (docs/plans/one-index.md); the hit's link comes from its own module.
const icons: Record<string, IconName> = {
  note: 'notes', mail: 'mail', event: 'calendar', task: 'checkSquare', contact: 'contacts', page: 'spaces', row: 'spaces',
}

// What the index says of itself with an answer (internal/index,
// Result.Contents), in the search page's words. Off: the admins switched
// the index off, and only names are searched (Files' own group, Notes,
// Mail). Indexing: a backlog is being read, and what is ready is found.
const notes: Record<string, string | undefined> = {
  off: 'Search in contents is off',
  indexing: 'Still indexing: not everything is found yet',
}

// contents is one page of the index's words-and-titles search over
// everything but mail; a paged ask (the search's group view) ranks the
// same deeper lists for every page.
export async function contents(term: string, ask: PageAsk): Promise<SearchPage> {
  if (term.length < 3) return { items: [] }
  const r = await api<Schemas['IndexSearchPage']>('GET', `/index/search?q=${encodeURIComponent(term)}&match=words&without=mail${pageQuery(ask)}`)
  return {
    items: (r.hits ?? []).map((h) => {
      const p = h.passages?.[0]
      const href = h.mime === 'application/pdf' && p?.page ? `/pdf/${h.ref}?page=${p.page}` : h.link
      return {
        // A file shared with the person but not in their files says so.
        href, title: h.title, sub: h.shared ? placeOf(h.path) : h.path.slice(0, h.path.lastIndexOf('/')) || '/', icon: icons[h.kind] ?? 'file',
        snippet: p && { text: p.text, marks: (p.marks ?? []) as [number, number][] },
      }
    }),
    next: r.next,
    note: notes[r.contents],
  }
}
