// The chat history: search, pinned chats, folders, the recent chats a
// page at a time, the archive; and each chat's menu (rename, pin, move
// to a folder, archive, share by link, delete with Undo). The full screen
// shows all of it in its navigation; the panel a short list (search and
// recent) in a sheet, with the same rows and menu.
//
// Delete is final on the server (archive is the way to put a chat away),
// so Undo is given by waiting: the row goes at once, the chat is deleted
// when the note with Undo has gone (or at once if the page is left
// first), as Mail sends with Undo.
import { lazy, Suspense, useCallback, useEffect, useRef, useState, type MouseEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { csrfToken } from '../../api/client'
import { useData } from '../../lib/data'
import { NavCaption, NavItem } from '../../ui/layout'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { ask, ErrorText, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { capi, type ChatFolder, type ChatInfo, type ListQuery } from './capi'

// The dialogs (naming a chat or folder, moving a chat): their own chunk,
// fetched when one is first opened.
// One loader for the three, so the history's own chunk carries one.
const dialogs = () => import('./HistoryDialogs')
const NameDialog = lazy(() => dialogs().then((m) => ({ default: m.NameDialog })))
const Rename = lazy(() => dialogs().then((m) => ({ default: m.Rename })))
const Move = lazy(() => dialogs().then((m) => ({ default: m.Move })))

type Props = {
  active: number | null
  // href: where a row links (the screen); onPick instead (the panel).
  href?: (c: ChatInfo) => string
  onPick?: (c: ChatInfo) => void
  // full: pinned, folders and the archive too (the screen).
  full: boolean
  // version: changed when a chat was made or answered, to list again.
  version: number
  // onChanged: a chat was renamed, pinned or moved; onGone: deleted or archived.
  onChanged?: (c: ChatInfo) => void
  onGone?: (id: number) => void
}

// UNDO_MS is how long Undo is offered (the toast with an action stays 7 s).
const UNDO_MS = 7000

// Chats being deleted, waiting out their Undo: id to timer.
const deleting = new Map<number, number>()

function deleteNow(id: number, keepalive = false) {
  clearTimeout(deleting.get(id))
  deleting.delete(id)
  return fetch(`/api/v1/copilot/chats/${id}`, { method: 'DELETE', keepalive, credentials: 'same-origin', headers: { 'X-CSRF-Token': csrfToken() } })
}

// Leaving the page does not cancel a delete the person asked for.
if (typeof addEventListener === 'function') {
  addEventListener('pagehide', () => { for (const id of [...deleting.keys()]) void deleteNow(id, true) })
}

/** History is the list. */
export function History({ active, href, onPick, full, version, onChanged, onGone }: Props) {
  const [q, setQ] = useState('')
  const [words, setWords] = useState('')
  const [archive, setArchive] = useState(false)
  const [gone, setGone] = useState<Set<number>>(() => new Set(deleting.keys()))
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; chat: ChatInfo } | null>(null)
  const [renaming, setRenaming] = useState<ChatInfo | null>(null)
  const [moving, setMoving] = useState<ChatInfo | null>(null)
  const [making, setMaking] = useState(false)
  const [open, setOpen] = useState<Set<number>>(new Set())
  const [tick, setTick] = useState(0)
  const reload = useCallback(() => setTick((t) => t + 1), [])

  // Words are looked up once typing pauses.
  useEffect(() => {
    const t = setTimeout(() => setWords(q.trim()), 200)
    return () => clearTimeout(t)
  }, [q])

  const searching = words !== ''
  const folders = useData(() => (full ? capi.folders() : Promise.resolve([])), [full, tick, version])
  const pinned = useData(() => (full && !searching && !archive ? capi.chats({ pinned: true }) : Promise.resolve(null)), [full, searching, archive, tick, version])
  const main: ListQuery = searching ? { q: words, archived: archive } : archive ? { archived: true } : full ? { folder: 'none', pinned: false } : {}
  const list = usePages(main, [words, archive, full, tick, version])

  const act = useAction(async (fn: () => Promise<unknown>) => {
    await fn()
    reload()
  })
  const change = (c: ChatInfo, patch: Parameters<typeof capi.change>[1]) => act.run(async () => {
    const after = await capi.change(c.id, patch)
    onChanged?.(after)
    if (patch.archived) onGone?.(c.id)
  })
  const remove = (c: ChatInfo) => {
    setGone((g) => new Set(g).add(c.id))
    onGone?.(c.id)
    deleting.set(c.id, window.setTimeout(() => void deleteNow(c.id).then(reload), UNDO_MS))
    toast('Chat deleted', {
      label: 'Undo', run: () => {
        clearTimeout(deleting.get(c.id))
        deleting.delete(c.id)
        setGone((g) => { const n = new Set(g); n.delete(c.id); return n })
      },
    })
  }
  const share = (c: ChatInfo) => act.run(async () => {
    const s = c.share ? c : await capi.share(c.id, true)
    copyLink(s.share!)
    onChanged?.(s)
  })
  const actions = (c: ChatInfo): MenuAction[] => [
    { label: 'Rename', icon: 'pencil', run: () => setRenaming(c) },
    { label: c.pinned ? 'Unpin' : 'Pin', icon: c.pinned ? 'unpin' : 'pinned', hidden: !full, run: () => void change(c, { pinned: !c.pinned }) },
    { label: 'Move to folder', icon: 'move', hidden: !full, run: () => setMoving(c) },
    { label: c.archived ? 'Unarchive' : 'Archive', icon: c.archived ? 'unarchive' : 'archive', run: () => void change(c, { archived: !c.archived }) },
    'sep',
    { label: c.share ? 'Copy link' : 'Share link', icon: c.share ? 'link' : 'share', run: () => void share(c) },
    { label: 'Stop sharing', icon: 'ban', hidden: !c.share, run: () => void act.run(async () => onChanged?.(await capi.share(c.id, false))) },
    'sep',
    { label: 'Delete', icon: 'trash', danger: true, run: () => remove(c) },
  ]
  const openMenu = (e: MouseEvent, chat: ChatInfo) => {
    e.preventDefault()
    const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
    setMenu({ at: e.type === 'contextmenu' ? { x: e.clientX, y: e.clientY } : { x: r.left, y: r.bottom }, chat })
  }
  const row = (c: ChatInfo) => gone.has(c.id) ? null : (
    <div key={c.id} className="cp-history-row">
      <NavItem name={c.title} icon={c.pinned && !searching ? 'pinned' : c.share ? 'share' : 'chat'} active={c.id === active}
        href={href?.(c)} onClick={onPick && ((e) => { e.preventDefault(); onPick(c) })}
        onContextMenu={(e) => openMenu(e, c)}
        actions={<IconButton icon="more" label={`Actions for ${c.title}`} onClick={(e) => openMenu(e, c)} />} />
      {c.match?.snippet && <p className="cp-snippet">{snippet(c.match.snippet)}</p>}
    </div>
  )

  const folderRows = (f: ChatFolder) => (
    <FolderRow key={f.id} folder={f} open={open.has(f.id)} version={tick + version} row={row}
      toggle={() => setOpen((o) => { const n = new Set(o); if (n.has(f.id)) n.delete(f.id); else n.add(f.id); return n })}
      onChange={reload} />
  )

  return (
    <div className="cp-history">
      <input className="cp-search" type="search" placeholder={archive ? 'Search the archive' : 'Search chats'} aria-label="Search chats"
        value={q} onChange={(e) => setQ(e.target.value)} />
      <ErrorText error={list.error || act.error || folders.error || pinned.error} />
      {archive && <NavItem name="Back to chats" icon="back" onClick={() => setArchive(false)} />}
      {!searching && !archive && (pinned.data?.chats.filter((c) => !gone.has(c.id)).length ?? 0) > 0 && (
        <>
          <NavCaption title="Pinned" />
          {pinned.data!.chats.map(row)}
        </>
      )}
      {full && !searching && !archive && (
        <>
          <NavCaption title="Folders" action={<IconButton icon="folderPlus" label="New folder" onClick={() => setMaking(true)} />} />
          {folders.data?.map(folderRows)}
        </>
      )}
      <NavCaption title={searching ? 'Found' : archive ? 'Archive' : 'Chats'} />
      {list.chats === null && <Loading />}
      {list.chats?.every((c) => gone.has(c.id)) && <p className="muted cp-none">{searching ? 'No chats match' : archive ? 'Nothing archived' : 'No chats yet'}</p>}
      {list.chats?.map(row)}
      {list.next && <More onSeen={list.more} />}
      {full && !archive && !searching && <NavItem name="Archive" icon="archive" onClick={() => setArchive(true)} className="cp-archive-link" />}
      <Overlay>
        {menu && <RowMenu at={menu.at} actions={actions(menu.chat)} close={() => setMenu(null)} />}
        {renaming && <Rename chat={renaming} onClose={() => setRenaming(null)} onDone={(c) => { setRenaming(null); onChanged?.(c); reload() }} />}
        {making && <NameDialog title="New folder" label="Name" value="" action="Make folder" onClose={() => setMaking(false)}
          onSave={async (name) => { await capi.addFolder(name); setMaking(false); reload() }} />}
        {moving && <Move chat={moving} folders={folders.data ?? []} onClose={() => setMoving(null)} onDone={(c) => { setMoving(null); onChanged?.(c); reload() }} />}
      </Overlay>
    </div>
  )
}

// usePages is a list of chats fetched a page at a time; more() adds the next.
function usePages(q: ListQuery, deps: unknown[]) {
  const [chats, setChats] = useState<ChatInfo[] | null>(null)
  const [next, setNext] = useState<string | undefined>()
  const [error, setError] = useState<unknown>(null)
  const run = useRef(0)
  const query = useRef(q)
  query.current = q
  useEffect(() => {
    const n = ++run.current
    setError(null)
    capi.chats(query.current).then((r) => { if (n === run.current) { setChats(r.chats); setNext(r.next) } }, (e) => { if (n === run.current) setError(e) })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps)
  const more = useCallback(() => {
    if (!next) return
    const n = run.current
    const at = next
    setNext(undefined)
    capi.chats({ ...query.current, before: at }).then((r) => {
      if (n !== run.current) return
      setChats((c) => [...(c ?? []), ...r.chats])
      setNext(r.next)
    }, setError)
  }, [next])
  return { chats, next, error, more }
}

// More fetches the next page when it comes into view.
function More({ onSeen }: { onSeen: () => void }) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const io = new IntersectionObserver((es) => { if (es.some((e) => e.isIntersecting)) onSeen() })
    io.observe(el)
    return () => io.disconnect()
  }, [onSeen])
  return <div ref={ref} className="cp-more"><Loading /></div>
}

// FolderRow is a folder: its chats when open, its menu.
function FolderRow({ folder, open, toggle, row, version, onChange }: { folder: ChatFolder; open: boolean; toggle: () => void; row: (c: ChatInfo) => ReactNode; version: number; onChange: () => void }) {
  const chats = useData(() => (open ? capi.chats({ folder: folder.id }) : Promise.resolve(null)), [open, version])
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const [naming, setNaming] = useState(false)
  const act = useAction(async (fn: () => Promise<unknown>) => { await fn(); onChange() })
  const at = (e: MouseEvent) => {
    e.preventDefault()
    const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
    setMenu(e.type === 'contextmenu' ? { x: e.clientX, y: e.clientY } : { x: r.left, y: r.bottom })
  }
  return (
    <div className="cp-folder">
      <NavItem name={folder.name} icon="folder" onClick={(e) => { e.stopPropagation(); toggle() }} onContextMenu={at}
        actions={<IconButton icon="more" label={`Actions for ${folder.name}`} onClick={at} />} />
      {open && (
        <div className="cp-folder-chats" role="group" aria-label={folder.name}>
          {chats.data === null && <Loading />}
          {chats.data?.chats.length === 0 && <p className="muted cp-none">Empty</p>}
          {chats.data?.chats.map(row)}
        </div>
      )}
      <ErrorText error={act.error || chats.error} />
      <Overlay>
      {menu && <RowMenu at={menu} close={() => setMenu(null)} actions={[
        { label: 'Rename', icon: 'pencil', run: () => setNaming(true) },
        { label: 'Delete folder', icon: 'trash', danger: true, run: () => void (async () => {
          if (await ask(`Delete "${folder.name}"? Its chats stay.`, 'Delete folder')) await act.run(() => capi.removeFolder(folder.id))
        })() },
      ]} />}
      {naming && <NameDialog title="Rename folder" label="Name" value={folder.name} action="Rename" onClose={() => setNaming(false)}
        onSave={async (name) => { await capi.renameFolder(folder.id, name); setNaming(false); onChange() }} />}
      </Overlay>
    </div>
  )
}

// Overlay puts the history's menus and dialogs on the page itself, not
// inside the navigation: on a phone the navigation is a drawer that
// hides itself (visibility) as a row's action is picked, and would take
// the menu or dialog it opened with it.
function Overlay({ children }: { children: ReactNode }) {
  return createPortal(<Suspense fallback={null}>{children}</Suspense>, document.body)
}

// snippet draws a search hit's words with the matched ones marked
// (the server marks them between << and >>).
function snippet(s: string) {
  return s.split(/(<<.*?>>)/).map((p, i) => (p.startsWith('<<') && p.endsWith('>>') ? <mark key={i}>{p.slice(2, -2)}</mark> : p))
}

function copyLink(token: string) {
  void navigator.clipboard?.writeText(`${location.origin}/copilot/shared/${token}`)
  toast('Link copied')
}
