// The header search's results from the content index (internal/index),
// loaded when the search box first asks (modules/files.ts, calendar.ts
// and teams.ts import this), so none of it is on the first page:
// - contents: the word and title finders over files, notes, tasks, space
//   pages and rows, the matched words marked, each hit listed under its
//   own kind (in) beside what was found by name; a PDF found by its words
//   opens at its page.
// - events: the Events group, calendar events by their words.
// - people: the People group, the directory's teams and people first,
//   then the person's contacts found by their words.
// Mail is left to the header's own Mail results (modules/mail.ts), which
// ask the mail servers and the index together, and events and contacts
// to their own groups: the same thing is never listed twice.
import { api, type Schemas } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import type { PageAsk, SearchContext, SearchPage, SearchResult } from '../../shell/modules'
import { directory, pageQuery } from './remotes'
import { iconOf, placeOf } from '../files/paths'
import { nameScore } from './marks'
import type { IconName } from '../../ui/icons'

type Hit = NonNullable<Schemas['IndexSearchPage']['hits']>[number]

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

// ask is one page of the index's word-and-title search, narrowed by
// `only` (kind=... or without=...). Under three letters a word finds too
// much by its beginning to be worth a request while the person types.
async function ask(term: string, only: string, page: PageAsk): Promise<{ hits: Hit[]; next?: string; note?: string }> {
  // (Guests are not offered it: the server refuses them.)
  if (term.length < 3 || currentBoot()?.user?.kind === 'guest') return { hits: [] }
  const r = await api<Schemas['IndexSearchPage']>('GET', `/index/search?q=${encodeURIComponent(term)}&match=words&${only}${pageQuery(page)}`)
  return { hits: r.hits ?? [], next: r.next, note: notes[r.contents] }
}

// snippet is a hit's first passage with its matched words.
function snippet(h: Hit) {
  const p = h.passages?.[0]
  return p && { text: p.text, marks: (p.marks ?? []) as [number, number][] }
}

// where is the folder (or calendar, or address book) a hit is in.
const where = (h: Hit) => h.path.slice(0, h.path.lastIndexOf('/')) || '/'

// kinds are the index's kinds under each heading of the search. Rows are a
// space's or one's own table's, so both ask for pages and rows alike.
const others = 'without=file,note,mail,event,task,contact'
const kinds: Record<string, string> = { files: 'kind=file', notes: 'kind=note', tasks: 'kind=task', spaces: others, tables: others }
export const inContents = (kind: string) => kind in kinds

const book = 'application/epub+zip'

// contents is one page of what has the words in it. A hit is listed under
// the app its link opens (/tasks/..., tasks).
export async function contents(term: string, page: PageAsk): Promise<SearchPage> {
  const only = page.kind ? kinds[page.kind] : 'without=mail,event,contact'
  const r = await ask(term, only + (page.since ? `&after=${encodeURIComponent(page.since)}` : ''), page)
  const items = r.hits.map((h): SearchResult => {
    const file = h.kind === 'file'
    // Found by its name, a document opens at its start, or a book where one
    // was; by its words, a PDF at their page and a book at the passage.
    const p = nameScore(h.title, term) ? undefined : h.passages?.[0]
    const page = h.mime === 'application/pdf' ? p?.page : undefined
    return {
      href: page ? `/pdf/${h.ref}?page=${page}` : p?.link || h.link, title: h.title, in: h.link.split('/')[1],
      sub: file ? placeOf(h.path) : where(h).slice(1).replaceAll('/', ' › '), icon: file ? (h.mime === book ? 'book' : iconOf(h.mime)) : icons[h.kind] ?? 'file',
      snippet: snippet(h), at: page ? `Page ${page}` : p?.link ? p.title || `Part ${p.chapter}` : undefined, date: h.date, ...(file ? { key: `file ${h.ref}` } : h.kind === 'row' && { key: `row ${h.ref}` }),
    }
  })
  return { items: page.kind ? items.filter((r) => r.in === page.kind) : items, next: r.next, note: r.note }
}

// day is an event's date as the Events group shows it, in the browser's
// language; the calendar it opens on shows the time. It is read from the
// hit's link (/calendar/day/<date>, its start's day in its calendar's
// zone): the hit's own date is when the event was last changed.
const dateOf = (link: string) => /\/calendar\/day\/(\d{4}-\d{2}-\d{2})/.exec(link)?.[1]
const dayFormat = new Intl.DateTimeFormat(undefined, { weekday: 'short', day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' })
function day(link: string): string {
  const d = dateOf(link)
  return d ? dayFormat.format(new Date(`${d}T12:00:00Z`)) : ''
}

// events is one page of the Events group: each opens on its day in
// Calendar (the hit's link), under its date and its calendar.
export async function events(term: string, page: PageAsk): Promise<SearchPage> {
  const r = await ask(term, 'kind=event', page)
  return {
    items: r.hits.map((h): SearchResult => ({
      href: h.link, title: h.title, sub: [day(h.link), where(h).slice(1)].filter(Boolean).join(' · '), icon: 'calendar', snippet: snippet(h), date: dateOf(h.link),
    })),
    next: r.next,
  }
}

// contacts are the person's contacts by their words, each opening in
// Contacts, under its address book, the matched words shown.
async function contacts(term: string, page: PageAsk): Promise<SearchPage> {
  const r = await ask(term, 'kind=contact', page)
  return { items: r.hits.map((h): SearchResult => ({ href: h.link, title: h.title, sub: where(h).slice(1), icon: 'contacts', snippet: snippet(h) })), next: r.next }
}

const none: SearchPage = { items: [] }

// people is one page of the People group: the directory (teams and
// people, ranked first as everywhere people are suggested) and then the
// person's contacts, when they have Contacts (ctx.apps). The header's few ask both
// at once, the directory listed first; its next only says more follow.
// The group view pages through the directory, then the contacts: the
// cursor names the list it is in ("d" or "c", then that list's own
// cursor), so nothing is listed twice or skipped.
export async function people(term: string, page: PageAsk, { user, apps }: SearchContext): Promise<SearchPage> {
  const withContacts = apps.includes('contacts')
  const cur = page.cursor ?? ''
  if (!page.paged && !cur) {
    const [d, c] = await Promise.all([directory(term, user, page), withContacts ? contacts(term, page) : none])
    const all = [...d.items, ...c.items]
    return { items: all.slice(0, page.limit), next: d.next || c.next || all.length > page.limit ? 'more' : undefined }
  }
  let items: SearchResult[] = []
  if (!cur.startsWith('c')) {
    const d = await directory(term, user, { ...page, cursor: cur.slice(1) || undefined })
    if (d.next || !withContacts) return { items: d.items, next: d.next && 'd' + d.next }
    // The directory ends on this page: the contacts fill the rest of it
    // (the index's cursor is a place in its order, so pages of any size
    // follow on from it).
    items = d.items
    if (items.length >= page.limit) return { items, next: 'c' }
  } else if (!withContacts) return none
  const c = await contacts(term, { ...page, limit: page.limit - items.length, cursor: cur.slice(1) || undefined })
  return { items: [...items, ...c.items], next: c.next && 'c' + c.next }
}
