// The search page (/search?q=<term>&group=<kind>&when=<how far back>):
// the header's search at full size. Everything shows the best few, then
// each kind's first few (found.ts lays them out, as in the header's box);
// one kind (Files, Mail, ...) lists all of its results a page at a time.
// The choices are in the address, so back, forward and a reload keep
// them; the pages loaded are not.
import { createContext, useContext, useEffect, useMemo, useRef, useState } from 'react'
import { useKept } from '../../lib/kept'
import { Link, navigate, useSearch } from '../../lib/router'
import { useRegistry } from '../../shell/registry'
import type { ScreenProps, SearchContext, SearchPage, SearchResult } from '../../shell/modules'
import { groupHref } from '../../shell/searchAll'
import { Icon, useMoreIcons } from '../../ui/icons'
import { AppFrame } from '../../ui/layout'
import { Button, Empty, ErrorText, Loading, Page } from '../../ui/ui'
import { FileRow, useFileMenu, type FileMenu } from '../files/filemenu'
import { placeOf, routeOf } from '../files/paths'
import { contents, inContents } from './contents'
import { isSince, keyOf, kindsOf, sinceOf, useFound, whens, type Found } from './found'
import { recentSearches, remember } from './recent'
import { countOf, instead, missing, notesOf, Result } from './Result'
import './search.css'

// PAGE is how many results one Load more brings.
const PAGE = 20

// A file found has Files' own menu (files/filemenu.tsx). The search is not
// asked again after its work: the rows follow what was done (follow).
const Menu = createContext<FileMenu | null>(null)
const nothing = () => {}

type Asking = { q: string; group?: string; when: string; ctx: SearchContext }

// SearchScreen reads the term and the choices from the address.
export default function SearchScreen({ boot }: ScreenProps) {
  const registry = useRegistry()
  const params = new URLSearchParams(useSearch())
  const q = (params.get('q') ?? '').trim()
  const when = whens.find(([id]) => id === params.get('when'))?.[0] ?? ''
  const kinds = useMemo(() => kindsOf(registry, boot), [registry, boot])
  const group = kinds.find((k) => k.id === params.get('group'))?.id
  const ctx: SearchContext = useMemo(() => ({ user: boot.user!, apps: boot.apps.map((a) => a.id), registry }), [boot, registry])
  const [found, again] = useFound(boot, registry, q, { when, on: !group })
  // The counts of this very search only.
  const counts = found?.term === q && found.when === when ? found.kinds : undefined
  // Results carry any app's icon.
  useMoreIcons(true)
  const asking = { q, group, when, ctx }
  const menu = useFileMenu(nothing)
  return (
    <Menu value={menu}>
    <AppFrame>
      <Page title="Search">
        <Field q={q} group={group} when={when} user={boot.user!.id} />
        {!q ? <Recent user={boot.user!.id} /> : (
          <div className="search-body">
            <nav className="search-kinds" aria-label="Search groups">
              {[{ id: undefined, name: 'Everything', icon: 'search' as const }, ...kinds].map((k) => (
                <Link key={k.name} href={groupHref(q, k.id, when)} aria-current={k.id === group ? 'page' : undefined}>
                  <Icon name={k.icon} size={18} /><span>{k.name}</span>
                  {k.id && <span className="search-count">{countOf(counts?.get(k.id))}</span>}
                </Link>
              ))}
            </nav>
            <div className="search-found" onClick={(e) => { if ((e.target as Element).closest('.search-list a')) remember(boot.user!.id, q) }}>
              {group ? <OneKind key={JSON.stringify([group, q, when])} {...asking} first={counts?.get(group)?.items} />
                : found && <Everything {...asking} found={found} again={again} names={new Map(kinds.map((k) => [k.id, k.name]))} />}
            </div>
          </div>
        )}
      </Page>
      {menu.element}
    </AppFrame>
    </Menu>
  )
}

// Field is the term, written into the address as it is typed (replacing
// the entry, so back leaves the page rather than walking the letters).
function Field({ q, group, when, user }: { q: string; group?: string; when: string; user: number }) {
  const [text, setText] = useState(q)
  const typed = useRef(q)
  // Back or forward to another term: the field follows.
  useEffect(() => {
    if (q !== typed.current.trim()) setText(q)
  }, [q])
  useEffect(() => {
    if (text.trim() === q) return
    const t = setTimeout(() => navigate(groupHref(text.trim(), group, when), true), 300)
    return () => clearTimeout(t)
  }, [text, q, group, when])
  return (
    <form className="search-field search-page-field" role="search" onSubmit={(e) => { e.preventDefault(); remember(user, text); navigate(groupHref(text.trim(), group, when), true) }}>
      <Icon name="search" size={20} />
      <input type="search" aria-label="Search" placeholder="Search" value={text} autoFocus={!q}
        onChange={(e) => { typed.current = e.target.value; setText(e.target.value) }} />
    </form>
  )
}

// Recent are the searches made last on this device, before one types.
function Recent({ user }: { user: number }) {
  const [terms, setTerms] = useState(() => recentSearches(user))
  if (!terms.length) return null
  return (
    <section className="search-group" aria-labelledby="search-recent">
      <div className="search-head">
        <h2 id="search-recent">Recent searches</h2>
        <Button kind="ghost" onClick={() => { remember(user); setTerms([]) }}>Clear</Button>
      </div>
      <ul className="list compact search-list">
        {terms.map((t) => <li key={t}><Link className="list-main" href={groupHref(t)}><Icon name="history" size={20} />{t}</Link></li>)}
      </ul>
    </section>
  )
}

// Bar says where the search stands, and holds When.
function Bar({ q, group, when, said }: Asking & { said: string }) {
  return (
    <div className="search-head">
      <p className="muted search-said" role="status">{said}</p>
      <select aria-label="When" value={when} onChange={(e) => navigate(groupHref(q, group, e.target.value))}>
        {whens.map(([id, name]) => <option key={id} value={id}>{name}</option>)}
      </select>
    </div>
  )
}

const results = (n: number, more: boolean) => `${n}${more ? '+' : ''} ${n === 1 && !more ? 'result' : 'results'}`

// Everything is the best few and then each kind, with what the sources
// say of themselves at the end, where it moves nothing.
function Everything({ found, again, names, ...asking }: Asking & { found: Found; again: () => void; names: Map<string, string> }) {
  const { q, when } = asking, kinds = [...found.kinds.values()]
  const name = (id = '') => names.get(id) ?? asking.ctx.registry.modules.find((m) => m.id === id)?.name ?? id
  const all = results(kinds.reduce((n, k) => n + k.items.length, 0), kinds.some((k) => k.more))
  const gone = missing(found.failed)
  return (
    <>
      <Bar {...asking} said={found.done ? found.best.length ? all : '' : `Still looking: ${found.looking.join(', ')}`} />
      {found.done && !found.best.length && <Nothing {...asking} />}
      {found.best.length > 0 && (
        <section className="search-group" aria-labelledby="search-best">
          <div className="search-head"><h2 id="search-best">Best matches</h2></div>
          <List items={found.best} term={found.term} kind={(r) => name(r.in)} />
        </section>
      )}
      {found.sections.map((s, i) => {
        const kind = found.kinds.get(s.id)
        return (
          <section key={s.id + i} className="search-group" aria-labelledby={`search-g-${i}`}>
            <div className="search-head">
              <h2 id={`search-g-${i}`}>{s.again ? `More in ${name(s.id)}` : name(s.id)}</h2>
              {!s.again && <span className="muted">{countOf(kind)}</span>}
              {names.has(s.id) && kind && (kind.more || kind.items.length > s.items.length) && <Link href={groupHref(q, s.id, when)} className="card-link" aria-label={`Show all ${name(s.id)}`}>Show all</Link>}
            </div>
            <List items={s.items} term={found.term} />
          </section>
        )
      })}
      {notesOf(found).map((n) => <p key={n} className="muted search-note" role="status">{n}</p>)}
      {found.done && gone && <p className="muted search-note" role="status">{gone}<Button kind="ghost" onClick={again}>Try again</Button></p>}
    </>
  )
}

function Nothing({ q, group, when, ctx }: Asking) {
  const other = instead(q, ctx.apps, group, when)
  return <Empty icon="search" text={`Nothing found for “${q}”`}>{other && <Link className="btn btn-secondary" href={other.href}>{other.label}</Link>}</Empty>
}

// OneKind pages through one kind: what its own provider finds, then, for
// the kinds the index holds, what has the words inside. first: what the
// whole search found of it already, on screen at once.
function OneKind({ first = [], ...asking }: Asking & { first?: SearchResult[] }) {
  const { q, group, when, ctx } = asking
  const [items, setItems] = useState(first)
  const [note, setNote] = useState<string | undefined>()
  const [state, setState] = useState<'busy' | 'more' | 'all'>('busy')
  const [error, setError] = useState<unknown>(null)
  const list = useRef<HTMLUListElement>(null)
  // The first new result takes the focus after Load more, so a keyboard
  // goes on reading where the new page starts.
  const focusAt = useRef(-1)
  const had = useRef(new Set(first.map(keyOf)))
  // Come back to, the list is as long as it was (Load more).
  const [length, setLength] = useKept('found', 0)
  const wanted = useRef(length)
  useEffect(() => { if (state !== 'busy') setLength(items.length) }, [state, items, setLength])
  // Each source gives a page from its cursor; the next one follows where
  // one ends. An older result than When allows is left out, so a page may
  // bring nothing and the one after it is fetched, a few times at most.
  const at = useRef({ source: 0, cursor: undefined as string | undefined })
  const since = useMemo(() => sinceOf(when), [when])
  const sources = useMemo((): ((cursor?: string) => Promise<SearchPage>)[] => {
    const own = ctx.registry.modules.flatMap((m) => m.search ?? []).find((p) => p.id === group)
    const ask = (cursor?: string) => ({ limit: PAGE, cursor, paged: true, kind: group, since })
    const local = own?.local?.(q.toLowerCase(), ctx)
    return [
      ...(local ? [async () => ({ items: local })] : own ? [(cursor?: string) => own.remote!(q, ctx, ask(cursor))] : []),
      ...(inContents(group!) ? [(cursor?: string) => contents(q, ask(cursor))] : []),
    ]
  }, [ctx, group, q, since])

  const load = async (live = () => true) => {
    setState('busy')
    setError(null)
    try {
      let more = true
      for (let n = 0, brought = 0; more && (had.current.size < wanted.current || (n < 5 && !brought)); n++) {
        const { source, cursor } = at.current
        const page = await sources[source](cursor)
        if (!live()) return
        at.current = page.next ? { source, cursor: page.next } : { source: source + 1, cursor: undefined }
        more = at.current.source < sources.length
        const fresh = page.items.filter((r) => isSince(r, since) && !had.current.has(keyOf(r)) && had.current.add(keyOf(r)))
        // A short page of names is filled up from the contents.
        brought = page.next || !more ? fresh.length : 0
        if (page.note) setNote(page.note)
        setItems((was) => [...was, ...fresh])
      }
      wanted.current = 0
      setState(more ? 'more' : 'all')
    } catch (e) {
      if (!live()) return
      setError(e)
      setState('more')
    }
  }
  // The first page; the view is keyed by its search, so a stale answer
  // never lands in another's list.
  useEffect(() => {
    let live = true
    at.current = { source: 0, cursor: undefined }
    void load(() => live)
    return () => { live = false }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  useEffect(() => {
    const next = focusAt.current < 0 ? undefined : list.current?.querySelectorAll('a')[focusAt.current]
    if (!next) return
    next.focus()
    focusAt.current = -1
  }, [items])

  return (
    <>
      <Bar {...asking} said={state === 'busy' ? 'Still looking' : items.length ? results(items.length, state === 'more') : ''} />
      {items.length > 0 ? <List items={items} term={q} ref={list} /> : state === 'busy' ? <Loading /> : state === 'all' && <Nothing {...asking} />}
      {note && <p className="muted search-note" role="status">{note}</p>}
      <ErrorText error={error} />
      {(state === 'more' || (state === 'busy' && items.length > 0)) && (
        <div className="actions search-more">
          <Button busy={state === 'busy'} onClick={() => { focusAt.current = items.length; void load() }}>{error ? 'Try again' : 'Load more'}</Button>
        </div>
      )}
    </>
  )
}

// ALL stands for every answer of the page's searches: what the menu did to
// a file holds for its row in each of them.
const ALL = {}

// follow is a file's result as the menu has left the file: under its new
// name or folder, or gone.
function follow(menu: FileMenu, r: SearchResult, id: number): SearchResult[] {
  return menu.fix([{ id, name: r.title, path: '' }], ALL).map((it) => (it.path ? { ...r, title: it.name, href: routeOf(it.path), sub: placeOf(it.path) } : r))
}

const fileOf = (r: SearchResult) => (r.key?.startsWith('file ') ? Number(r.key.slice(5)) : 0)

// List is rows of links: Tab and Enter reach and open each.
function List({ items, term, kind, ref }: { items: SearchResult[]; term: string; kind?: (r: SearchResult) => string; ref?: React.Ref<HTMLUListElement> }) {
  const menu = useContext(Menu)!
  return (
    <ul className="list search-list" ref={ref}>
      {items.flatMap((was) => {
        const id = fileOf(was)
        return (id ? follow(menu, was, id) : [was]).map((r) => {
          const link = <Link href={r.href} className="list-main"><Result r={r} term={term} kind={kind?.(r)} /></Link>
          return id ? <FileRow key={keyOf(r)} menu={menu} file={{ id, name: r.title }}>{link}</FileRow> : <li key={keyOf(r)}>{link}</li>
        })
      })}
    </ul>
  )
}
