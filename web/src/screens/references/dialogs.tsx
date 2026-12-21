// Collections, their names and selection, and bibliography exports.
import { useMemo, useState } from 'react'
import { Icon } from '../../ui/icons'
import { Button, Dialog, ErrorText, Field, useAction } from '../../ui/ui'
import { collectionTree, rapi, type Collection } from './rapi'

/** CollectionPicker picks one collection from the tree (Add to
 * collection; Move to, with top as the first choice and a collection and
 * those under it left out). */
export function CollectionPicker({ title, collections, top, without, onClose, onPick }: {
  title: string; collections: Collection[]; top?: string; without?: number; onClose: () => void; onPick: (id: number) => Promise<void>
}) {
  const [error, setError] = useState<unknown>(null)
  const rows = useMemo(() => collectionTree(collections).filter((r) => !without || (r.c.id !== without && !r.parents.includes(without))), [collections, without])
  return (
    <Dialog open title={title} onClose={onClose}>
      <ErrorText error={error} />
      {rows.length === 0 && !top ? <p className="muted">Make a collection first.</p> : (
        <ul className="ref-pick">
          {top && <li><button type="button" onClick={() => onPick(0).catch(setError)}><Icon name="references" size={20} />{top}</button></li>}
          {rows.map(({ c, depth }) => (
            <li key={c.id} className={`ref-pick-depth-${Math.min(depth, 6)}`}>
              <button type="button" onClick={() => onPick(c.id).catch(setError)}><Icon name="folder" size={20} />{c.name}</button>
            </li>
          ))}
        </ul>
      )}
    </Dialog>
  )
}

/** ScopeDialog chooses the collections a search covers, with real check
 * boxes; a collection ticked covers those under it too. */
export function ScopeDialog({ collections, chosen, onClose, onPick }: {
  collections: Collection[]; chosen: number[]; onClose: () => void; onPick: (ids: number[]) => void
}) {
  const rows = useMemo(() => collectionTree(collections), [collections])
  const [on, setOn] = useState<number[]>(chosen)
  const flip = (id: number) => setOn(on.includes(id) ? on.filter((x) => x !== id) : [...on, id])
  return (
    <Dialog open title="Search in" onClose={onClose}>
      <fieldset className="ref-scope-list">
        <legend className="sr-only">Collections</legend>
        {rows.map(({ c, depth, parents }) => {
          const covered = parents.some((p) => on.includes(p))
          return (
            <label key={c.id} className={`ref-pick-depth-${Math.min(depth, 6)}`}>
              <input type="checkbox" checked={on.includes(c.id) || covered} disabled={covered} onChange={() => flip(c.id)} />
              <Icon name="folder" size={20} />{c.name}
            </label>
          )
        })}
      </fieldset>
      <div className="actions">
        <Button kind="ghost" onClick={onClose}>Cancel</Button>
        <Button kind="primary" onClick={() => onPick(on.filter((id) => !rows.find((r) => r.c.id === id)?.parents.some((p) => on.includes(p))))}>Search</Button>
      </div>
    </Dialog>
  )
}

export function CollectionDialog({ lib, parent, edit, onClose, onDone }: {
  lib: number; parent?: number; edit?: Collection; onClose: () => void; onDone: (c: Collection | null) => void
}) {
  const [name, setName] = useState(edit?.name ?? '')
  const save = useAction(async () => {
    if (edit) {
      await rapi.updateCollection(edit.id, name, edit.parent || undefined)
      onDone(null)
    } else onDone(await rapi.createCollection(lib, name, parent))
  })
  return (
    <Dialog open title={edit ? 'Rename collection' : 'New collection'} onClose={onClose}>
      <form onSubmit={(e) => { e.preventDefault(); void save.run() }}>
        <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} maxLength={200} autoFocus required />
        <ErrorText error={save.error} />
        <div className="actions">
          <Button kind="ghost" type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={save.busy} disabled={!name.trim()}>{edit ? 'Rename' : 'Create'}</Button>
        </div>
      </form>
    </Dialog>
  )
}
