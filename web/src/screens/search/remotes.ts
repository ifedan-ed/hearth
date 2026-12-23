// The search's asking, one chunk off the first page fetched with the
// first search (the header's box and the modules' remote import it):
// allGroups, the All view's request to every provider, and the providers'
// remote halves (modules/*.ts register each provider; its request and the
// shaping of its answer live here). Each asks its module's own search
// route for one page (limit, cursor, paged) and hands back the route's
// next.
import { api, type Schemas, type User } from '../../api/client'
import type { PageAsk, SearchContext, SearchPage, SearchProvider, SearchResult } from '../../shell/modules'
import { FEW, localGroups, type Group } from '../../shell/searchAll'
import { placeOf } from '../files/paths'

// pageQuery is a page's part of a search address: its limit, cursor and
// paged (the server's searches take the same three).
export const pageQuery = ({ limit, cursor, paged }: PageAsk) =>
  `&limit=${limit}${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}${paged ? '&paged=true' : ''}`

const q = (term: string) => encodeURIComponent(term)

// mail: every mailbox's conversations, by words and meaning fused.
export async function mail(term: string, ask: PageAsk): Promise<SearchPage> {
  const r = await api<Schemas['MailSearchOutputBody']>('GET', `/mail/search?q=${q(term)}${pageQuery(ask)}`)
  return {
    items: (r.results ?? []).map((m) => ({
      href: `/mail?open=${m.account}:${encodeURIComponent(m.emailId)}`, title: m.subject || '(no subject)',
      sub: m.from?.name || m.from?.email || 'Mail', icon: 'mail',
    })),
    next: r.next,
  }
}

// files: files and folders by name.
export async function files(term: string, ask: PageAsk): Promise<SearchPage> {
  const f = await api<Schemas['SearchFilesOutputBody']>('GET', `/files/search?q=${q(term)}${pageQuery(ask)}`)
  return {
    items: (f.items ?? []).map((it) => ({
      href: '/files/all' + it.path.split('/').map(encodeURIComponent).join('/'), title: it.name,
      // A file shared with the person but not in their files says so.
      sub: it.notInMyFiles ? placeOf(it.path) : it.path.slice(0, it.path.lastIndexOf('/')) || '/', icon: it.isDir ? 'folder' : 'file',
    })),
    next: f.next,
  }
}

// notes: Notes pages by their words and titles.
export async function notes(term: string, ask: PageAsk): Promise<SearchPage> {
  const r = await api<Schemas['NotesSearchOutputBody']>('GET', `/notes/search?q=${q(term)}${pageQuery(ask)}`)
  return { items: (r.pages ?? []).map((p): SearchResult => ({ href: `/notes/p/${p.id}`, title: p.title, sub: `${p.notebook} › ${p.section}`, icon: 'notes' })), next: r.next }
}

// deck: boards by title (with the first page; the header shows three)
// and cards by their words.
export async function deck(term: string, ask: PageAsk): Promise<SearchPage> {
  const r = await api<Schemas['DeckFoundPage']>('GET', `/deck/search?q=${q(term)}${pageQuery(ask)}`)
  const boards = (r.boards ?? []).slice(0, ask.paged ? undefined : 3).map((b): SearchResult => ({ href: `/deck/board/${b.id}`, title: b.title, sub: 'Board', icon: 'deck' }))
  const cards = (r.cards ?? []).map((c): SearchResult => ({ href: `/deck/board/${c.boardId}/card/${c.id}`, title: c.title, sub: `${c.board} › ${c.stack}`, icon: 'deck' }))
  return { items: [...boards, ...cards], next: r.next }
}

// directory: one's teams (first page only) and people; guests cannot
// look people up.
export async function directory(term: string, user: User, ask: PageAsk): Promise<SearchPage> {
  const r = await api<Schemas['SearchOutputBody']>('GET', `/search?q=${q(term)}${pageQuery(ask)}`)
  const teams: SearchResult[] = (r.teams ?? []).map((t) => ({ href: `/teams/${t.id}`, title: t.name, sub: 'Team', icon: 'users' }))
  const people: SearchResult[] = user.kind === 'guest' ? [] : (r.people ?? []).map((p) => ({ href: '/teams', title: p.displayName || p.username, sub: p.username, icon: 'user' }))
  return { items: [...teams, ...people], next: r.next }
}

// spaces: one's spaces are a short list the server filters whole, so a
// page is a slice of it and its cursor the place the next starts.
export async function spaces(term: string, { limit, cursor }: PageAsk): Promise<SearchPage> {
  const r = await api<{ spaces: { slug: string; title: string; kind: string }[] }>('GET', `/spaces?q=${q(term)}`)
  const at = Number(cursor ?? 0) || 0
  const all = r.spaces ?? []
  return {
    items: all.slice(at, at + limit).map((s): SearchResult => ({ href: `/spaces/${s.slug}`, title: s.title, sub: s.kind === 'team' ? 'Team space' : 'Space', icon: 'spaces' })),
    next: all.length > at + limit ? String(at + limit) : undefined,
  }
}

// allGroups asks every provider at once for its first few; one that
// fails is left out, the others still show. A group with nothing found
// is left out too, unless it has a note to show. so(groups) is told what
// has come, in the providers' order, at each answer: searching inside
// documents can take seconds, and names found at once must not wait for it.
export async function allGroups(providers: SearchProvider[], term: string, ctx: SearchContext, so?: (groups: Group[]) => void): Promise<Group[]> {
  const local = new Map(localGroups(providers, term, ctx).map((g) => [g.id, g]))
  const found = providers.map((p) => local.get(p.id))
  const groups = () => found.filter((g): g is Group => !!g && (g.items.length > 0 || !!g.note))
  await Promise.all(providers.map(async (p, i) => {
    if (p.local) return
    try {
      const page = await p.remote!(term, ctx, { limit: p.few ?? FEW })
      found[i] = { id: p.id, name: p.name, items: page.items, more: !!page.next, ...(page.note && { note: page.note }) }
      so?.(groups())
    } catch { /* left out */ }
  }))
  return groups()
}

// snippetOf turns a passage with its matched words between << and >> (as
// Postgres marks them, Talk's search) into the text and its marks.
export function snippetOf(marked: string): { text: string; marks: [number, number][] } {
  let text = ''
  const marks: [number, number][] = []
  for (const part of marked.split(/(<<.*?>>)/s)) {
    if (part.startsWith('<<') && part.endsWith('>>')) {
      const w = part.slice(2, -2)
      marks.push([text.length, text.length + w.length])
      text += w
    } else text += part
  }
  return { text, marks }
}

// talk: messages in the person's Standard chats (Encrypted ones are
// sealed; the chat's own Find searches them on the device).
export async function talk(term: string, ask: PageAsk): Promise<SearchPage> {
  const r = await api<Schemas['TalkSearchOutputBody']>('GET', `/talk/search?q=${q(term)}&limit=${ask.limit}${ask.cursor ? `&cursor=${encodeURIComponent(ask.cursor)}` : ''}`)
  return {
    items: (r.found ?? []).map((f): SearchResult => ({
      href: `/talk/r/${f.room}${f.thread ? `?thread=${f.thread}` : ''}`, title: f.roomName || 'Chat', sub: 'Talk', icon: 'chat', snippet: snippetOf(f.snippet),
    })),
    next: r.next,
  }
}
