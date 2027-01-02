// Choosing from Files inside another tool (mail's attachments, the PDF
// tools, the picture editor's watermark): the files used last, or a
// folder's items, folders first, the path above as buttons back up; files
// as cards with their pictures (rows on a phone). Folders open on click;
// files tick on and off, or are taken at once when only one is wanted. The
// search field above finds files by name in every folder (PickSearch);
// clearing it brings the list back. The folder picker is PickFolder.tsx.
import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'
import { arraySource, SelectBox, useSelection } from '../../ui/selection'
import { Icon } from '../../ui/icons'
import { Button, Dialog, ErrorText, Loading } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { can, filesApi, P, reached, type Item } from './fapi'
import { FileTile } from './FileIcon'
import { parent } from './paths'
import { folderWords } from './names'
import { PickSearchField, useNameSearch } from './PickSearch'
import '../../ui/shared.css'
import './pick.css'

/** The items of the folder at path (null while loading), and whether one may add to it. */
export function useFolder(path: string) {
  const [items, setItems] = useState<Item[] | null>(null)
  const [writable, setWritable] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [tries, setTries] = useState(0)
  useEffect(() => {
    let gone = false
    setItems(null)
    filesApi.list(path).then((r) => {
      if (gone) return
      const list = [...(r.children ?? [])]
      list.sort((a, b) => Number(b.isDir) - Number(a.isDir) || a.name.localeCompare(b.name))
      setItems(list)
      setWritable(can(r.folder, P.create))
      setError(null)
    }, (e) => !gone && setError(reached(e)))
    return () => { gone = true }
  }, [path, tries])
  return { items, writable, error, again: async () => { setError(null); setTries((n) => n + 1) } }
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

type Choice = {
  accept: (it: Item) => boolean
  multiple?: boolean
  /** The folder it opens in; without one it opens on the files used last. */
  start?: string
  /** The files used last (the PDF tools: PDFs only). */
  recent?: () => Promise<{ files: Item[] }>
  onPick: (files: Item[]) => void
  /** Said under a file's name (Mail: its size). */
  detail?: (it: Item) => string
}

const lately = () => filesApi.recent().then((r) => ({ files: r.items ?? [] }))

/** Pick files that pass accept, in a dialog; one at a time unless multiple
 *  (Chooser). `buttons` replaces the one action button (Mail: Attach and
 *  Send as links). */
export function PickFiles({ title, action, onClose, buttons, ...choice }: Choice & {
  title: string; action: string; onClose: () => void; buttons?: (chosen: Item[]) => ReactNode
}) {
  return (
    <Dialog open wide title={title} onClose={onClose}>
      <Chooser {...choice} foot={(chosen) => (
        <div className="actions">
          <Button kind="ghost" onClick={onClose}>Cancel</Button>
          {buttons ? buttons(chosen) : <Button kind="primary" disabled={chosen.length === 0} onClick={() => choice.onPick(chosen)}>{action}{chosen.length > 1 ? ` ${chosen.length}` : ''}</Button>}
        </div>
      )} />
    </Dialog>
  )
}

/**
 * Chooser is the picker itself, for a dialog or a page (signing's). Several
 * are chosen with the shared selection (ui/selection) in its picker mode:
 * the boxes always show, a click ticks a file on or off, Shift ticks a
 * range, Ctrl/Cmd+A the list's files, and the keyboard works as in every
 * list. The choice is kept while moving between folders, in the order made
 * (a merge takes them in that order); foot has its buttons.
 */
export function Chooser({ accept, multiple, start, recent = lately, onPick, detail, foot }: Choice & { foot?: (chosen: Item[]) => ReactNode }) {
  const [tab, setTab] = useState<'recent' | 'folders' | null>(start === undefined ? null : 'folders')
  const [used, setUsed] = useState<Item[] | null>(null)
  // With nothing used yet, it opens on the folders.
  const inRecent = (tab ?? (used?.length === 0 ? 'folders' : 'recent')) === 'recent'
  useEffect(() => {
    if (inRecent) recent().then((r) => setUsed(r.files.filter(accept)), () => setUsed([]))
    // Asked once each time the list is opened, not at each drawing.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [inRecent])
  const [path, setPath] = useState(start ?? '/')
  const { items, error, again } = useFolder(path)
  const [q, setQ] = useState('')
  const found = useNameSearch(q, accept)
  const folders = !found.searching && !inRecent
  const shown = useMemo(() => found.searching ? found.hits : inRecent ? used : items?.filter((it) => it.isDir || accept(it)) ?? null,
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [items, used, inRecent, found.searching, found.hits])
  const files = useMemo(() => shown?.filter((it) => !it.isDir) ?? [], [shown])
  // Files chosen in other folders are remembered by id.
  const seen = useRef(new Map<number, Item>())
  for (const f of files) seen.current.set(f.id, f)
  const source = useMemo(() => arraySource(files, (it) => it.id), [files])
  const index = useMemo(() => new Map(files.map((f, i) => [f.id, i])), [files])
  const list = useId()
  // The choice outlives a folder change, so nothing is pruned or reset. Up
  // and down go by the cards across, as they are laid out now.
  const sel = useSelection({ source, version: 0, pick: !!multiple, step: (i, key) => {
    const across = getComputedStyle(document.getElementById(list)!).gridTemplateColumns.split(' ').length
    return i + { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -across, ArrowDown: across }[key]
  } })
  const chosen = [...sel.keys].map((id) => seen.current.get(id)).filter((it): it is Item => !!it)
  // A file listed away from its folder says where it is.
  const sub = (it: Item) => [!folders && folderWords(parent(it.path)), detail?.(it)].filter(Boolean).join(' · ')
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
    <>
      <PickSearchField q={q} setQ={setQ} onEnter={first} />
      {!found.searching && (
        <div className="pick-where">
          <div className="segmented" role="tablist" aria-label="Show">
            <button type="button" role="tab" aria-selected={inRecent} onClick={() => setTab('recent')}>Recent</button>
            <button type="button" role="tab" aria-selected={!inRecent} onClick={() => setTab('folders')}>Folders</button>
          </div>
          {folders && <Crumbs path={path} go={setPath} className="pick-crumbs" />}
        </div>
      )}
      <ErrorText error={found.searching ? found.error : null} />
      <ul id={list} className="pick tiles" role="listbox" aria-label={found.searching ? 'Found' : inRecent ? 'Recent' : 'Files'} {...(multiple ? sel.listProps : {})} aria-multiselectable={!!multiple}>
        {shown === null ? <li className="pick-line">{!found.searching && folders && error ? <NotNow error={error} retry={again} /> : <Loading />}</li> : shown.length === 0 ? <li className="muted pick-line">{found.searching ? 'No matches' : inRecent ? 'No recent files' : 'Nothing to pick here'}</li> : shown.map((it) => {
          if (it.isDir) return <li key={it.path} className="pick-dir"><button type="button" className="pick-row" onClick={() => setPath(it.path)}><Icon name="folder" size={20} /><span className="pick-name">{it.name}</span></button></li>
          if (!multiple) {
            return <li key={it.path} className="pick-file"><button type="button" className="tile" role="option" aria-selected={false} onClick={() => onPick([it])}><FileTile item={it} sub={sub(it)} /></button></li>
          }
          const i = index.get(it.id) ?? 0
          const on = sel.keys.has(it.id)
          return (
            <li key={it.path} role="option" aria-label={it.name} {...sel.rowProps(i)} className={`pick-file tile${on ? ' chosen' : ''}`}>
              <FileTile item={it} sub={sub(it)} />
              <SelectBox sel={sel} i={i} label={it.name} round />
              {on && <span className="pick-order">{[...sel.keys].indexOf(it.id) + 1}</span>}
            </li>
          )
        })}
      </ul>
      {multiple && foot?.(chosen)}
    </>
  )
}
