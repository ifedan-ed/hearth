// Contacts: address books and groups beside a searchable list, and the
// contact itself (details, editor) beside that; on a phone one of them at
// a time. The whole list is loaded once (a summary per card) and searched
// in the browser, so typing filters at once; a change anywhere (this tab,
// another, a phone syncing over CardDAV) reloads it through the event
// stream. Other contacts (people written to who are in no address book,
// kept by Mail) are listed beside the books, each with Add to contacts and
// Delete, and the list can be switched off there.
import { useCallback, useEffect, useMemo, useRef, useState, type ChangeEvent } from 'react'
import { api, ApiError } from '../../api/client'
import { leaveTo } from '../../ui/leave'
import { currentBoot } from '../../lib/boot'
import { on, onCatchUp } from '../../lib/events'
import { Link, match, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useSeen } from '../../lib/seen'
import { useKept } from '../../lib/kept'
import { Icon } from '../../ui/icons'
import { ask, Avatar, Button, Dialog, Empty, ErrorText, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { CollectionDialog, collections, Dot, ShareDialog, type Collection } from '../pim/collections'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { capi, contactPath, exportURL, keyOf, matches, photoURL, type GroupCount, type ImportResult, type Other, type Others, type Ref, type Summary } from './capi'
import { Details } from './Details'
import { Duplicates } from './Duplicates'
import { Editor } from './Editor'
import { useRows } from '../../ui/find'
import { AppFrame, AppNavigation, NavCaption, NavItem, NavToggle } from '../../ui/layout'
import '../pim/pim.css'
import './contacts.css'

type Filter = { kind: 'all' } | { kind: 'group'; name: string } | { kind: 'book'; id: number } | { kind: 'other' }

// The screen's routes: the list alone, a contact, its editor, a new
// contact, the duplicates finder.
function route(path: string) {
  let m
  if ((m = match('/contacts/c/:book/:uri/edit', path))) return { view: 'edit' as const, ref: { book: Number(m.book), uri: m.uri } }
  if ((m = match('/contacts/c/:book/:uri', path))) return { view: 'show' as const, ref: { book: Number(m.book), uri: m.uri } }
  if (path === '/contacts/new') return { view: 'new' as const, ref: null }
  if (path === '/contacts/duplicates') return { view: 'dupes' as const, ref: null }
  return { view: 'list' as const, ref: null }
}

const NONE: never[] = []

export default function Contacts({ path }: { path: string }) {
  const r = route(path)
  const [list, setList] = useSeen<Summary[] | null>('contacts', null)
  const [groups, setGroups] = useSeen<GroupCount[]>('contact-groups', NONE)
  const [books, setBooks] = useSeen<Collection[]>('address-books', NONE)
  // null: Mail could not say (no Other contacts entry).
  const [others, setOthers] = useSeen<Others | null>('other-contacts', null)
  const [filter, setFilter] = useKept<Filter>('filter', { kind: 'all' })
  const [q, setQ] = useKept('words', '')
  const [error, setError] = useState<unknown>(null)
  const [dialog, setDialog] = useState<null | { kind: 'book'; edit: Collection | null } | { kind: 'share'; coll: Collection } | { kind: 'import'; book?: number } | { kind: 'group'; from: string }>(null)
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; actions: MenuAction[] } | null>(null)

  const load = useCallback(async () => {
    try {
      const [l, g, b, o] = await Promise.all([capi.list(), capi.groups(), collections('addressbook'), capi.others().catch(() => null)])
      setList(l)
      setGroups(g)
      setBooks(b)
      setOthers(o)
      setError(null)
    } catch (e) {
      setError(e)
    }
  }, [])
  useEffect(() => {
    void load()
  }, [load])
  useUsable(list !== null)

  // Live: any change to an address book this person sees reloads the
  // summaries (debounced: an import is many changes).
  const bookIDs = useRef(new Set<number>())
  bookIDs.current = new Set(books.map((b) => b.id))
  useEffect(() => {
    let t: ReturnType<typeof setTimeout> | undefined
    const later = () => {
      clearTimeout(t)
      t = setTimeout(() => void load(), 250)
    }
    const offs = [
      on('pim.object', (d) => bookIDs.current.has(d.collection) && later()),
      on('pim.collection', () => later()),
      // The stream back after failing (a restart, a phone waking).
      onCatchUp(later),
    ]
    return () => {
      offs.forEach((f) => f())
      clearTimeout(t)
    }
  }, [load])

  const visibleBooks = useMemo(() => new Set(books.filter((b) => !b.hidden).map((b) => b.id)), [books])
  const shown = useMemo(() => (list ?? []).filter((c) => {
    if (!visibleBooks.has(c.book) && !(filter.kind === 'book' && filter.id === c.book)) return false
    if (filter.kind === 'group' && !(c.groups ?? []).some((g) => g.toLowerCase() === filter.name.toLowerCase())) return false
    if (filter.kind === 'book' && c.book !== filter.id) return false
    return matches(c, q)
  }), [list, filter, q, visibleBooks])

  const shownOthers = useMemo(() => {
    const words = q.toLowerCase().split(/\s+/).filter(Boolean)
    return (others?.contacts ?? []).filter((o) => words.every((w) => o.email.includes(w) || o.name.toLowerCase().includes(w)))
  }, [others, q])
  // The words are looked for above, in more than the row says.
  const pages = useRows(list && shown, () => '', '', { open: r.ref ? keyOf(r.ref) : '', is: (c) => !!r.ref && keyOf(c) === keyOf(r.ref) })
  const otherPages = useRows(others && shownOthers, () => '', '', { name: 'others' })
  const show = (f: Filter) => { setFilter(f); pages.go(1, true) }
  const dropOther = (o: Other) => setOthers((x) => x && { ...x, contacts: x.contacts.filter((c) => c.email !== o.email) })
  // Add to contacts: a card in the default book; the server takes the
  // address out of Other contacts.
  const addOther = async (o: Other) => {
    dropOther(o)
    try {
      await capi.addOther(o)
      toast(`${o.name || o.email} added to contacts`)
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not add it')
    }
    void load()
  }
  const deleteOther = async (o: Other) => {
    dropOther(o)
    try {
      await capi.deleteOther(o.email)
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not delete it')
      void load()
    }
  }
  // Off deletes every one, so it asks first.
  const switchOthers = async () => {
    if (!others) return
    if (others.enabled && !(await ask('Turning this off deletes your Other contacts.', 'Turn off'))) return
    try {
      setOthers(await capi.setOthers(!others.enabled))
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not change it')
    }
  }

  const writableBooks = books.filter((b) => b.writable)
  const defaultBook = filter.kind === 'book' && writableBooks.some((b) => b.id === filter.id) ? filter.id : writableBooks[0]?.id

  // Optimistic delete: gone from the list at once, back if refused.
  const remove = async (c: Ref & { fn: string; etag: string }) => {
    if (!(await ask(`Delete ${c.fn}? This cannot be undone.`, 'Delete'))) return
    const before = list
    setList((xs) => xs?.filter((x) => keyOf(x) !== keyOf(c)) ?? null)
    if (r.ref && keyOf(r.ref) === keyOf(c)) navigate('/contacts', true)
    try {
      await capi.remove(c, c.etag)
      toast(`Deleted ${c.fn}`)
    } catch (e) {
      setList(before)
      toast(e instanceof ApiError ? e.message : 'Could not delete')
    }
  }

  const bookMenu = (e: React.MouseEvent, b: Collection) => {
    e.preventDefault()
    const at = { x: e.clientX, y: e.clientY }
    setMenu({ at, actions: [
      { label: 'Edit', icon: 'pencil', run: () => setDialog({ kind: 'book', edit: b }) },
      { label: 'Share', icon: 'share', run: () => setDialog({ kind: 'share', coll: b }), hidden: !b.owned },
      { label: 'Import contacts', icon: 'upload', run: () => setDialog({ kind: 'import', book: b.id }), hidden: !b.writable },
      { label: 'Download', icon: 'download', run: () => location.assign(exportURL(b.id)) },
      { label: b.hidden ? 'Show in lists' : 'Hide from lists', icon: 'list', run: () => void toggleHidden(b) },
      'sep',
      { label: b.owned ? 'Delete' : 'Leave', icon: 'trash', danger: true, run: () => void deleteBook(b) },
    ] })
  }
  const toggleHidden = async (b: Collection) => {
    setBooks((xs) => xs.map((x) => (x.id === b.id ? { ...x, hidden: !b.hidden } : x)))
    try {
      await api('PATCH', `/pim/collections/${b.id}`, { name: b.name, color: b.color, description: b.description, order: b.order, hidden: !b.hidden })
    } catch (e) {
      setBooks((xs) => xs.map((x) => (x.id === b.id ? b : x)))
      toast(e instanceof ApiError ? e.message : 'Could not change it')
    }
  }
  const deleteBook = async (b: Collection) => {
    const text = b.owned ? `Delete the address book ${b.name} and every contact in it?` : `Stop seeing ${b.name}?`
    if (!(await ask(text, b.owned ? 'Delete' : 'Leave'))) return
    try {
      await api('DELETE', `/pim/collections/${b.id}`)
      if (filter.kind === 'book' && filter.id === b.id) setFilter({ kind: 'all' })
      void load()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not delete it')
    }
  }
  const groupMenu = (e: React.MouseEvent, g: GroupCount) => {
    e.preventDefault()
    setMenu({ at: { x: e.clientX, y: e.clientY }, actions: [
      { label: 'Rename', icon: 'pencil', run: () => setDialog({ kind: 'group', from: g.name }) },
      { label: 'Remove group', icon: 'trash', danger: true, run: () => void removeGroup(g) },
    ] })
  }
  const removeGroup = async (g: GroupCount) => {
    if (!(await ask(`Remove the group ${g.name}? Its ${g.count} contacts stay; only the group goes.`, 'Remove'))) return
    const refs = (list ?? []).filter((c) => (c.groups ?? []).some((x) => x.toLowerCase() === g.name.toLowerCase()))
    try {
      await capi.members(g.name, false, refs.map((c) => ({ book: c.book, uri: c.uri })))
      if (filter.kind === 'group' && filter.name === g.name) setFilter({ kind: 'all' })
      void load()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not remove it')
    }
  }

  const pane = r.view === 'show' && r.ref ? <Details key={keyOf(r.ref)} ref_={r.ref} books={books} groups={groups} onDelete={remove} onChanged={load} />
    : r.view === 'edit' && r.ref ? <Editor key={'e' + keyOf(r.ref)} ref_={r.ref} books={books} groups={groups} onSaved={load} />
    : r.view === 'new' ? <Editor key="new" ref_={null} books={books} groups={groups} defaultBook={defaultBook} presetGroup={filter.kind === 'group' ? filter.name : undefined} onSaved={load} />
    : r.view === 'dupes' ? <Duplicates books={books} onChanged={load} />
    : null

  const filterTitle = filter.kind === 'group' ? filter.name : filter.kind === 'book' ? (books.find((b) => b.id === filter.id)?.name ?? 'Contacts') : filter.kind === 'other' ? 'Other contacts' : 'All contacts'
  return (
    <AppFrame className={`contacts${pane ? ' has-pane' : ''}`} navigation={
      <AppNavigation label="Address books and groups"
        top={<Button kind="primary" icon="plus" className="nav-new" onClick={() => leaveTo('/contacts/new')} disabled={!defaultBook}>New contact</Button>}
        footer={<>
          <NavItem name="Find duplicates" icon="merge" onClick={() => leaveTo('/contacts/duplicates')} active={r.view === 'dupes'} />
          <NavItem name="Import" icon="upload" onClick={() => setDialog({ kind: 'import' })} disabled={writableBooks.length === 0} />
        </>}>
        <NavItem name="All contacts" icon="contacts" active={filter.kind === 'all'} onClick={() => show({ kind: 'all' })}
          count={list?.filter((c) => visibleBooks.has(c.book)).length ?? ''} />
        {groups.length > 0 && <NavCaption title="Groups" />}
        {groups.map((g) => (
          <NavItem key={g.name} name={g.name} icon="users" count={g.count} active={filter.kind === 'group' && filter.name === g.name}
            onClick={() => show({ kind: 'group', name: g.name })} onContextMenu={(e) => groupMenu(e, g)}
            actions={<IconButton icon="more" label={`Actions for ${g.name}`} onClick={(e) => groupMenu(e, g)} />} />
        ))}
        <NavCaption title="Address books" action={currentBoot()?.user?.kind !== 'guest' && <IconButton icon="plus" label="New address book" onClick={() => setDialog({ kind: 'book', edit: null })} />} />
        {books.map((b) => (
          <NavItem key={b.id} name={<>{b.name}{!b.owned && <span className="muted"> · {b.owner}</span>}</>} lead={<Dot color={b.color} />}
            dim={b.hidden} active={filter.kind === 'book' && filter.id === b.id} onClick={() => show({ kind: 'book', id: b.id })} onContextMenu={(e) => bookMenu(e, b)}
            actions={<IconButton icon="more" label={`Actions for ${b.name}`} onClick={(e) => bookMenu(e, b)} />} />
        ))}
        {others !== null && <NavItem name="Other contacts" icon="history" count={others.enabled ? others.contacts.length : ''} active={filter.kind === 'other'} onClick={() => show({ kind: 'other' })} />}
      </AppNavigation>
    }>
      <div className="contacts-body">
      <section className="clist-col" aria-label={filterTitle}>
        <div className="clist-head">
          <NavToggle />
          <div className="search-field">
            <Icon name="search" size={18} />
            <input type="search" placeholder="Search contacts" aria-label="Search contacts" value={q} onChange={(e) => { setQ(e.target.value); pages.go(1, true); otherPages.go(1, true) }} />
          </div>
          <span className="only-phone"><IconButton icon="plus" label="New contact" onClick={() => leaveTo('/contacts/new')} disabled={!defaultBook} /></span>
        </div>
        {list !== null && <ErrorText error={error} />}
        {filter.kind === 'other' && others ? (<>
          <div className="other-switch">
            <span>Keep people you write to</span>
            <button type="button" role="switch" className="switch" aria-checked={others.enabled} aria-label="Keep people you write to" onClick={() => void switchOthers()}><span /></button>
          </div>
          {!others.enabled ? <div className="clist-empty"><Empty icon="history" text="Other contacts are off" /></div>
            : shownOthers.length === 0 ? <div className="clist-empty"><Empty icon="history" text={q ? 'No contact matches' : 'Nobody yet'} /></div>
            : <><OtherList key={otherPages.page} items={otherPages.rows} onAdd={(o) => void addOther(o)} onDelete={(o) => void deleteOther(o)} />{otherPages.pager}</>}
        </>) : list === null ? error ? <NotNow error={error} retry={load} /> : <Loading /> : shown.length === 0 ? (
          <div className="clist-empty">
            <Empty icon="contacts" text={q ? 'No contact matches' : filter.kind === 'group' ? 'Nobody in this group' : 'No contacts yet'}>
              {!q && defaultBook && <Button icon="upload" onClick={() => setDialog({ kind: 'import' })}>Import a vCard file</Button>}
            </Empty>
          </div>
        ) : <><ContactList key={pages.page} items={pages.rows} selected={r.ref ? keyOf(r.ref) : ''} />{pages.pager}</>}
      </section>

      {pane && <section className="cpane">{pane}</section>}

      {menu && <RowMenu at={menu.at} actions={menu.actions} close={() => setMenu(null)} />}
      <CollectionDialog open={dialog?.kind === 'book'} kind="addressbook" edit={dialog?.kind === 'book' ? dialog.edit : null}
        onClose={() => setDialog(null)} onSaved={() => void load()} />
      <ShareDialog coll={dialog?.kind === 'share' ? dialog.coll : null} onClose={() => setDialog(null)} />
      <ImportDialog open={dialog?.kind === 'import'} books={writableBooks} initial={(dialog?.kind === 'import' && dialog.book) || defaultBook} onClose={() => setDialog(null)} onDone={() => void load()} />
      <RenameGroup from={dialog?.kind === 'group' ? dialog.from : ''} onClose={() => setDialog(null)} onDone={(to) => {
        if (filter.kind === 'group' && dialog?.kind === 'group' && filter.name === dialog.from) setFilter({ kind: 'group', name: to })
        void load()
      }} />
      </div>
    </AppFrame>
  )
}

function ContactList({ items, selected }: { items: Summary[]; selected: string }) {
  const box = useRef<HTMLDivElement>(null)
  // The open contact is in view.
  useEffect(() => { box.current?.querySelector('.crow.active')?.scrollIntoView({ block: 'nearest' }) }, [selected])
  return (
    <div ref={box} className="clist" role="list" aria-label="Contacts">
      {items.map((c) => {
        const k = keyOf(c)
        return (
          <Link key={k} href={contactPath(c)} role="listitem" className={`crow${k === selected ? ' active' : ''}`} aria-current={k === selected ? 'true' : undefined}>
            <Photo c={c} size={40} />
            <span className="crow-text">
              <span className="crow-name">{c.fn}</span>
              <span className="crow-sub">{c.email || c.phone || c.org || ''}</span>
            </span>
          </Link>
        )
      })}
    </div>
  )
}

// OtherList is the Other contacts: a name and address, how many sent
// messages it was on, Add to contacts and Delete.
function OtherList({ items, onAdd, onDelete }: { items: Other[]; onAdd: (o: Other) => void; onDelete: (o: Other) => void }) {
  return (
    <div className="clist" role="list" aria-label="Other contacts">
      {items.map((o) => (
        <div key={o.email} role="listitem" className="crow">
          <Avatar name={o.name || o.email} size={40} />
          <span className="crow-text">
            <span className="crow-name">{o.name || o.email}</span>
            <span className="crow-sub">{o.name ? `${o.email} · ` : ''}{o.uses === 1 ? '1 message' : `${o.uses} messages`}</span>
          </span>
          <IconButton icon="userPlus" label={`Add ${o.name || o.email} to contacts`} onClick={() => onAdd(o)} />
          <IconButton icon="trash" label={`Delete ${o.name || o.email}`} onClick={() => onDelete(o)} />
        </div>
      ))}
    </div>
  )
}

// Photo is a contact's picture, or initials on a colour when it has none.
export function Photo({ c, size }: { c: { book: number; uri: string; etag: string; fn: string; hasPhoto: boolean }; size: number }) {
  const [failed, setFailed] = useState(false)
  if (c.hasPhoto && !failed) {
    return <img className="cphoto" src={photoURL(c, c.etag, size > 64 ? 256 : 64)} alt="" width={size} height={size} loading="lazy" decoding="async" onError={() => setFailed(true)} />
  }
  return <Avatar name={c.fn} size={size} />
}

// ImportDialog reads a .vcf file into an address book and says how it
// went, card by card for the ones it could not take.
function ImportDialog({ open, books, initial, onClose, onDone }: { open: boolean; books: Collection[]; initial?: number; onClose: () => void; onDone: () => void }) {
  const [book, setBook] = useState<number | undefined>(initial)
  const [file, setFile] = useState<File | null>(null)
  const [res, setRes] = useState<ImportResult | null>(null)
  useEffect(() => {
    if (open) {
      setBook(initial ?? books[0]?.id)
      setFile(null)
      setRes(null)
    }
    // Only when it opens: the books reload after an import, which must
    // not clear the result being shown.
  }, [open]) // eslint-disable-line react-hooks/exhaustive-deps
  const act = useAction(async () => {
    if (!file || !book) return
    const r = await capi.import(book, file)
    setRes(r)
    onDone()
  })
  return (
    <Dialog open={open} title="Import contacts" onClose={onClose}>
      {res ? (
        <div className="stack">
          <p>{res.created} added, {res.updated} updated{(res.failed?.length ?? 0) > 0 ? `, ${res.failed!.length} not imported` : ''}.</p>
          {(res.failed?.length ?? 0) > 0 && (
            <ul className="import-failed">
              {res.failed!.map((f) => <li key={f.index}><strong>{f.name || `Contact ${f.index}`}</strong>: {f.reason}</li>)}
            </ul>
          )}
          <div className="actions"><Button kind="primary" onClick={onClose}>Done</Button></div>
        </div>
      ) : (
        <form className="stack" onSubmit={(e) => { e.preventDefault(); void act.run() }}>
          <div className="field">
            <label htmlFor="imp-file">A vCard file (.vcf)</label>
            <input id="imp-file" type="file" accept=".vcf,.vcard,text/vcard,text/x-vcard" onChange={(e: ChangeEvent<HTMLInputElement>) => setFile(e.target.files?.[0] ?? null)} />
          </div>
          <div className="field">
            <label htmlFor="imp-book">Into</label>
            <select id="imp-book" value={book ?? ''} onChange={(e) => setBook(Number(e.target.value))}>
              {books.map((b) => <option key={b.id} value={b.id}>{b.name}</option>)}
            </select>
          </div>
          <ErrorText error={act.error} />
          <div className="actions">
            <Button type="button" onClick={onClose}>Cancel</Button>
            <Button kind="primary" type="submit" busy={act.busy} disabled={!file || !book}>Import</Button>
          </div>
        </form>
      )}
    </Dialog>
  )
}

function RenameGroup({ from, onClose, onDone }: { from: string; onClose: () => void; onDone: (to: string) => void }) {
  const [to, setTo] = useState('')
  useEffect(() => setTo(from), [from])
  const act = useAction(async () => {
    await capi.renameGroup(from, to.trim())
    onDone(to.trim())
    onClose()
  })
  return (
    <Dialog open={from !== ''} title="Rename group" onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void act.run() }}>
        <div className="field">
          <label htmlFor="grp-name">Name</label>
          <input id="grp-name" value={to} onChange={(e) => setTo(e.target.value)} maxLength={200} required autoFocus />
        </div>
        <ErrorText error={act.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={act.busy} disabled={!to.trim() || to.trim() === from}>Rename</Button>
        </div>
      </form>
    </Dialog>
  )
}
