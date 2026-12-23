// The search page (/search?q=<term>&group=<provider>): the header's
// search box at full size. All shows every group's first few, as the box
// does, each with Show all; a group (Files, Mail, Notes, ...) lists all
// of its results a page at a time with Load more, one
// provider at a time. The term and the group are in the
// address, so back, forward and a reload keep them; the pages loaded are
// not (a reload starts the group from its first page).
import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, navigate, useSearch } from '../../lib/router'
import { useRegistry } from '../../shell/registry'
import { marked } from '../../shell/marked'
import type { ScreenProps, SearchContext, SearchProvider, SearchResult } from '../../shell/modules'
import { groupHref, type Group } from '../../shell/searchAll'
import { allGroups } from './remotes'
import { Icon, useMoreIcons } from '../../ui/icons'
import { AppFrame } from '../../ui/layout'
import { Button, Empty, ErrorText, Loading, Page } from '../../ui/ui'
import './search.css'

// PAGE is how many results one Load more brings.
const PAGE = 20

// SearchScreen reads the term and the group from the address.
export default function SearchScreen({ boot }: ScreenProps) {
  const registry = useRegistry()
  const params = new URLSearchParams(useSearch())
  const q = (params.get('q') ?? '').trim()
  const group = params.get('group') ?? ''
  const providers = useMemo(() => registry.search(boot), [registry, boot])
  const ctx: SearchContext = useMemo(() => ({ user: boot.user!, apps: boot.apps.map((a) => a.id), registry }), [boot, registry])
  const provider = providers.find((p) => p.id === group)
  // Results carry any app's icon.
  useMoreIcons(true)
  return (
    <AppFrame>
      <Page title="Search">
        <Field q={q} group={provider?.id} />
        <nav className="tabs search-tabs" aria-label="Search groups">
          <Link href={groupHref(q)} className={provider ? undefined : 'active'} aria-current={provider ? undefined : 'page'}>All</Link>
          {providers.map((p) => (
            <Link key={p.id} href={groupHref(q, p.id)} className={p === provider ? 'active' : undefined} aria-current={p === provider ? 'page' : undefined}>{p.name}</Link>
          ))}
        </nav>
        {!q ? null : provider ? <GroupView key={`${provider.id}:${q}`} provider={provider} q={q} ctx={ctx} /> : <AllView q={q} providers={providers} ctx={ctx} />}
      </Page>
    </AppFrame>
  )
}

// Field is the term, written into the address as it is typed (replacing
// the entry, so back leaves the page rather than walking the letters).
function Field({ q, group }: { q: string; group?: string }) {
  const [text, setText] = useState(q)
  const typed = useRef(q)
  // Back or forward to another term: the field follows.
  useEffect(() => {
    if (q !== typed.current.trim()) setText(q)
  }, [q])
  useEffect(() => {
    if (text.trim() === q) return
    const t = setTimeout(() => navigate(groupHref(text.trim(), group), true), 300)
    return () => clearTimeout(t)
  }, [text, q, group])
  return (
    <form className="search-field search-page-field" role="search" onSubmit={(e) => { e.preventDefault(); navigate(groupHref(text.trim(), group), true) }}>
      <Icon name="search" size={20} />
      <input type="search" aria-label="Search" placeholder="Search" value={text} autoFocus={!q}
        onChange={(e) => { typed.current = e.target.value; setText(e.target.value) }} />
    </form>
  )
}

// AllView is every group's first few, as the header's box shows them: each
// group as it comes, a spinner under them until all have answered.
function AllView({ q, providers, ctx }: { q: string; providers: SearchProvider[]; ctx: SearchContext }) {
  const [groups, setGroups] = useState<Group[]>([])
  const [done, setDone] = useState(false)
  useEffect(() => {
    let now = true
    setDone(false)
    void allGroups(providers, q, ctx, (g) => now && setGroups(g)).then((g) => {
      if (!now) return
      setGroups(g)
      setDone(true)
    })
    return () => { now = false }
  }, [q, providers, ctx])
  return (
    <>
      {done && !groups.some((g) => g.items.length) && <Empty icon="search" text="No results" />}
      {groups.map((g) => (
        <section key={g.id} className="search-group" aria-labelledby={`search-g-${g.id}`}>
          <div className="search-group-head">
            <h2 id={`search-g-${g.id}`}>{g.name}</h2>
            {g.more && <Link href={groupHref(q, g.id)} className="card-link" aria-label={`Show all ${g.name}`}>Show all</Link>}
          </div>
          <Note text={g.note} />
          <Results items={g.items} />
        </section>
      ))}
      {!done && <Loading />}
    </>
  )
}

// GroupView pages through one provider: the server's pages for a remote
// one (its cursor handed back), slices of the answer for a local one.
function GroupView({ provider, q, ctx }: { provider: SearchProvider; q: string; ctx: SearchContext }) {
  const [items, setItems] = useState<SearchResult[] | null>(null)
  const [next, setNext] = useState<string | undefined>()
  // The provider's state, as its latest page gave it.
  const [note, setNote] = useState<string | undefined>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const list = useRef<HTMLUListElement>(null)
  // The first new result takes the focus after Load more, so a keyboard
  // goes on reading where the new page starts.
  const focusAt = useRef(-1)

  const load = async (cursor?: string) => {
    if (provider.local) {
      const all = provider.local(q, ctx)
      const at = Number(cursor ?? 0) || 0
      return { items: all.slice(at, at + PAGE), next: all.length > at + PAGE ? String(at + PAGE) : undefined }
    }
    const page = await provider.remote!(q, ctx, { limit: PAGE, cursor, paged: true })
    setNote(page.note)
    return page
  }
  // The first page; the view is keyed by group and term, so a stale
  // answer never lands in another's list.
  useEffect(() => {
    let live = true
    load().then((p) => { if (live) { setItems(p.items); setNext(p.next) } }, (e) => live && setError(e))
    return () => { live = false }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  const more = async () => {
    setBusy(true)
    try {
      const p = await load(next)
      focusAt.current = items?.length ?? 0
      setItems((was) => [...(was ?? []), ...p.items])
      setNext(p.next)
      setError(null)
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }
  useEffect(() => {
    if (focusAt.current < 0) return
    list.current?.querySelectorAll('a')[focusAt.current]?.focus()
    focusAt.current = -1
  }, [items])

  if (error && !items) return <ErrorText error={error} />
  if (!items) return <Loading />
  if (!items.length) return <><Empty icon="search" text="No results" /><Note text={note} /></>
  return (
    <section className="search-group" aria-label={provider.name}>
      <Note text={note} />
      <Results items={items} ref={list} />
      <ErrorText error={error} />
      {next && <div className="actions search-more"><Button onClick={() => void more()} busy={busy}>Load more</Button></div>}
    </section>
  )
}

// Note is a provider's state beside its results (SearchPage.note).
function Note({ text }: { text?: string }) {
  return text ? <p className="muted search-note" role="status">{text}</p> : null
}

// Results are rows of links: Tab and Enter reach and open each.
function Results({ items, ref }: { items: SearchResult[]; ref?: React.Ref<HTMLUListElement> }) {
  return (
    <ul className="list search-list" ref={ref}>
      {items.map((r, i) => (
        <li key={r.href + '\u0000' + r.title + i}>
          <Link href={r.href} className="list-main">
            <span className="list-icon"><Icon name={r.icon} size={20} /></span>
            <span className="list-text">
              <span className="list-title">{r.title}</span>
              {r.sub && <span className="muted list-meta">{r.sub}</span>}
              {r.snippet && <span className="search-snippet">{marked(r.snippet)}</span>}
            </span>
          </Link>
        </li>
      ))}
    </ul>
  )
}
