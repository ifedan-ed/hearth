// A library's collections in the navigation, as a tree that folds
// (Zotero's collection pane): a chevron before each collection with
// collections inside it, what is open remembered in the browser per
// library, and the open collection's parents opened by themselves.
//
// On a computer it takes drags: records dropped on a collection join it;
// a collection dropped on another moves under it, or to the top when
// dropped on the Collections caption. Phones do the same through the
// selection bar's Add to collection and the collection's Move to.
import { useEffect, useMemo, useState, type DragEvent } from 'react'
import { useMedia } from '../../lib/media'
import { NavCaption } from '../../ui/layout'
import { NavTreeRow } from '../../ui/navtree'
import { IconButton } from '../../ui/ui'
import '../../ui/dropzone.css'
import { placePath, remember, remembered } from './ReferencesScreen'
import { collectionTree, type Collection } from './rapi'

/** The drag types References' own drags carry. */
export const DRAG_RECORDS = 'application/x-hearth-references'
const DRAG_COLLECTION = 'application/x-hearth-collection'

type Props = {
  lib: number
  cols: Collection[]
  active: number
  canEdit: boolean
  onNew: () => void
  onMenu: (c: Collection, at: { x: number; y: number }) => void
  onMove: (c: Collection, parent: number) => void
  onDropRecords: (ids: number[], c: Collection) => void
}

export function CollectionTree({ lib, cols, active, canEdit, onNew, onMenu, onMove, onDropRecords }: Props) {
  const fine = useMedia('(hover: hover) and (pointer: fine)')
  const tree = useMemo(() => collectionTree(cols), [cols])
  const key = `hearth.references.open.${lib}`
  const [open, setOpenState] = useState<number[]>(() => remembered(key, []))
  useEffect(() => { setOpenState(remembered(key, [])) }, [key])
  const setOpen = (ids: number[]) => { setOpenState(ids); remember(key, ids) }
  // The open collection's parents open by themselves.
  useEffect(() => {
    const row = tree.find((r) => r.c.id === active)
    if (row && row.parents.some((p) => !open.includes(p))) setOpen([...new Set([...open, ...row.parents])])
    // Only when the place or the tree changes, not on every fold.
  }, [active, tree])
  const [over, setOver] = useState<number | null>(null)

  const shown = tree.filter((r) => r.parents.every((p) => open.includes(p)))
  const byID = useMemo(() => new Map(cols.map((c) => [c.id, c])), [cols])

  // Drags: what a drag carries is readable only at the drop; while it is
  // over a row only its types are.
  const ours = (e: DragEvent) => e.dataTransfer.types.includes(DRAG_RECORDS) || e.dataTransfer.types.includes(DRAG_COLLECTION)
  const target = (to: number) => ({
    onDragOver: (e: DragEvent) => {
      if (!canEdit || !ours(e)) return
      e.preventDefault()
      e.dataTransfer.dropEffect = e.dataTransfer.types.includes(DRAG_COLLECTION) ? 'move' : 'copy'
      setOver(to)
    },
    onDragLeave: () => setOver((o) => (o === to ? null : o)),
    onDrop: (e: DragEvent) => {
      setOver(null)
      if (!canEdit || !ours(e)) return
      e.preventDefault()
      const moved = Number(e.dataTransfer.getData(DRAG_COLLECTION))
      const c = byID.get(moved)
      if (c) {
        if (c.id !== to && (c.parent ?? 0) !== to) onMove(c, to)
        return
      }
      const records = e.dataTransfer.getData(DRAG_RECORDS)
      const into = byID.get(to)
      if (records && into) onDropRecords((JSON.parse(records) as { ids: number[] }).ids, into)
    },
  })

  return (
    <>
      <div {...(fine ? target(0) : {})} className={over === 0 ? 'drop-here' : undefined}>
        <NavCaption title="Collections" action={canEdit ? <IconButton icon="plus" label="New collection" onClick={onNew} /> : undefined} />
      </div>
      {shown.map(({ c, depth, kids }) => {
        const isOpen = open.includes(c.id)
        const toggle = () => setOpen(isOpen ? open.filter((x) => x !== c.id) : [...open, c.id])
        return (
          <NavTreeRow key={c.id} name={c.name} icon="folder" href={placePath({ lib, coll: c.id })} active={active === c.id}
            count={c.items} depth={depth} fold={kids ? { open: isOpen, toggle } : undefined}
            onContextMenu={(e) => { e.preventDefault(); onMenu(c, { x: e.clientX, y: e.clientY }) }}
            rowProps={fine ? {
              draggable: canEdit,
              onDragStart: (e) => { e.dataTransfer.setData(DRAG_COLLECTION, String(c.id)); e.dataTransfer.effectAllowed = 'move' },
              className: over === c.id ? 'drop-here' : undefined,
              ...target(c.id),
            } : undefined}
            actions={<IconButton icon="more" label={`Actions for ${c.name}`} onClick={(e) => {
              const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
              onMenu(c, { x: r.left, y: r.bottom })
            }} />} />
        )
      })}
      {tree.length === 0 && <p className="ref-nav-empty muted">No collections</p>}
    </>
  )
}
