// The Library (/files/library): the books and PDFs one has opened in the
// reader, with "Continue reading" on top (the latest few one has read on
// in), then all of them latest first, each with its cover, title and
// author and how far one is. All, Books and PDFs narrow it, and so do
// one's shelves (one's own groups: a file may be on several). A file
// arrives here by being opened in the reader; taking one out keeps its
// highlights for next time. /files/library/highlights is the highlights
// hub (Highlights.tsx), a view of its own.
import { lazy, Suspense, useEffect, useState } from 'react'
import { useData } from '../../lib/data'
import { ago } from '../../lib/format'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import type { ScreenProps } from '../../shell/modules'
import { Icon } from '../../ui/icons'
import { Button, Dialog, Empty, ErrorText, IconButton, Loading, Page, ask, useAction } from '../../ui/ui'
import { urls } from '../files/fapi'
import { parent, routeOf } from '../files/paths'
import { readerApi, type LibraryItem, type Shelf } from './api'
import { InText, matches } from './LibrarySearch'
import { warmReader } from './warm'
import './reader.css'
import '../../ui/shared.css'

const Highlights = lazy(() => import('./Highlights'))

type Filter = 'all' | 'epub' | 'pdf'

// CONTINUE is how many files "Continue reading" shows.
const CONTINUE = 4

export default function LibraryRoute({ path }: ScreenProps) {
  if (path.startsWith('/files/library/highlights')) return <Suspense fallback={<Loading />}><Highlights /></Suspense>
  return <Library />
}

function Library() {
  const { data, error, reload } = useData(() => Promise.all([readerApi.library(), readerApi.shelves()]))
  const [filter, setFilter] = useState<Filter>('all')
  const [shelf, setShelf] = useState(0)
  const [shelving, setShelving] = useState<LibraryItem | null>(null)
  const [managing, setManaging] = useState(false)
  useUsable(data !== null || error !== null)
  const forget = useAction(async (it: LibraryItem) => {
    await readerApi.forget(it.file.id)
    await reload()
  })
  const all = data?.[0].items ?? []
  // The reader readied for the kinds listed, so a tap opens at once.
  const listed = [...new Set(all.map((it) => it.kind))].sort().join(',')
  useEffect(() => (listed ? warmReader(listed.split(',')) : undefined), [listed])
  const shelves = data?.[1].shelves ?? []
  // Search: the list narrowed as one types; Continue reading steps aside.
  const [q, setQ] = useState('')
  const items = all.filter((it) => (filter === 'all' || it.kind === filter) && (!shelf || it.shelves.includes(shelf)) && matches(it, q, shelves))
  // Continue reading: what one read on in last, unfinished.
  const going = filter === 'all' && !shelf && !q.trim()
    ? [...all].filter((it) => it.readAt && !it.readAt.startsWith('0001') && it.percent < 99.5).sort((a, b) => b.readAt.localeCompare(a.readAt)).slice(0, CONTINUE)
    : []
  const kinds = (
    <div className="segmented" role="tablist" aria-label="Show">
      {([['all', 'All'], ['epub', 'Books'], ['pdf', 'PDFs']] as [Filter, string][]).map(([id, label]) => (
        <button key={id} role="tab" aria-selected={filter === id} onClick={() => setFilter(id)}>{label}</button>
      ))}
    </div>
  )
  return (
    <Page title="Library" action={kinds}>
      <ErrorText error={error || forget.error} />
      {!data && !error && <Loading />}
      {data && all.length > 0 && (
        <form role="search" className="library-search" onSubmit={(e) => e.preventDefault()}>
          <input type="search" aria-label="Find in Library" placeholder="Find" value={q} onChange={(e) => setQ(e.target.value)} enterKeyHint="search" maxLength={200} />
        </form>
      )}
      {data && (
        // The shelves as a row of pills, only when there are shelves (All
        // shelves, then each); then, at the end, Shelves (make, rename,
        // remove them) and the highlights hub, as labelled subtle buttons.
        <div className="library-shelves">
          {shelves.length > 0 && (
            <div className="library-shelf-pills" role="radiogroup" aria-label="Shelf">
              <button role="radio" aria-checked={shelf === 0} onClick={() => setShelf(0)}>All shelves</button>
              {shelves.map((s) => (
                <button key={s.id} role="radio" aria-checked={shelf === s.id} onClick={() => setShelf(s.id)}>{s.name}</button>
              ))}
            </div>
          )}
          <span className="library-shelves-end">
            <Button kind="ghost" icon="list" onClick={() => setManaging(true)}>Shelves</Button>
            <Button kind="ghost" icon="highlighter" onClick={() => navigate('/files/library/highlights')}>Highlights</Button>
          </span>
        </div>
      )}
      {data && items.length === 0 && !q.trim() && (
        <Empty icon="book" text={shelf ? 'Nothing on this shelf' : filter === 'pdf' ? 'No PDFs read yet' : filter === 'epub' ? 'No books read yet' : 'Nothing read yet'}>
          {!shelf && <p className="muted">Open an EPUB book or a PDF from <Link href="/files">Files</Link> to read it here.</p>}
        </Empty>
      )}
      {going.length > 0 && (
        <section aria-label="Continue reading" className="library-continue">
          <h2 className="library-head">Continue reading</h2>
          <ul className="library-cards">
            {going.map((it) => (
              <li key={it.file.id}>
                <button onClick={() => navigate(`/reader/${it.file.id}`)} aria-label={`Continue ${it.title}`}>
                  <Cover it={it} />
                  <span className="library-card-title">{it.title}</span>
                  <span className="library-bar" aria-hidden><span style={{ width: `${it.percent}%` }} /></span>
                  <span className="muted library-card-sub">{Math.round(it.percent)}%</span>
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}
      {items.length > 0 && (
        <>
          {going.length > 0 && <h2 className="library-head">All</h2>}
          <ul className="library">
            {items.map((it) => (
              <li key={it.file.id} className="library-item">
                <button className="library-open" onClick={() => navigate(`/reader/${it.file.id}`)} aria-label={`Read ${it.title}`}>
                  <Cover it={it} />
                  <span className="library-text">
                    <span className="library-title">{it.title}</span>
                    {it.author && <span className="library-author">{it.author}</span>}
                    <span className="library-sub muted">
                      {it.kind === 'epub' ? 'Book' : 'PDF'} · {Math.round(it.percent)}% · {ago(it.openedAt)}
                      {it.marks > 0 && ` · ${it.marks} ${it.marks === 1 ? 'highlight' : 'highlights'}`}
                    </span>
                    <span className="library-bar" aria-hidden><span style={{ width: `${it.percent}%` }} /></span>
                  </span>
                </button>
                <IconButton icon="list" label="Shelves of this file" onClick={() => setShelving(it)} />
                <IconButton icon="folder" label="Show in Files" onClick={() => navigate(routeOf(parent(it.file.path)))} />
                <IconButton icon="x" label="Remove from Library" disabled={forget.busy} onClick={() => void forget.run(it)} />
              </li>
            ))}
          </ul>
        </>
      )}
      {data && q.trim() && items.length === 0 && <p className="muted">No titles found</p>}
      {data && q.trim() && <InText q={q} />}
      {shelving && <ShelveDialog item={shelving} shelves={shelves} onClose={() => setShelving(null)} onChanged={() => void reload()} />}
      {managing && <ShelvesDialog shelves={shelves} onClose={() => setManaging(false)} onChanged={() => void reload()} />}
    </Page>
  )
}

// Cover is a file's cover: a book's own (its preview, internal/preview
// epub.go) or a PDF's first page, else a book icon.
function Cover({ it }: { it: LibraryItem }) {
  const [failed, setFailed] = useState(false)
  return (
    <span className="library-cover">
      {failed
        ? <Icon name="book" size={40} />
        : <img src={urls.preview(it.file.path, 256) + '&v=' + it.file.etag} alt="" loading="lazy" onError={() => setFailed(true)} />}
    </span>
  )
}

// ShelveDialog puts a file on shelves or takes it off.
function ShelveDialog({ item, shelves, onClose, onChanged }: { item: LibraryItem; shelves: Shelf[]; onClose: () => void; onChanged: () => void }) {
  const [on, setOn] = useState(new Set(item.shelves))
  const [name, setName] = useState('')
  const toggle = useAction(async (s: number) => {
    const next = !on.has(s)
    await readerApi.shelve(s, item.file.id, next)
    setOn((was) => {
      const n = new Set(was)
      if (next) n.add(s)
      else n.delete(s)
      return n
    })
    onChanged()
  })
  const add = useAction(async () => {
    const s = await readerApi.addShelf(name.trim())
    await readerApi.shelve(s.id, item.file.id, true)
    setOn((was) => new Set(was).add(s.id))
    setName('')
    onChanged()
  })
  return (
    <Dialog open title={`Shelves: ${item.title}`} onClose={onClose}>
      <div className="stack">
        {shelves.length > 0 && (
          <ul className="library-shelf-list">
            {shelves.map((s) => (
              <li key={s.id}>
                <label><input type="checkbox" checked={on.has(s.id)} onChange={() => void toggle.run(s.id)} /> {s.name}</label>
              </li>
            ))}
          </ul>
        )}
        <form className="field-row" onSubmit={(e) => { e.preventDefault(); if (name.trim()) void add.run() }}>
          <input aria-label="New shelf" placeholder="New shelf" value={name} maxLength={100} onChange={(e) => setName(e.target.value)} />
          <Button type="submit" busy={add.busy} disabled={!name.trim()}>Add</Button>
        </form>
        <ErrorText error={toggle.error || add.error} />
        <div className="actions"><Button kind="primary" onClick={onClose}>Done</Button></div>
      </div>
    </Dialog>
  )
}

// ShelvesDialog renames and removes shelves.
function ShelvesDialog({ shelves, onClose, onChanged }: { shelves: Shelf[]; onClose: () => void; onChanged: () => void }) {
  const [names, setNames] = useState(() => Object.fromEntries(shelves.map((s) => [s.id, s.name])) as Record<number, string>)
  const save = useAction(async () => {
    for (const s of shelves) if (names[s.id]?.trim() && names[s.id].trim() !== s.name) await readerApi.renameShelf(s.id, names[s.id].trim())
    onChanged()
    onClose()
  })
  const remove = useAction(async (s: Shelf) => {
    if (!(await ask(`Remove the shelf ${s.name}? Its books stay in the Library.`, 'Remove'))) return
    await readerApi.deleteShelf(s.id)
    onChanged()
  })
  return (
    <Dialog open title="Shelves" onClose={onClose}>
      <div className="stack">
        {shelves.length === 0 && <p className="muted">No shelves yet</p>}
        {shelves.map((s) => (
          <div key={s.id} className="field-row">
            <input aria-label={`Name of ${s.name}`} value={names[s.id] ?? ''} maxLength={100} onChange={(e) => setNames({ ...names, [s.id]: e.target.value })} />
            <IconButton icon="trash" label={`Remove ${s.name}`} onClick={() => void remove.run(s)} />
          </div>
        ))}
        <ErrorText error={save.error || remove.error} />
        <div className="actions">
          <Button onClick={onClose}>Cancel</Button>
          <Button kind="primary" busy={save.busy} onClick={() => void save.run()}>Save</Button>
        </div>
      </div>
    </Dialog>
  )
}
