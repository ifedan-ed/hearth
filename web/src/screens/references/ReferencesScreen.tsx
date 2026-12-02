// References, Hearth's reference library, in Hearth's frame as Nextcloud
// lays its apps out: the libraries, a library's collections, its
// duplicates and trash, and its tags in the left navigation; the records
// as a long list in the content (drawn in windows, so 10,000 records
// scroll as easily as 10); the open record's details in the right
// sidebar. PubMed search has a view of its own.
//
// Routes: /references (your own library), /references/<lib>,
// /references/<lib>/c/<collection>, /references/<lib>/trash,
// /references/<lib>/duplicates, any of them with /r/<record> after it
// (that record open), and /references/pubmed.
import { useCallback, useEffect, useMemo, useState } from 'react'
import type { ScreenProps } from '../../shell/modules'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { AppFrame, AppNavigation, NavCaption, NavItem } from '../../ui/layout'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { ask, Button, ErrorText, IconButton, Loading, toast } from '../../ui/ui'
import { AddDialog, CollectionDialog, ExportDialog } from './dialogs'
import { Duplicates } from './Duplicates'
import { LibraryList } from './LibraryList'
import { PubMedView } from './PubMed'
import { rapi, type Collection, type Library, type LibraryView } from './rapi'
import './references.css'

/** Where the screen is: parsed from the path. */
export type Place = { lib: number; coll: number; view: 'all' | 'trash' | 'duplicates' | 'pubmed'; record: number }

export function parsePlace(path: string): Place {
  const out: Place = { lib: 0, coll: 0, view: 'all', record: 0 }
  if (/^\/references\/pubmed\/?$/.test(path)) return { ...out, view: 'pubmed' }
  const m = /^\/references\/(\d+)(?:\/(?:c\/(\d+)|(trash)|(duplicates)))?(?:\/r\/(\d+))?\/?$/.exec(path)
  if (!m) return out
  return { lib: Number(m[1]), coll: Number(m[2] ?? 0), view: m[3] ? 'trash' : m[4] ? 'duplicates' : 'all', record: Number(m[5] ?? 0) }
}

/** placePath is the address of a place. */
export function placePath(p: Partial<Place> & { lib: number }): string {
  let s = `/references/${p.lib}`
  if (p.view === 'trash') s += '/trash'
  else if (p.view === 'duplicates') s += '/duplicates'
  else if (p.coll) s += `/c/${p.coll}`
  if (p.record) s += `/r/${p.record}`
  return s
}

type Dialogs = { kind: 'add'; tab?: 'ids' | 'file' | 'manual' } | { kind: 'collection'; parent?: number; edit?: Collection } | { kind: 'export'; ids?: number[]; coll?: number }

export default function ReferencesScreen({ path }: ScreenProps) {
  const place = parsePlace(path)
  const [libs, setLibs] = useState<Library[] | null>(null)
  const [view, setView] = useState<LibraryView | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [dialog, setDialog] = useState<Dialogs | null>(null)
  const [tag, setTag] = useState('')
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; actions: MenuAction[] } | null>(null)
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
  useEffect(() => { document.title = 'References - Hearth' }, [])
  useUsable(libs !== null || !!error)

  const canEdit = view?.can === 'edit' || view?.can === 'delete'
  const canDelete = view?.can === 'delete'
  const cols = view?.collections ?? []
  const tree = useMemo(() => collectionTree(cols), [cols])

  const collectionMenu = (c: Collection, at: { x: number; y: number }) => {
    const actions: MenuAction[] = [
      { label: 'New collection inside', icon: 'folderPlus', run: () => setDialog({ kind: 'collection', parent: c.id }) },
      { label: 'Rename', icon: 'pencil', run: () => setDialog({ kind: 'collection', edit: c }) },
      { label: 'Export', icon: 'download', run: () => setDialog({ kind: 'export', coll: c.id }) },
    ]
    if (canDelete) {
      actions.push({
        label: 'Delete collection', icon: 'trash', danger: true, run: async () => {
          if (!(await ask(`Delete "${c.name}" and the collections inside it? Its references stay in the library.`, 'Delete'))) return
          await rapi.deleteCollection(c.id)
          if (place.coll === c.id) navigate(placePath({ lib }))
          changed()
        },
      })
    }
    setMenu({ at, actions: canEdit ? actions : actions.filter((a) => a !== 'sep' && a.label === 'Export') })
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
        <NavCaption title="Collections" action={canEdit
          ? <IconButton icon="plus" label="New collection" onClick={() => setDialog({ kind: 'collection' })} />
          : undefined} />
        {tree.map(({ c, depth }) => (
          <NavItem key={c.id} name={c.name} icon="folder" href={placePath({ lib, coll: c.id })} active={place.coll === c.id}
            count={c.items} className={`ref-depth-${Math.min(depth, 4)}`}
            onContextMenu={(e) => { e.preventDefault(); collectionMenu(c, { x: e.clientX, y: e.clientY }) }}
            actions={<IconButton icon="more" label={`Actions for ${c.name}`} onClick={(e) => {
              const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
              collectionMenu(c, { x: r.left, y: r.bottom })
            }} />} />
        ))}
        {tree.length === 0 && <p className="ref-nav-empty muted">No collections</p>}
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
      {place.view === 'pubmed'
        ? <PubMedView libs={libs ?? []} onAdded={() => { void loadLibs(); changed() }} />
        : !library ? <Loading />
          : place.view === 'duplicates'
            ? <Duplicates lib={lib} name={library.name} canDelete={canDelete} onChanged={() => { changed(); void loadLibs() }} />
            : <LibraryList key={`${lib}-${place.coll}-${place.view}`} place={{ ...place, lib }} library={library} collections={cols}
              tag={tag} version={version} canEdit={canEdit} canDelete={canDelete}
              onChanged={() => { changed(); void loadLibs() }} onExport={(ids) => setDialog({ kind: 'export', ids })}
              onAdd={() => setDialog({ kind: 'add' })} />}
      {dialog?.kind === 'add' && lib > 0 && (
        <AddDialog lib={lib} collection={place.coll} tab={dialog.tab} onClose={() => setDialog(null)}
          onDone={(n) => { setDialog(null); changed(); void loadLibs(); if (n.length === 1) navigate(placePath({ ...place, lib, view: 'all', record: n[0] })) }} />
      )}
      {dialog?.kind === 'collection' && (
        <CollectionDialog lib={lib} parent={dialog.parent} edit={dialog.edit} onClose={() => setDialog(null)}
          onDone={(c) => { setDialog(null); changed(); if (c && !dialog.edit) navigate(placePath({ lib, coll: c.id })); else toast('Collection saved') }} />
      )}
      {dialog?.kind === 'export' && (
        <ExportDialog lib={lib} collection={dialog.coll ?? place.coll} ids={dialog.ids} onClose={() => setDialog(null)} />
      )}
      {menu && <RowMenu at={menu.at} actions={menu.actions} close={() => setMenu(null)} />}
    </AppFrame>
  )
}

/** collectionTree orders collections as a tree: each followed by those
 * inside it, with its depth. */
function collectionTree(cols: Collection[]): { c: Collection; depth: number }[] {
  const kids = new Map<number, Collection[]>()
  for (const c of cols) kids.set(c.parent ?? 0, [...(kids.get(c.parent ?? 0) ?? []), c])
  const out: { c: Collection; depth: number }[] = []
  const walk = (parent: number, depth: number) => {
    for (const c of kids.get(parent) ?? []) {
      out.push({ c, depth })
      walk(c.id, depth + 1)
    }
  }
  walk(0, 0)
  return out
}
