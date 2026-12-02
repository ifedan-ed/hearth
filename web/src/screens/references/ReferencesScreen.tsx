// References, Hearth's reference library, in Hearth's frame as Nextcloud
// lays its apps out: the libraries, a library's collections (its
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
import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from 'react'
import type { ScreenProps } from '../../shell/modules'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { AppFrame, AppNavigation, NavCaption, NavItem } from '../../ui/layout'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { ask, Button, ErrorText, Loading, toast } from '../../ui/ui'
import { CollectionTree } from './CollectionTree'
import { AddDialog, CollectionDialog, CollectionPicker, ExportDialog } from './dialogs'
import { LibraryList } from './LibraryList'
import { rapi, type Collection, type Library, type LibraryView } from './rapi'
import './references.css'

// Duplicates (with merging) and PubMed load when first opened: the list
// is what most visits need.
const Duplicates = lazy(() => import('./Duplicates').then((m) => ({ default: m.Duplicates })))
const PubMedView = lazy(() => import('./PubMed').then((m) => ({ default: m.PubMedView })))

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

type Dialogs = { kind: 'add'; tab?: 'ids' | 'file' | 'manual' } | { kind: 'collection'; parent?: number; edit?: Collection }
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
  const [libs, setLibs] = useState<Library[] | null>(null)
  const [view, setView] = useState<LibraryView | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [dialog, setDialog] = useState<Dialogs | null>(null)
  const [tag, setTag] = useState('')
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; actions: MenuAction[] } | null>(null)
  const [scope, setScope] = useState<SearchScope>({ kind: 'here', ids: [] })
  // Show items from subcollections (Zotero's View menu), for every library.
  const [deep, setDeepState] = useState(() => remembered('hearth.references.deep', false))
  const setDeep = (v: boolean) => { setDeepState(v); remember('hearth.references.deep', v) }
  // Bumped after anything that changes the list (an import, a move).
  const [version, setVersion] = useState(0)
  const changed = useCallback(() => setVersion((v) => v + 1), [])

  const loadLibs = useCallback(async () => {
    try {
      setLibs(await rapi.libraries())
    } catch (e) {
      setError(e)
    }
  }, [])
  useEffect(() => { void loadLibs() }, [loadLibs])

  // /references alone opens one's own library.
  const lib = place.lib || libs?.find((l) => !l.team)?.id || 0
  useEffect(() => {
    if (!place.lib && place.view !== 'pubmed' && lib) navigate(placePath({ lib }), true)
  }, [place.lib, place.view, lib])

  const library = libs?.find((l) => l.id === lib)
  useEffect(() => {
    if (!lib) return
    let live = true
    rapi.view(lib).then((v) => { if (live) setView(v) }, (e) => { if (live) setError(e) })
    return () => { live = false }
  }, [lib, version])
  useEffect(() => { setTag('') }, [lib, place.coll, place.view])
  useEffect(() => { setScope({ kind: 'here', ids: [] }) }, [lib])
  useEffect(() => { document.title = 'References - Hearth' }, [])
  useUsable(libs !== null || !!error)

  const canEdit = view?.can === 'edit' || view?.can === 'delete'
  const canDelete = view?.can === 'delete'
  const cols = useMemo(() => view?.collections ?? [], [view])
  const libChanged = () => { changed(); void loadLibs() }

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
          await rapi.deleteCollection(c.id)
          if (place.coll === c.id) navigate(placePath({ lib }))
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
      ? <Button kind="primary" icon="plus" onClick={() => setDialog({ kind: 'add' })} disabled={!canEdit}>Add reference</Button>
      : undefined}
      footer={<>
        {canEdit && <NavItem name="Import" icon="importIn" onClick={() => setDialog({ kind: 'add', tab: 'file' })} />}
        {lib > 0 && <NavItem name="Export" icon="download" onClick={() => setDialog({ kind: 'export' })} />}
      </>}>
      <NavItem name="Search PubMed" icon="search" href="/references/pubmed" active={place.view === 'pubmed'} />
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
      <ErrorText error={error} />
      <Suspense fallback={<Loading />}>
      {place.view === 'pubmed'
        ? <PubMedView libs={libs ?? []} onAdded={libChanged} />
        : !library ? <Loading />
          : place.view === 'duplicates'
            ? <Duplicates lib={lib} name={library.name} coll={place.coll} collections={cols} canEdit={canEdit} canDelete={canDelete} onChanged={libChanged} />
            : <LibraryList key={`${lib}-${place.coll}-${place.view}`} place={{ ...place, lib }} library={library} collections={cols}
              tag={tag} version={version} canEdit={canEdit} canDelete={canDelete} deep={deep} setDeep={setDeep} scope={scope} setScope={setScope}
              onChanged={libChanged} onExport={(ids) => setDialog({ kind: 'export', ids })}
              onAdd={() => setDialog({ kind: 'add' })} />}
      </Suspense>
      {dialog?.kind === 'add' && lib > 0 && (
        <AddDialog lib={lib} collection={place.coll} collections={cols} tab={dialog.tab} onClose={() => setDialog(null)}
          onDone={(n) => { setDialog(null); libChanged(); if (n.length === 1) navigate(placePath({ ...place, lib, view: place.view === 'unfiled' ? 'unfiled' : 'all', record: n[0] })) }} />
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
        <ExportDialog lib={lib} collection={dialog.coll ?? place.coll} ids={dialog.ids} onClose={() => setDialog(null)} />
      )}
      {menu && <RowMenu at={menu.at} actions={menu.actions} close={() => setMenu(null)} />}
    </AppFrame>
  )
}
