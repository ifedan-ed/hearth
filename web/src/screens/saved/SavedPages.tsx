// Saved pages (/files/saved), a view of Files: the pages in the person's
// own page archive (internal/savedpages), asked of it live: newest first,
// found by words in their titles, addresses and tags, or one tag's. The
// words and the tag are in the address. "Search inside pages" is the
// archive's own full-text search, slower, and can be cancelled.
// /files/saved/<id> is one page (PageView.tsx).
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useData } from '../../lib/data'
import { arrival, Link, navigate, useSearch } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import type { ScreenProps } from '../../shell/modules'
import { Badge, Button, Dialog, Empty, ErrorText, Field, Loading, Page, toast, useAction } from '../../ui/ui'
import { day, kept, listHref, pageHref, savedApi, type SavedList, type SavedPage } from './api'
import { PageView } from './PageView'
import './saved.css'

export default function SavedPages({ path }: ScreenProps) {
  const id = path.split('/')[3]
  return id ? <PageView key={id} id={id} back={kept.list ? listHref(kept.list.q, kept.list.tag) : '/files/saved'} /> : <List />
}

// was is the list as left, when it is of these words and this tag.
const was = (q: string, tag: string) => (kept.list?.q === q && kept.list.tag === tag ? kept.list : undefined)

function List() {
  const params = new URLSearchParams(useSearch())
  const q = params.get('q') ?? ''
  const tag = params.get('tag') ?? ''
  const [list, setList] = useState<SavedList | null>(() => (was(q, tag)?.list ?? null))
  const [error, setError] = useState<unknown>(null)
  const [adding, setAdding] = useState(false)
  const asked = useRef(0)
  const asking = useRef<AbortController>(undefined)
  useUsable(list !== null || error !== null)

  const load = async () => {
    const n = ++asked.current
    // Words typed on: the archive need not finish the search before.
    asking.current?.abort()
    asking.current = new AbortController()
    try {
      const l = await savedApi.list(q, tag, '', asking.current.signal)
      if (n !== asked.current) return
      setList(l)
      setError(null)
    } catch (e) {
      if (n !== asked.current) return
      setList(null)
      setError(e)
    }
  }
  // Another search or tag: the old list stays until the new one is here.
  useEffect(() => {
    // Come back to: shown at once, and left as it was.
    if (was(q, tag) && arrival() !== 'push') setList(was(q, tag)!.list)
    else void load()
    return () => { asked.current++; asking.current?.abort() }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [q, tag])
  useEffect(() => { if (list) kept.list = { q, tag, list, y: kept.list?.y ?? 0 } }, [q, tag, list])
  // Back to the list: where it was left. Any other way here starts at the top.
  useLayoutEffect(() => {
    if (arrival() !== 'push' && was(q, tag)) window.scrollTo({ top: was(q, tag)!.y, behavior: 'instant' })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  const more = useAction(async () => {
    const n = asked.current
    const l = await savedApi.list(q, tag, list!.next)
    if (n === asked.current) setList((now) => now && { ...now, items: [...now.items, ...l.items], next: l.next })
  })
  const add = <Button icon="plus" onClick={() => setAdding(true)}>Save a link</Button>
  return (
    <Page title="Saved pages" action={add}>
      <Find q={q} tag={tag} />
      <ErrorText error={error} />
      {error !== null && <div className="saved-again"><Button icon="refresh" onClick={() => void load()}>Try again</Button></div>}
      {!list && !error && <Loading />}
      {list && list.items.length === 0 && (
        <Empty icon="archive" text={q || tag ? 'No pages found' : 'No saved pages yet'} />
      )}
      {list && list.items.length > 0 && <Rows items={list.items} label="Saved pages" />}
      {list?.next && <div className="actions saved-more"><Button busy={more.busy} onClick={() => void more.run()}>Load more</Button></div>}
      <ErrorText error={more.error} />
      {q && list && !list.next && <Inside key={q} q={q} have={list.items} />}
      {adding && <AddLink onClose={() => setAdding(false)} onSent={() => setTimeout(() => void load(), 6_000)} />}
    </Page>
  )
}

// Find is the words and the tag, written into the address.
function Find({ q, tag }: { q: string; tag: string }) {
  const { data: tags } = useData(() => savedApi.tags(), [], 'saved-tags')
  const [text, setText] = useState(q)
  const typed = useRef(q)
  useEffect(() => { if (q !== typed.current.trim()) setText(q) }, [q])
  useEffect(() => {
    if (text.trim() === q) return
    const t = setTimeout(() => navigate(listHref(text.trim(), tag), true), 300)
    return () => clearTimeout(t)
  }, [text, q, tag])
  return (
    <form role="search" className="saved-find" onSubmit={(e) => { e.preventDefault(); navigate(listHref(text.trim(), tag), true) }}>
      <input type="search" aria-label="Find in Saved pages" placeholder="Find" value={text} maxLength={200} enterKeyHint="search"
        onChange={(e) => { typed.current = e.target.value; setText(e.target.value) }} />
      {(tags?.length || tag) ? (
        <select aria-label="Tag" value={tag} onChange={(e) => navigate(listHref(text.trim(), e.target.value), true)}>
          <option value="">All tags</option>
          {tag && !tags?.some((t) => t.name === tag) && <option value={tag}>{tag}</option>}
          {tags?.map((t) => <option key={t.name} value={t.name}>{`${t.name} (${t.pages})`}</option>)}
        </select>
      ) : null}
    </form>
  )
}

function Rows({ items, label }: { items: SavedPage[]; label: string }) {
  return (
    <ul className="list saved-list" aria-label={label}>
      {items.map((p) => (
        <li key={p.id}>
          <Link className="list-main" href={pageHref(p.id)} onClick={() => { if (kept.list) kept.list.y = scrollY }}>
            <span className="list-text">
              <span className="list-title">{p.title}</span>
              <span className="muted saved-sub">{[p.host, day(p.savedAt), ...p.tags].join(' · ')}</span>
            </span>
          </Link>
          {p.pending && <Badge>Saving</Badge>}
        </li>
      ))}
    </ul>
  )
}

// Inside asks the archive for the words in the pages' own text, and lists
// what the list above has not got. Leaving, or Cancel, ends the asking.
function Inside({ q, have }: { q: string; have: SavedPage[] }) {
  const [found, setFound] = useState<SavedPage[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [asking, setAsking] = useState<AbortController | null>(null)
  useEffect(() => () => asking?.abort(), [asking])
  const ask = async () => {
    const c = new AbortController()
    setError(null)
    setAsking(c)
    try {
      setFound((await savedApi.inside(q, c.signal)).items)
    } catch (e) {
      if (!c.signal.aborted) setError(e)
    }
    setAsking((now) => (now === c ? null : now))
  }
  if (!found) {
    return (
      <div className="saved-inside">
        <div className="row">
          <Button icon="search" busy={!!asking} onClick={() => void ask()}>Search inside pages</Button>
          {asking && <Button kind="ghost" onClick={() => setAsking(null)}>Cancel</Button>}
        </div>
        <ErrorText error={error} />
      </div>
    )
  }
  const known = new Set(have.map((p) => p.id))
  const fresh = found.filter((p) => !known.has(p.id))
  return (
    <section className="saved-inside" aria-label="Inside pages">
      <h2>Inside pages</h2>
      {fresh.length ? <Rows items={fresh} label="Inside pages" /> : <p className="muted" role="status">Nothing more found</p>}
    </section>
  )
}

// AddLink sends an address to the archive. One it has already opens.
function AddLink({ onClose, onSent }: { onClose: () => void; onSent: () => void }) {
  const [url, setURL] = useState('')
  const send = useAction(async () => {
    const r = await savedApi.add(url.trim())
    onClose()
    if (r.id) {
      toast('Already saved')
      navigate(pageHref(r.id))
      return
    }
    toast('Sent to the archive')
    onSent()
  })
  return (
    <Dialog open title="Save a link" onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); if (url.trim()) void send.run() }}>
        <Field label="Address" inputMode="url" autoCapitalize="none" autoCorrect="off" spellCheck={false} placeholder="https://" autoFocus maxLength={2000} value={url} onChange={(e) => setURL(e.target.value)} />
        <ErrorText error={send.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={send.busy} disabled={!url.trim()}>Save</Button>
        </div>
      </form>
    </Dialog>
  )
}
