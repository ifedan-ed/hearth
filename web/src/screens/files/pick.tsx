// Choosing from Files inside another tool (mail's attachments, the PDF
// tools, the picture editor's watermark): a folder's items, folders
// first, the path above as buttons back up, and the two dialogs built on
// them. Folders open on click; files tick on and off, or are taken at
// once when only one is wanted. The search field above finds files by name
// in every folder (PickSearch); clearing it brings the folder back.
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { arraySource, SelectBox, useSelection } from '../../ui/selection'
import { Icon } from '../../ui/icons'
import { Button, Dialog, ErrorText, Loading } from '../../ui/ui'
import { filesApi, type Item } from './fapi'
import { parent } from './paths'
import { PickSearchField, useNameSearch } from './PickSearch'
import './pick.css'

/** The items of the folder at path (null while loading). */
export function useFolder(path: string) {
  const [items, setItems] = useState<Item[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    let gone = false
    setItems(null)
    filesApi.list(path).then((r) => {
      if (gone) return
      const list = [...(r.children ?? [])]
      list.sort((a, b) => Number(b.isDir) - Number(a.isDir) || a.name.localeCompare(b.name))
      setItems(list)
      setError(null)
    }, (e) => !gone && setError(e))
    return () => { gone = true }
  }, [path])
  return { items, error }
}

/** The path as buttons: Files, then each folder down to this one. */
export function Crumbs({ path, go, className }: { path: string; go: (p: string) => void; className: string }) {
  const parts = path.split('/').filter(Boolean)
  return (
    <nav className={className} aria-label="Folder">
      <button type="button" onClick={() => go('/')}>Files</button>
      {parts.map((p, i) => (
        <span key={i}><Icon name="chevron" size={14} /><button type="button" onClick={() => go('/' + parts.slice(0, i + 1).join('/'))}>{p}</button></span>
      ))}
    </nav>
  )
}

/**
 * Pick files that pass accept; one at a time unless multiple. Several are
 * chosen with the shared selection (ui/selection) in its picker mode: the
 * boxes always show, a click ticks a file on or off, Shift ticks a range,
 * Ctrl/Cmd+A the folder's files, and the keyboard works as in every list.
 * The choice is kept while moving between folders, in the order made (a
 * merge takes them in that order). `detail` adds a value to a file's row
 * (Mail: its size); `buttons` replaces the one action button (Mail:
 * Attach and Send as links).
 */
export function PickFiles({ title, action, accept, multiple, start = '/', onClose, onPick, detail, buttons }: {
  title: string; action: string; accept: (it: Item) => boolean; multiple?: boolean; start?: string
  onClose: () => void; onPick: (files: Item[]) => void
  detail?: (it: Item) => ReactNode; buttons?: (chosen: Item[]) => ReactNode
}) {
  const [path, setPath] = useState(start)
  const { items, error } = useFolder(path)
  const [q, setQ] = useState('')
  const found = useNameSearch(q, accept)
  // While searching, the list is the files found; otherwise the folder's.
  const shown = useMemo(() => found.searching ? found.hits : items?.filter((it) => it.isDir || accept(it)) ?? null, [items, found.searching, found.hits])
  const files = useMemo(() => shown?.filter((it) => !it.isDir) ?? [], [shown])
  // Files chosen in other folders are remembered by id.
  const seen = useRef(new Map<number, Item>())
  for (const f of files) seen.current.set(f.id, f)
  const source = useMemo(() => arraySource(files, (it) => it.id), [files])
  const index = useMemo(() => new Map(files.map((f, i) => [f.id, i])), [files])
  // The choice outlives a folder change, so nothing is pruned or reset.
  const sel = useSelection({ source, version: 0, pick: !!multiple })
  const chosen = [...sel.keys].map((id) => seen.current.get(id)).filter((it): it is Item => !!it)
  // A found file's name, with the folder it is in below it.
  const name = (it: Item) => found.searching
    ? <span className="pick-name pick-hit"><span>{it.name}</span><span className="pick-where">{parent(it.path)}</span></span>
    : <span className="pick-name">{it.name}</span>
  // Enter in the field takes the first file the words in it find (ticks
  // it when several may be chosen), even before the pause has passed:
  // never a file from the answer to earlier words.
  const first = () => {
    if (!found.searching) return
    found.now().then((hits) => {
      const f = hits[0]
      if (!f) return
      if (!multiple) return onPick([f])
      seen.current.set(f.id, f)
      sel.setMany([f.id], !sel.keys.has(f.id))
    }, () => {})
  }
  return (
    <Dialog open wide title={title} onClose={onClose}>
      <PickSearchField q={q} setQ={setQ} onEnter={first} />
      {!found.searching && <Crumbs path={path} go={setPath} className="pick-crumbs" />}
      <ErrorText error={found.searching ? found.error : error} />
      <ul className={`pick${found.searching ? ' pick-found' : ''}`} role="listbox" aria-label={found.searching ? 'Found' : 'Files'} {...(multiple ? sel.listProps : {})} aria-multiselectable={!!multiple}>
        {shown === null ? <li><Loading /></li> : shown.length === 0 ? <li className="muted pick-empty">{found.searching ? 'No matches' : 'Nothing to pick here'}</li> : shown.map((it) => {
          if (it.isDir) return <li key={it.path}><button type="button" className="pick-row" onClick={() => setPath(it.path)}><Icon name="folder" size={20} /><span className="pick-name">{it.name}</span><Icon name="chevron" size={16} /></button></li>
          const i = index.get(it.id) ?? 0
          const on = sel.keys.has(it.id)
          if (!multiple) {
            return <li key={it.path}><button type="button" className="pick-row" role="option" aria-selected={false} onClick={() => onPick([it])}>
              <Icon name="file" size={20} />{name(it)}{detail?.(it)}</button></li>
          }
          return (
            <li key={it.path} role="option" aria-label={it.name} {...sel.rowProps(i)} className={`pick-row${on ? ' chosen' : ''}`}>
              <span className="sel-slot pick-slot"><Icon name="file" size={20} /><SelectBox sel={sel} i={i} label={it.name} /></span>
              {name(it)}{detail?.(it)}
              {on && <span className="pick-order">{[...sel.keys].indexOf(it.id) + 1}</span>}
            </li>
          )
        })}
      </ul>
      {multiple && (
        <div className="actions">
          <Button kind="ghost" onClick={onClose}>Cancel</Button>
          {buttons ? buttons(chosen) : <Button kind="primary" disabled={chosen.length === 0} onClick={() => onPick(chosen)}>{action}{chosen.length > 1 ? ` ${chosen.length}` : ''}</Button>}
        </div>
      )}
    </Dialog>
  )
}

/** Pick a folder. */
export function PickFolder({ title, action, start = '/', onClose, onPick }: { title: string; action: string; start?: string; onClose: () => void; onPick: (folder: string) => void }) {
  const [path, setPath] = useState(start)
  const { items, error } = useFolder(path)
  const folders = items?.filter((it) => it.isDir) ?? null
  return (
    <Dialog open title={title} onClose={onClose}>
      <Crumbs path={path} go={setPath} className="pick-crumbs" />
      <ErrorText error={error} />
      <ul className="pick" aria-label="Folders">
        {folders === null ? <li><Loading /></li> : folders.length === 0 ? <li className="muted pick-empty">No folders inside</li> : folders.map((it) => (
          <li key={it.path}><button type="button" className="pick-row" onClick={() => setPath(it.path)}><Icon name="folder" size={20} /><span className="pick-name">{it.name}</span><Icon name="chevron" size={16} /></button></li>
        ))}
      </ul>
      <div className="actions">
        <Button kind="ghost" onClick={onClose}>Cancel</Button>
        <Button kind="primary" onClick={() => onPick(path)}>{action}</Button>
      </div>
    </Dialog>
  )
}
