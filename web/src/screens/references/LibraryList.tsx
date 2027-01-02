// A library's records as one long list: the whole library comes in one
// answer (small rows, RefRow) and is shown by pages (useRows),
// so sorting and filtering by a tag happen at once on the client and a
// library of 10,000 records scrolls without delay. Searching asks the
// server (titles, authors, abstracts, notes and identifiers are searched
// there), a moment after typing stops. Records select as every list does
// (ui/selection: the box on hover, Ctrl, Shift, the keys, press and hold
// on a phone) and are acted on together: a collection, the trash, export.
// On a computer rows are dragged onto a collection in the navigation.
//
// A collection shows its own records, or with those of the collections
// under it (Show items from subcollections, remembered). A search covers
// what is shown, the whole library, or collections chosen (the scope
// beside the search box, shown while searching).
import { useEffect, useMemo, useState, type DragEvent } from 'react'
import { flushSync } from 'react-dom'
import { useMedia } from '../../lib/media'
import { goBack, navigate } from '../../lib/router'
import { useKept } from '../../lib/kept'
import { useSeen } from '../../lib/seen'
import { lazyScreen } from '../../shell/modules'
import { Icon } from '../../ui/icons'
import { NavToggle } from '../../ui/layout'
import { RowMenu } from '../../ui/rowmenu'
import { arraySource, SelectionBar, SelectMark, useBarAtFoot, useSelection, type BarAction } from '../../ui/selection'
import { useRows } from '../../ui/find'
import { ask, Button, Empty, ErrorText, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { closePanel, useLeaveGuard, useLinksAsk } from '../../ui/leave'
import { DRAG_RECORDS } from './CollectionTree'
import { CollectionPicker, ScopeDialog } from './dialogs'
import { placePath, type Place, type SearchScope } from './ReferencesScreen'
import { rapi, type Collection, type Library, type ListScope, type Row } from './rapi'

const RecordPanel = lazyScreen(() => import('./RecordPanel'))

type Sort = 'added' | 'title' | 'author' | 'year'

// One collator for every comparison: a.localeCompare(b, ...) builds one
// per call, which made sorting 10,000 titles take over half a second.
const collator = new Intl.Collator(undefined, { sensitivity: 'base', numeric: true })

const sorters: Record<Sort, (a: Row, b: Row) => number> = {
  added: (a, b) => (a.added < b.added ? 1 : a.added > b.added ? -1 : b.id - a.id),
  title: (a, b) => collator.compare(a.title, b.title),
  author: (a, b) => collator.compare(a.authors, b.authors) || (a.year ?? 0) - (b.year ?? 0),
  year: (a, b) => (b.year ?? 0) - (a.year ?? 0) || collator.compare(a.title, b.title),
}

function readSort(): Sort {
  try {
    const s = localStorage.getItem('hearth.references.sort')
    if (s && s in sorters) return s as Sort
  } catch { /* private mode: the default */ }
  return 'added'
}

type Props = {
  place: Place
  library: Library
  collections: Collection[]
  tag: string
  version: number
  canEdit: boolean
  canDelete: boolean
  deep: boolean
  setDeep: (v: boolean) => void
  scope: SearchScope
  setScope: (s: SearchScope) => void
  onChanged: () => void
  onExport: (ids: number[]) => void
  onAdd: () => void
}

export function LibraryList({ place, library, collections, tag, version, canEdit, canDelete, deep, setDeep, scope, setScope, onChanged, onExport, onAdd }: Props) {
  const [error, setError] = useState<unknown>(null)
  const [words, setWords] = useKept('words', '')
  const [query, setQuery] = useState(words.trim())
  const [sort, setSort] = useState<Sort>(readSort)
  const [moving, setMoving] = useState(false)
  const [choosing, setChoosing] = useState(false)
  const [viewMenu, setViewMenu] = useState<{ x: number; y: number } | null>(null)
  const fine = useMedia('(hover: hover) and (pointer: fine)')
  const trash = place.view === 'trash'
  const unfiled = place.view === 'unfiled'

  // Typing searches a moment after it stops.
  useEffect(() => {
    const t = setTimeout(() => setQuery(words.trim()), 250)
    return () => clearTimeout(t)
  }, [words])
  // What is shown, and what a search covers (scope).
  const here: ListScope = trash ? { trash } : unfiled ? { unfiled } : place.coll ? { collections: [place.coll], deep } : {}
  const searched: ListScope = !query || trash || scope.kind === 'here' ? here : scope.kind === 'all' ? {} : { collections: scope.ids, deep: true }
  const asked = JSON.stringify(searched)
  // Another list is never drawn as the one before; what a search finds is
  // not the list.
  const [rows, setRows] = useSeen<Row[] | null>(query ? '' : `refs:${library.id}:${asked}`, null)
  useEffect(() => {
    let live = true
    rapi.items(library.id, { ...(JSON.parse(asked) as ListScope), q: query || undefined }).then(
      (r) => { if (live) { setRows(r); setError(null) } },
      (e) => { if (live) setError(e) },
    )
    return () => { live = false }
  }, [library.id, asked, query, version, setRows])
  // A record's panel is fetched once the list is here, not with the first
  // record.
  const listed = !!rows
  useEffect(() => { if (listed) RecordPanel.ahead?.() }, [listed])

  const all = useMemo(() => {
    const list = (rows ?? []).filter((r) => !tag || (r.tags ?? []).includes(tag))
    return query ? list : [...list].sort(sorters[sort])
  }, [rows, tag, sort, query])
  // The words are looked for by the server; the answer is shown by pages.
  const pages = useRows(rows && all, () => '', '', { open: place.record, is: (r) => r.id === place.record })
  const shown = pages.rows

  const setSorted = (s: Sort) => {
    setSort(s)
    pages.go(1, true)
    try { localStorage.setItem('hearth.references.sort', s) } catch { /* not kept */ }
  }
  // An edit or a note of the open record not saved yet is asked about
  // before the record is left, also by Back and the navigation's links.
  const [unsaved, setUnsaved] = useState(false)
  const question = 'Discard your unsaved changes to this reference?'
  const list = placePath({ ...place, record: 0 })
  useLeaveGuard(unsaved, list, question, {
    busy: false,
    back: () => {
      // The page no longer asks about itself as it is left.
      flushSync(() => setUnsaved(false))
      goBack(list, true)
    },
  })
  const leave = async (go: () => void) => { if (!unsaved || (await ask(question, 'Discard'))) go() }
  useLinksAsk(unsaved, (_, press) => void leave(press))
  const open = (id: number) => { if (id !== place.record) void leave(() => navigate(placePath({ ...place, record: id }), place.record > 0)) }
  const close = () => void leave(() => closePanel(list))
  const source = useMemo(() => arraySource(all, (r) => r.id), [all])
  const sel = useSelection({ source, version: all, reset: `${library.id}/${place.coll}/${trash}`, paged: pages.paged, open: (i) => open(all[i].id) })
  const foot = useBarAtFoot()
  const ids = sel.selected()
  const { toggle, extendTo } = sel

  // What the bar's actions and Empty trash do, a refusal shown above the list.
  const act = useAction((f: () => Promise<void>) => f())
  const toTrash = async () => {
    if (!(await ask(`Move ${ids.length === 1 ? 'this reference' : ids.length + ' references'} to the trash?`, 'Move to trash'))) return
    await rapi.trash(library.id, ids)
    sel.clear()
    toast(`${ids.length === 1 ? 'Reference' : ids.length + ' references'} moved to the trash`, { label: 'Undo', run: () => void rapi.restore(library.id, ids).then(onChanged, (e) => toast((e as Error).message)) })
    onChanged()
  }
  const restore = async () => {
    await rapi.restore(library.id, ids)
    sel.clear()
    onChanged()
  }
  const empty = async () => {
    if (!(await ask('Delete every reference in the trash for good? Their files stay in Files.', 'Empty trash'))) return
    await rapi.emptyTrash(library.id)
    onChanged()
  }
  // A row dragged onto a collection: the selection when the row is in
  // it, else the row alone.
  const dragStart = (e: DragEvent, r: Row) => {
    const list = sel.keys.has(r.id) ? ids : [r.id]
    e.dataTransfer.setData(DRAG_RECORDS, JSON.stringify({ ids: list }))
    e.dataTransfer.effectAllowed = 'copy'
  }
  const removeFromCollection = async () => {
    await rapi.batch(library.id, { ids, removeFrom: place.coll })
    sel.clear()
    onChanged()
  }

  const actions: BarAction[] = trash
    ? [{ label: 'Restore', icon: 'restore', hidden: !canEdit, run: () => void act.run(restore) }]
    : [
      { label: 'Add to collection', icon: 'folder', hidden: !canEdit, run: () => setMoving(true) },
      { label: 'Remove from collection', icon: 'x', hidden: !canEdit || !place.coll, run: () => void act.run(removeFromCollection) },
      { label: 'Export', icon: 'download', run: () => onExport(ids) },
      { label: 'Move to trash', icon: 'trash', danger: true, hidden: !canDelete, run: () => void act.run(toTrash) },
    ]
  const bar = <SelectionBar sel={sel} actions={actions} label="Selected references" />

  const title = trash ? 'Trash' : unfiled ? 'Unfiled' : place.coll ? collections.find((c) => c.id === place.coll)?.name ?? 'Collection' : library.name
  const hasKids = place.coll > 0 && collections.some((c) => c.parent === place.coll)
  // The scope beside the search box, while searching (or when chosen).
  const scopeShown = !trash && (words.trim() !== '' || scope.kind === 'chosen')
  const scopeValue = scope.kind === 'chosen' ? 'chosen' : scope.kind === 'all' && (place.coll || unfiled) ? 'all' : 'here'

  return (
    <div className={`ref-body${place.record ? ' has-record' : ''}`}>
      <div className="ref-list-col">
        {sel.selecting && !foot ? bar : <>
        <div className="ref-head">
          <NavToggle />
          <h1 className="ref-title" title={title}>{title}</h1>
          <label className="ref-search">
            <Icon name="search" size={18} />
            <input type="search" value={words} onChange={(e) => { setWords(e.target.value); pages.go(1, true) }} placeholder="Search references" aria-label="Search references" />
          </label>
          {scopeShown && (
            <select className="ref-scope" value={scopeValue} aria-label="Search in" onChange={(e) => {
              const v = e.target.value
              if (v === 'pick') setChoosing(true)
              else setScope({ kind: v === 'all' ? 'all' : 'here', ids: [] })
            }}>
              {place.coll > 0 && <option value="here">This collection</option>}
              {unfiled && <option value="here">Unfiled</option>}
              <option value={place.coll || unfiled ? 'all' : 'here'}>All references</option>
              {scope.kind === 'chosen' && <option value="chosen">{scope.ids.length === 1 ? '1 collection' : `${scope.ids.length} collections`}</option>}
              {collections.length > 0 && <option value="pick">Choose collections…</option>}
            </select>
          )}
          {!query && (
            <select className="ref-sort" value={sort} onChange={(e) => setSorted(e.target.value as Sort)} aria-label="Sort">
              <option value="added">Date added</option>
              <option value="title">Title</option>
              <option value="author">First author</option>
              <option value="year">Year</option>
            </select>
          )}
          {shown.length > 0 && <IconButton icon="select" label="Select" onClick={sel.enter} />}
          {hasKids && <IconButton icon="more" label="View" onClick={(e) => {
            const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
            setViewMenu({ x: r.left, y: r.bottom })
          }} />}
          {trash && canDelete && (rows?.length ?? 0) > 0 && <Button kind="ghost" icon="trash" onClick={() => void act.run(empty)}>Empty trash</Button>}
        </div>
        {bar}</>}
        <ErrorText error={act.error ?? error} />
        <div className="ref-list" role="grid" aria-label="References" aria-busy={rows === null && !error} {...sel.listProps}>
          {rows === null ? error ? <Button onClick={onChanged}>Try again</Button> : <Loading /> : all.length === 0 ? (
            query ? <Empty icon="search" text="No references match" />
              : trash ? <Empty icon="trash" text="The trash is empty" />
                : unfiled ? <Empty icon="inbox" text="Every reference is in a collection" />
                : <Empty icon="references" text="No references yet">{canEdit && <Button kind="primary" icon="plus" onClick={onAdd}>Add reference</Button>}</Empty>
          ) : (
            <div key={pages.page}>
              {shown.map((r, k) => { const i = pages.paged.first + k; return (
                  <div key={r.id} role="row" {...sel.rowProps(i)} aria-current={place.record === r.id || undefined}
                    draggable={fine && canEdit && !trash} onDragStart={(e) => dragStart(e, r)}
                    className={`ref-row${place.record === r.id ? ' active' : ''}`} onClick={() => open(r.id)}>
                    <span className="ref-check sel-slot" role="gridcell">
                      <SelectMark on={sel.keys.has(r.id)} tab={sel.focus === i} label={r.title || 'reference'} onPick={(shift) => (shift ? extendTo(i) : toggle(i))} />
                    </span>
                    <button type="button" className="ref-row-main" tabIndex={-1} onClick={(e) => { e.stopPropagation(); open(r.id) }}>
                      <span className="ref-row-title">{r.title || '(no title)'}</span>
                      <span className="ref-row-sub">{[r.authors, r.container].filter(Boolean).join(' · ')}{r.year ? <span className="ref-sub-year">{(r.authors || r.container ? ' · ' : '') + r.year}</span> : null}</span>
                    </button>
                    <span className="ref-row-marks" aria-hidden>
                      {r.hasNote && <Icon name="note" size={16} />}
                      {r.hasFile && <Icon name="pdf" size={16} />}
                    </span>
                    <span className="ref-row-year">{r.year || ''}</span>
                  </div>
              ) })}
            </div>
          )}
        </div>
        {pages.pager}
        {rows !== null && <div className="ref-foot muted">{all.length.toLocaleString()} {all.length === 1 ? 'reference' : 'references'}</div>}
      </div>
      {place.record > 0 && (
        <RecordPanel key={place.record} id={place.record} lib={library.id} collections={collections} canEdit={canEdit && !trash} unsaved={unsaved} onDirty={setUnsaved}
          onClose={close} onChanged={onChanged} />
      )}
      {moving && <CollectionPicker title="Add to collection" collections={collections} onClose={() => setMoving(false)} onPick={async (c) => {
        await rapi.batch(library.id, { ids, addTo: c })
        setMoving(false)
        sel.clear()
        toast(`Added to ${collections.find((x) => x.id === c)?.name ?? 'the collection'}`)
        onChanged()
      }} />}
      {choosing && <ScopeDialog collections={collections} chosen={scope.kind === 'chosen' ? scope.ids : place.coll ? [place.coll] : []}
        onClose={() => setChoosing(false)} onPick={(chosen) => { setChoosing(false); setScope(chosen.length ? { kind: 'chosen', ids: chosen } : { kind: 'here', ids: [] }) }} />}
      {viewMenu && <RowMenu at={viewMenu} close={() => setViewMenu(null)}
        actions={[{ label: 'Show items from subcollections', checked: deep, run: () => setDeep(!deep) }]} />}
    </div>
  )
}
