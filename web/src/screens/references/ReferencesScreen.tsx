// References, Hearth's reference library, in Hearth's frame: the libraries, a library's collections (its
// folders, nested, folding as Zotero's), Unfiled, its duplicates and
// trash, and its tags in the left navigation; the records as a long list
// in the content (drawn in windows, so 10,000 records scroll as easily as
// 10); the open record's details in the right sidebar. PubMed search has
// a view of its own.
//
// Routes: /references (your own library), /references/<lib>,
// /references/<lib>/c/<collection>, /references/<lib>/unfiled,
// /references/<lib>/trash, /references/<lib>/duplicates (or
// .../c/<collection>/duplicates: the groups in that collection and those
// under it), any of them with /r/<record> after it (that record open),
// and /references/pubmed.
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { lazyScreen, type ScreenProps } from '../../shell/modules'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useSeen } from '../../lib/seen'
import { useKept } from '../../lib/kept'
import { useRetryOnline } from '../../lib/online'
import { AppFrame, AppNavigation, NavCaption, NavItem } from '../../ui/layout'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { NoAccess } from '../../shell/noaccess'
import { ask, Button, ErrorText, Loading, toast } from '../../ui/ui'
import { CollectionTree } from './CollectionTree'
import { CollectionDialog, CollectionPicker } from './dialogs'
import { LibraryList } from './LibraryList'
import { rapi, type Collection, type Library, type LibraryView } from './rapi'
import './references.css'

// Duplicates (with merging) and PubMed load when first opened: the list
// is what most visits need.
const AddDialog = lazy(() => import('./AddReferences').then((m) => ({ default: m.AddDialog })))
const ExportDialog = lazy(() => import('./ExportDialog'))
const Duplicates = lazyScreen(async () => ({ default: (await import('./Duplicates')).Duplicates }))
const PubMedView = lazyScreen(async () => ({ default: (await import('./PubMed')).PubMedView }))

/** Where the screen is: parsed from the path. */
export type Place = { lib: number; coll: number; view: 'all' | 'trash' | 'duplicates' | 'pubmed' | 'unfiled'; record: number }

export function parsePlace(path: string): Place {
  const out: Place = { lib: 0, coll: 0, view: 'all', record: 0 }
  if (/^\/references\/pubmed\/?$/.test(path)) return { ...out, view: 'pubmed' }
  const m = /^\/references\/(\d+)(?:\/c\/(\d+))?(?:\/(trash|duplicates|unfiled))?(?:\/r\/(\d+))?\/?$/.exec(path)
  if (!m) return out
  const view = (m[3] ?? 'all') as Place['view']
  // A collection goes with the list and with duplicates only.
  const coll = view === 'all' || view === 'duplicates' ? Number(m[2] ?? 0) : 0
  return { lib: Number(m[1]), coll, view, record: Number(m[4] ?? 0) }
}

/** placePath is the address of a place. */
export function placePath(p: Partial<Place> & { lib: number }): string {
  let s = `/references/${p.lib}`
  if (p.coll && (!p.view || p.view === 'all' || p.view === 'duplicates')) s += `/c/${p.coll}`
  if (p.view && p.view !== 'all' && p.view !== 'pubmed') s += `/${p.view}`
  if (p.record) s += `/r/${p.record}`
  return s
}

/** What a search covers: the place shown (here), the whole library, or
 * collections chosen (with those under them). Kept while the library is
 * open. */
export type SearchScope = { kind: 'here' | 'all' | 'chosen'; ids: number[] }

type Dialogs = { kind: 'add'; library: Library; coll: number; into?: string; tab?: 'file'; unfiled: boolean } | { kind: 'collection'; parent?: number; edit?: Collection }
  | { kind: 'export'; ids?: number[]; coll?: number } | { kind: 'move'; c: Collection }

/** remembered reads a viewer's choice kept in the browser (private mode
 * keeps none, and the fallback stands). */
export function remembered<T>(key: string, fallback: T): T {
  try {
    const v = localStorage.getItem(key)
    return v === null ? fallback : (JSON.parse(v) as T)
  } catch { return fallback }
}

/** remember keeps a viewer's choice in the browser, when it can. */
export function remember(key: string, v: unknown) {
  try { localStorage.setItem(key, JSON.stringify(v)) } catch { /* not kept */ }
}

export default function ReferencesScreen({ path }: ScreenProps) {
  const place = parsePlace(path)
  const [libs, setLibs] = useSeen<Library[] | null>('ref-libraries', null)
  const [fresh, setFresh] = useState(false)
  const [destination, setDestination] = useState({ lib: 0, coll: 0 })
  const [librariesError, setLibrariesError] = useState<unknown>(null)
  const [viewError, setViewError] = useState<unknown>(null)
  const error = librariesError ?? viewError
  const [dialog, setDialog] = useState<Dialogs | null>(null)
  const [tag, setTag] = useKept('tag', '')
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; actions: MenuAction[] } | null>(null)
  const [scope, setScope] = useKept<SearchScope>('scope', { kind: 'here', ids: [] })
  // Show items from subcollections (Zotero's View menu), for every library.
  const [deep, setDeepState] = useState(() => remembered('hearth.references.deep', false))
  const setDeep = (v: boolean) => { setDeepState(v); remember('hearth.references.deep', v) }
  // Bumped after anything that changes the list (an import, a move).
  const [version, setVersion] = useState(0)
  const changed = useCallback(() => setVersion((v) => v + 1), [])

  // A second addition may finish while counts for the first are
  // still in flight. Only the newest refresh can replace the sidebar.
  const [countsVersion, refreshCounts] = useState(0)
  useEffect(() => {
    let live = true
    rapi.libraries().then(libraries => {
      if (!live) return
      setLibs(libraries)
      setFresh(true)
      setLibrariesError(null)
    }, e => { if (live) setLibrariesError(e) })
    return () => { live = false }
  }, [countsVersion, setLibs])

  // /references alone opens one's own library.
  // Search and Add reference share one destination and one view request.
  // Never reuse another library's permissions or collection choices.
  const personal = libs?.find((l) => !l.team)?.id ?? 0
  const searching = place.view === 'pubmed'
  const lib = searching && libs?.some(l => l.id === destination.lib && l.can !== 'read')
    ? destination.lib : place.lib || personal
  const [view, setView] = useSeen<LibraryView | null>(`ref-library:${lib}`, null)
  const target = searching ? destination.lib === lib ? destination.coll : 0 : place.coll
  useEffect(() => {
    if (!place.lib && place.view !== 'pubmed' && lib) navigate(placePath({ lib }), true)
  }, [place.lib, place.view, lib])

  const library = libs?.find((l) => l.id === lib)
  useEffect(() => {
    if (!lib) return
    let live = true
    rapi.view(lib).then(view => {
      if (!live) return
      setView(view)
      setViewError(null)
    }, e => { if (live) setViewError(e) })
    return () => { live = false }
  }, [lib, version, setView])
  // Another list starts with no tag, another library with no scope. Not
  // as the screen opens (lib is 0 until the libraries are here): Back
  // finds both as they were.
  const listAt = `${lib}/${place.coll}/${place.view}`
  const was = useRef({ lib: 0, listAt: '' })
  useEffect(() => {
    if (!lib) return
    if (was.current.lib && was.current.listAt !== listAt) setTag('')
    if (was.current.lib && was.current.lib !== lib) setScope({ kind: 'here', ids: [] })
    was.current = { lib, listAt }
  }, [lib, listAt, setTag, setScope])
  useUsable(libs !== null || !!error)

  const canEdit = view?.can === 'edit' || view?.can === 'delete'
  const canDelete = view?.can === 'delete'
  const cols = useMemo(() => view?.collections ?? [], [view])
  const libChanged = () => { changed(); refreshCounts(v => v + 1) }
  useRetryOnline(error, libChanged)

  // Bind a draft to the destination the person saw when opening it.
  // Refreshes or an underlying route change cannot retarget a write.
  const openAdd = (tab?: 'file') => {
    if (canEdit && library) setDialog({
      kind: 'add', library, tab, coll: target, into: cols.find(c => c.id === target)?.name, unfiled: place.view === 'unfiled',
    })
  }
  const collectionMenu = (c: Collection, at: { x: number; y: number }) => {
    const actions: MenuAction[] = [
      { label: 'New collection inside', icon: 'folderPlus', hidden: !canEdit, run: () => setDialog({ kind: 'collection', parent: c.id }) },
      { label: 'Rename', icon: 'pencil', hidden: !canEdit, run: () => setDialog({ kind: 'collection', edit: c }) },
      { label: 'Move to', icon: 'move', hidden: !canEdit, run: () => setDialog({ kind: 'move', c }) },
      { label: 'Find duplicates', icon: 'duplicate', run: () => navigate(placePath({ lib, coll: c.id, view: 'duplicates' })) },
      { label: 'Export', icon: 'download', run: () => setDialog({ kind: 'export', coll: c.id }) },
      {
        label: 'Delete collection', icon: 'trash', danger: true, hidden: !canDelete, run: async () => {
          if (!(await ask(`Delete "${c.name}" and the collections inside it? Its references stay in the library.`, 'Delete'))) return
          try {
            await rapi.deleteCollection(c.id)
          } catch (e) {
            return toast((e as Error).message)
          }
          // The open collection is this one or inside it: it is gone.
          let at = place.coll
          while (at && at !== c.id) at = cols.find((x) => x.id === at)?.parent ?? 0
          if (at) navigate(placePath({ lib }))
          changed()
        },
      },
    ]
    setMenu({ at, actions })
  }

  // A collection moved under another (or to the top, 0).
  const moveCollection = async (c: Collection, parent: number) => {
    try {
      await rapi.updateCollection(c.id, c.name, parent || undefined)
      toast(`Moved ${c.name}`)
      changed()
    } catch (e) {
      toast((e as Error).message)
    }
  }

  // Records dropped on a collection join it.
  const addRecords = async (ids: number[], c: Collection) => {
    try {
      await rapi.batch(lib, { ids, addTo: c.id })
      toast(`${ids.length === 1 ? '1 reference' : `${ids.length} references`} added to ${c.name}`)
      changed()
    } catch (e) {
      toast((e as Error).message)
    }
  }

  const navigation = (
    <AppNavigation label="References" top={canEdit || place.view === 'pubmed'
      ? <Button kind="primary" icon="plus" onClick={() => openAdd()} disabled={!canEdit}>Add reference</Button>
      : undefined}
      footer={<>
        {canEdit && <NavItem name="Import" icon="importIn" onClick={() => openAdd('file')} />}
        {lib > 0 && <NavItem name="Export" icon="download" onClick={() => setDialog({ kind: 'export' })} />}
      </>}>
      <NavItem name="Search PubMed" icon="search" href="/references/pubmed" active={searching}
        onClick={() => {
          if (!searching) setDestination(library && library.can !== 'read'
            ? { lib: library.id, coll: place.coll }
            : { lib: personal, coll: 0 })
        }} />
      <NavCaption title="Libraries" />
      {libs === null ? <Loading /> : libs.map((l) => (
        <NavItem key={l.id} name={l.name} icon={l.team ? 'users' : 'references'} href={placePath({ lib: l.id })}
          active={l.id === lib && place.view === 'all' && !place.coll} count={l.items} />
      ))}
      {library && place.view !== 'pubmed' && <>
        <CollectionTree lib={lib} cols={cols} active={place.view === 'all' ? place.coll : 0} canEdit={canEdit}
          onNew={() => setDialog({ kind: 'collection' })} onMenu={collectionMenu} onMove={moveCollection} onDropRecords={addRecords} />
        <NavItem name="Unfiled" icon="inbox" href={placePath({ lib, view: 'unfiled' })} active={place.view === 'unfiled'} />
        <NavItem name="Duplicates" icon="duplicate" href={placePath({ lib, view: 'duplicates' })} active={place.view === 'duplicates'} />
        <NavItem name="Trash" icon="trash" href={placePath({ lib, view: 'trash' })} active={place.view === 'trash'} />
        {(view?.tags.length ?? 0) > 0 && <>
          <NavCaption title="Tags" />
          {view!.tags.map((t) => (
            <NavItem key={t.name} name={t.name} icon="tag" count={t.items} active={tag === t.name}
              onClick={() => setTag(tag === t.name ? '' : t.name)} />
          ))}
        </>}
      </>}
    </AppNavigation>
  )

  return (
    <AppFrame navigation={navigation} className="references">
      {error != null && !(libs && lib && !library) && <div className="actions ref-failed">
        <ErrorText error={error} />
        <Button type="button" onClick={libChanged}>Try again</Button>
      </div>}
      <Suspense fallback={<Loading />}>
      {place.view === 'pubmed'
        ? <PubMedView libs={libs ?? []} lib={lib} coll={target} cols={cols} choose={setDestination} onAdded={libChanged} />
        : !library ? fresh && lib ? <NoAccess what="library" /> : !error && <Loading />
          : place.view === 'duplicates'
            ? <Duplicates lib={lib} name={library.name} coll={place.coll} collections={cols} canEdit={canEdit} canDelete={canDelete} onChanged={libChanged} />
            : <LibraryList key={`${lib}-${place.coll}-${place.view}`} place={{ ...place, lib }} library={library} collections={cols}
              tag={tag} version={version} canEdit={canEdit} canDelete={canDelete} deep={deep} setDeep={setDeep} scope={scope} setScope={setScope}
              onChanged={libChanged} onExport={(ids) => setDialog({ kind: 'export', ids })}
              onAdd={() => openAdd()} />}
      </Suspense>
      {dialog?.kind === 'add' && (
        <Suspense fallback={<Loading />}>
          <AddDialog library={dialog.library} collection={dialog.coll} into={dialog.into} tab={dialog.tab}
            onClose={() => setDialog(null)} onChanged={libChanged}
            onOpen={(record) => { setDialog(null); navigate(placePath({ lib: dialog.library.id, coll: dialog.coll, view: dialog.unfiled ? 'unfiled' : 'all', record })) }} />
        </Suspense>
      )}
      {dialog?.kind === 'collection' && (
        <CollectionDialog lib={lib} parent={dialog.parent} edit={dialog.edit} onClose={() => setDialog(null)}
          onDone={(c) => { setDialog(null); changed(); if (c && !dialog.edit) navigate(placePath({ lib, coll: c.id })); else toast('Collection saved') }} />
      )}
      {dialog?.kind === 'move' && (
        <CollectionPicker title={`Move ${dialog.c.name}`} collections={cols} top="Top level" without={dialog.c.id}
          onClose={() => setDialog(null)} onPick={async (p) => { const c = dialog.c; setDialog(null); await moveCollection(c, p) }} />
      )}
      {dialog?.kind === 'export' && (
        <Suspense fallback={<Loading />}>
          <ExportDialog lib={lib} collection={dialog.coll ?? place.coll} ids={dialog.ids} onClose={() => setDialog(null)} />
        </Suspense>
      )}
      {menu && <RowMenu at={menu.at} actions={menu.actions} close={() => setMenu(null)} />}
    </AppFrame>
  )
}
