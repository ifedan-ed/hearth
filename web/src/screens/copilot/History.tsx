// The chat history: search and New folder, pinned chats, folders that
// open in place, the other chats by time (groups.ts) a page at a time,
// the archive at the foot; and each chat's menu (rename, pin, move to a
// folder, archive, share by link, delete with Undo). It is the full
// screen's navigation, and the panel's list of chats.
//
// Delete is final on the server (archive is the way to put a chat away),
// so Undo is given by waiting: the row goes at once, the chat is deleted
// when the note with Undo has gone (or at once if the page is left
// first), as Mail sends with Undo.
import { Fragment, lazy, Suspense, useCallback, useEffect, useRef, useState, type MouseEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { api, csrfToken } from '../../api/client'
import { useData } from '../../lib/data'
import { forget, useSeen } from '../../lib/seen'
import { Icon } from '../../ui/icons'
import { AppNavigation, NavItem } from '../../ui/layout'
import { Button, Empty, ErrorText, IconButton, Loading, toast } from '../../ui/ui'
import { capi, type ChatFolder, type ChatInfo, type ListQuery } from './capi'
import { byTime } from './groups'

// The menus and what they open (naming, moving, sharing, a project):
// their own chunk, fetched when one is first opened, so the history's
// own chunk does not carry them. One loader for all, so it is there once.
const dialogs = () => import('./HistoryDialogs')
const NewFolder = lazy(() => dialogs().then((m) => ({ default: m.NewFolder })))
const ChatMenu = lazy(() => dialogs().then((m) => ({ default: m.ChatMenu })))
const FolderMenu = lazy(() => dialogs().then((m) => ({ default: m.FolderMenu })))

type Props = {
  active: number | null
  // href: where a row links (the screen); onPick instead (the panel).
  href?: (c: ChatInfo) => string
  onPick?: (c: ChatInfo) => void
  // onNew: the screen's New chat button (the panel has its own).
  onNew?: () => void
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

// placeOf is where a row's menu opens: at the pointer for a right click,
// under its button otherwise.
function placeOf(e: MouseEvent) {
  e.preventDefault()
  const r = e.currentTarget.getBoundingClientRect()
  return e.type === 'contextmenu' ? { x: e.clientX, y: e.clientY } : { x: r.left, y: r.bottom }
}

/** History is the list. */
export function History({ active, href, onPick, onNew, version, onChanged, onGone }: Props) {
  const [q, setQ] = useState('')
  const [words, setWords] = useState('')
  const [archive, setArchive] = useState(false)
  const [gone, setGone] = useState<Set<number>>(() => new Set(deleting.keys()))
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; chat: ChatInfo } | null>(null)
  const [making, setMaking] = useState(false)
  const [open, setOpen] = useState<Set<number>>(new Set())
  const [tick, setTick] = useState(0)
  // After a change: no list is drawn from memory as it was before it.
  const reload = useCallback(() => {
    forget('chats:')
    forget('pinned:')
    setTick((t) => t + 1)
  }, [])

  // Words are looked up once typing pauses.
  useEffect(() => {
    const t = setTimeout(() => setWords(q.trim()), 200)
    return () => clearTimeout(t)
  }, [q])

  const searching = words !== ''
  const plain = !searching && !archive
  const folders = useData(() => capi.folders(), [tick, version], 'folders')
  const pinned = useData(() => (plain ? capi.chats({ pinned: true }) : Promise.resolve(null)), [plain, tick, version], `pinned:${plain}`)
  const main: ListQuery = searching ? { q: words, archived: archive } : archive ? { archived: true } : { folder: 'none', pinned: false }
  const list = usePages(main, [words, archive, tick, version])
  // The person's time zone (Settings); the device's until it is known, or
  // when none is set or the browser does not know it (the check throws).
  const zone = useData(async () => {
    const { timeZone } = await api<{ timeZone: string }>('GET', '/me/timezone')
    new Intl.DateTimeFormat([], { timeZone })
    return timeZone
  }, [], 'me:timezone')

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
  const openMenu = (e: MouseEvent, chat: ChatInfo) => setMenu({ at: placeOf(e), chat })
  const row = (c: ChatInfo) => (
    <div key={c.id}>
      <NavItem name={c.share ? <span className="cp-shared-name"><span>{c.title}</span><Icon name="share" size={14} label="Shared by link" /></span> : c.title}
        title={c.title} active={c.id === active}
        href={href?.(c)} onClick={onPick && ((e) => { e.preventDefault(); onPick(c) })}
        onContextMenu={(e) => openMenu(e, c)}
        actions={<IconButton icon="more" label={`Actions for ${c.title}`} onClick={(e) => openMenu(e, c)} />} />
      {c.match?.snippet && <p className="cp-snippet">{snippet(c.match.snippet)}</p>}
    </div>
  )

  // What is listed, without the chats just deleted (null or undefined:
  // still loading). A heading with nothing under it is not shown.
  const there = (c: ChatInfo) => !gone.has(c.id)
  const chats = list.chats?.filter(there)
  const pins = plain ? pinned.data?.chats.filter(there) : []
  const dirs = plain ? folders.data : []
  const groups = chats && (searching && chats.length ? [{ name: 'Found', chats }] : byTime(chats, zone.data ?? undefined))

  const find = (
    <div className="cp-find">
      <div className="search-field">
        <Icon name="search" size={18} />
        <input type="search" placeholder={archive ? 'Search the archive' : 'Search chats'} aria-label="Search chats" value={q} onChange={(e) => setQ(e.target.value)} />
      </div>
      {!archive && <IconButton icon="folderPlus" label="New folder" onClick={() => setMaking(true)} />}
    </div>
  )
  const foot = <NavItem name={archive ? 'Back to chats' : 'Archive'} icon={archive ? 'back' : 'archive'} stay onClick={() => setArchive(!archive)} />
  const body = (
    <div className="cp-history">
      <ErrorText error={list.error || folders.error || pinned.error} />
      {!!pins?.length && <h3>Pinned</h3>}
      {pins?.map(row)}
      {!!dirs?.length && <h3>Folders</h3>}
      {dirs?.map((f) => (
        <FolderRow key={f.id} folder={f} open={open.has(f.id)} version={tick + version} row={(c) => there(c) && row(c)}
          toggle={() => setOpen((o) => { const n = new Set(o); if (!n.delete(f.id)) n.add(f.id); return n })}
          onChange={reload} />
      ))}
      {!groups && <Loading />}
      {groups?.map((g) => <Fragment key={g.name}><h3>{g.name}</h3>{g.chats.map(row)}</Fragment>)}
      {groups?.length === 0 && pins?.length === 0 && dirs?.length === 0 && (
        <Empty icon={archive ? 'archive' : 'chat'} text={searching ? 'No chats match' : archive ? 'Nothing archived' : 'No chats yet'} />
      )}
      {list.next && <More onSeen={list.more} />}
      <Overlay>
        {menu && <ChatMenu {...menu} folders={folders.data ?? []} onClose={() => setMenu(null)} onGone={onGone} remove={remove}
          onChange={(c) => { onChanged?.(c); reload() }} />}
        {making && <NewFolder onClose={() => setMaking(false)} onDone={reload} />}
      </Overlay>
    </div>
  )
  if (onNew) {
    return <AppNavigation label="Chats" top={<><Button kind="primary" icon="plus" className="nav-new" onClick={onNew}>New chat</Button>{find}</>} footer={foot}>{body}</AppNavigation>
  }
  return (
    <div className="cp-panel-history" data-surface="panel">
      <div className="app-navigation-top">{find}</div>
      <div className="app-navigation-list">{body}</div>
      <div className="app-navigation-footer">{foot}</div>
    </div>
  )
}

// usePages is a list of chats fetched a page at a time; more() adds the next.
function usePages(q: ListQuery, deps: unknown[]) {
  // Come back to, the list is drawn as it was; not what a search found,
  // nor that there was nothing.
  const [chats, setChats] = useSeen<ChatInfo[] | null>(q.q ? '' : `chats:${JSON.stringify(q)}`, null, (c) => (c?.length ? c : null))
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

type FolderProps = { folder: ChatFolder; row: (c: ChatInfo) => ReactNode; version: number }

// FolderRow is a folder: its chats when open, its menu.
function FolderRow({ open, toggle, onChange, ...of }: FolderProps & { open: boolean; toggle: () => void; onChange: () => void }) {
  const { folder } = of
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const at = (e: MouseEvent) => setMenu(placeOf(e))
  return (
    <div>
      <NavItem name={folder.name} title={folder.name} lead={<Icon name={open ? 'chevronDown' : 'chevron'} size={16} />} stay expanded={open} onClick={toggle} onContextMenu={at}
        actions={<IconButton icon="more" label={`Actions for ${folder.name}`} onClick={at} />} />
      {open && <FolderChats {...of} />}
      <Overlay>{menu && <FolderMenu folder={folder} at={menu} onClose={() => setMenu(null)} onChange={onChange} />}</Overlay>
    </div>
  )
}

function FolderChats({ folder, row, version }: FolderProps) {
  const { chats, next, error, more } = usePages({ folder: folder.id }, [version])
  return (
    <div className="cp-folder-chats" role="group" aria-label={folder.name}>
      <ErrorText error={error} />
      {!chats && !error && <Loading />}
      {chats?.length === 0 && <p className="muted">Empty</p>}
      {chats?.map(row)}
      {next && <More onSeen={more} />}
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

