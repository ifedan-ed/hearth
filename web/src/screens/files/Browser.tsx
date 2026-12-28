// The folder browser: list or grid, sorting, selection (ui/selection:
// boxes on hover, press and hold on a phone, the keyboard), the row menu, uploads (button, folder, drag and
// drop), move and copy, rename, delete, and the viewer and details.
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type DragEvent, type KeyboardEvent, type MouseEvent, type PointerEvent } from 'react'
import { arraySource, NameLink, SelectBox, SelectionBar, useBarAtFoot, useSelection, type BarAction } from '../../ui/selection'
import { ApiError } from '../../api/client'
import { on, onCatchUp } from '../../lib/events'
import { ago, when } from '../../lib/format'
import { cameFrom, goBack, Link, navigate, readdress, useSearch } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useMedia } from '../../lib/media'
import { Icon } from '../../ui/icons'
import { NavToggle } from '../../ui/layout'
import { currentBoot } from '../../lib/boot'
import { whenIdle } from '../../lib/idle'
import { lazyScreen, type Badge, type NewFileContext, type NewFileEntry } from '../../shell/modules'
import { useRegistry } from '../../shell/registry'
import { useRetryOnline } from '../../lib/online'
import { NoAccess } from '../../shell/noaccess'
import { useRows } from '../../ui/find'
import { Button, Empty, ErrorText, IconButton, Switch, toast } from '../../ui/ui'
import { Details } from './Details'
import { extractable, opensHere, useItemWork } from './itemWork'
import { askFolder, forget, keep, rest, seen, unchanged } from './listings'
import { can, download, filesApi, P, urls, type Item, type Quota } from './fapi'
import { seedLinks, wantLinks } from './links'
import { RowMenu } from '../../ui/rowmenu'
import { FileIcon } from './FileIcon'
import { NameDialog, ShareMark, VirusMark } from './parts'
import { basename, crumbs, folderWords, join, kindOf, parent, pathOf, routeOf, size, uniqueName } from './paths'
import { carriesFiles } from '../../lib/filedrop'
import { useTitle } from '../../lib/title'
import { DropOverlay } from '../../ui/dropzone'
import { fromDrop, fromHandle, fromInput, type Source, type Uploader } from './uploads'
import { captureDrop, pickFolder } from './dropcapture'
import { useWidth } from './virtual'
import { editPictures, makeOfPictures } from './pictureActions'
import { mayRequest, requestHref } from '../signing/request'
import { signature, topOfRow, usePlace } from './place'
import { choose, isTimeline, loadMarks, saveMarks, settle } from './timelines'
import { stickyHead } from './sticky'

// An end-to-end folder has its own view, loaded only when one is opened.
const E2EEBrowser = lazy(() => import('./E2EEBrowser'))
const FolderTimeline = lazyScreen(() => import('../photos/OwnTimeline'))
// The path as text in place of the crumbs (Ctrl+L, a press on the bar;
// computers only): its own chunk, fetched the first time it is opened.
const PathField = lazy(() => import('./PathField'))
const RenameMany = lazy(() => import('./RenameMany').then((m) => ({ default: m.RenameMany })))

// Row and card sizes are fixed (files.css), so windowing is arithmetic and
// nothing moves as thumbnails arrive.
const CARD = { min: 150, gap: { desk: 12, phone: 8 } }

const usePhone = () => useMedia('(max-width: 720px)')

// FOUND_MS: how long a row brought into view stays marked.
const FOUND_MS = 1600

type SortKey = 'name' | 'size' | 'mtime'
// timeline: the pictures and videos of the folder and its subfolders by
// the date taken (photos/OwnTimeline, loaded when chosen).
type View = 'list' | 'grid' | 'timeline'
const VIEWS: { id: View; label: string; icon: 'listView' | 'gridView' | 'photos' }[] = [
  { id: 'list', label: 'List', icon: 'listView' },
  { id: 'grid', label: 'Grid', icon: 'gridView' },
  { id: 'timeline', label: 'Timeline', icon: 'photos' },
]

function stored<T extends string>(key: string, fallback: T): T {
  try {
    return (localStorage.getItem(key) as T) || fallback
  } catch {
    return fallback
  }
}
function store(key: string, v: string) {
  try {
    localStorage.setItem(key, v)
  } catch {
    /* not kept: fine */
  }
}

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

export function sortItems(items: Item[], key: SortKey, asc: boolean): Item[] {
  const dir = asc ? 1 : -1
  return [...items].sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1 // folders first, always
    const c = key === 'name' ? collator.compare(a.name, b.name) : key === 'size' ? a.size - b.size : a.mtime.localeCompare(b.mtime)
    return (c || collator.compare(a.name, b.name)) * dir
  })
}

// What is said when nothing is done to an item: someone moved or deleted
// it meanwhile, or the folder could not be read again to know.
const GONE = 'It is no longer here'
const UNREAD = 'The folder could not be read'

// uploader is the Files frame's (Files.tsx); onReloadable hands it the
// folder's reload, so files that land are listed.
export function Browser({ path, setQuota, uploader, onReloadable }: { path: string; setQuota: (q: Quota) => void; uploader: Uploader; onReloadable: (reload: () => void) => void }) {
  const [dir, setDir] = useState(path)
  const [folder, setFolder] = useState<Item | null>(null)
  const [items, setItems] = useState<Item[] | null>(null)
  const shown = useRef(items)
  shown.current = items
  // listed: the folder the items are of (set with them), so a place is
  // put back only over its own folder's rows.
  const [listed, setListed] = useState<string | null>(null)
  const [error, setError] = useState<unknown>(null)
  // lost: the folder a ?open= link's file was not in (a share that ended).
  const [lost, setLost] = useState('')
  const [sort, setSort] = useState<{ key: SortKey; asc: boolean }>(() => ({ key: stored('hearth-files-sort', 'name') as SortKey, asc: stored('hearth-files-asc', '1') === '1' }))
  // The view (docs/decisions.md, "Files' views"): List or Grid is the
  // person's way of seeing folders, kept for every folder; Timeline is
  // chosen for a folder of pictures and kept for that folder only, so
  // Files opened from the menu (or any other folder) shows the list or
  // grid as before. ?view=timeline (a link to a folder) opens that one
  // visit in Timeline and keeps nothing. The address keeps it while the
  // visit lasts, so a reload (or a tab the browser dropped and brought
  // back) is the Timeline again; choosing another view takes it out.
  const guest = currentBoot()?.user?.kind === 'guest'
  // Timeline only where the server offers it (not to guests, nor with the
  // photo index off), and never at the top: the timeline of everything is
  // Photos.
  const timelineOn = !!currentBoot()?.timeline && dir !== '/'
  const views = useMemo(() => VIEWS.filter((v) => v.id !== 'timeline' || timelineOn), [timelineOn])
  const [base, setBase] = useState<'list' | 'grid'>(() => (stored<string>('hearth-files-view', 'list') === 'grid' ? 'grid' : 'list'))
  const [timelines, setTimelines] = useState(loadMarks)
  const [visit, setVisit] = useState<string | null>(() => {
    const asked = new URLSearchParams(location.search).get('view')
    return asked === 'timeline' && timelineOn ? path : null
  })
  // The open folder's id once its listing is in (Timeline is kept by id:
  // timelines.ts); the path alone before that.
  const openID = folder && listed === dir ? folder.id : null
  const view: View = timelineOn && (visit === dir || isTimeline(timelines, dir, openID)) ? 'timeline' : base
  useEffect(() => {
    const next = settle(timelines, dir, openID)
    if (next) {
      setTimelines(next)
      saveMarks(next)
    }
  }, [timelines, dir, openID])
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; item: Item } | null>(null)
  const [viewing, setViewing] = useState<Item | null>(null)
  const registry = useRegistry()
  const reader = useCallback((it: Item) => opensHere(registry, it), [registry])
  // Marks other modules put on rows (PDF's "Sign"), asked for once per
  // listing, after it is shown, so the list never waits for them.
  const [badges, setBadges] = useState<Map<number, Badge[]>>(new Map())
  useEffect(() => {
    setBadges(new Map())
    if (!items?.length) return
    let gone = false
    for (const b of registry.fileBadges()) {
      const mine = items.filter(b.accepts)
      if (!mine.length) continue
      b.load(mine).then((got) => {
        if (gone || !got.size) return
        setBadges((cur) => {
          const next = new Map(cur)
          got.forEach((badge, id) => next.set(id, [...(next.get(id) ?? []), badge]))
          return next
        })
      }, () => {})
    }
    return () => { gone = true }
  }, [items, registry])
  // Work other modules start for the files listed (Office prepares its
  // editor in the background), once per listing.
  useEffect(() => {
    if (!items?.length) return
    for (const l of registry.fileListed()) {
      const mine = items.filter(l.accepts)
      if (mine.length) l.run(mine)
    }
  }, [items, registry])
  const [newMenu, setNewMenu] = useState<{ x: number; y: number } | null>(null)
  // The head's own menu on a phone (Select, Folder details).
  const [toolsMenu, setToolsMenu] = useState<{ x: number; y: number } | null>(null)
  // A New menu entry's own dialog (a module's, such as Office's new
  // document), open over the folder.
  const [newDialog, setNewDialog] = useState<NewFileEntry | null>(null)
  // Rename with more than one selected (RenameMany).
  const [renaming, setRenaming] = useState<Item[] | null>(null)
  const [details, setDetails] = useState<Item | null>(null)
  // Match the exact mount as well as the file, so a refresh that removed
  // a grant or replaced a file never hands the opener an old selection.
  const listedDetails = useMemo(() => details && !details.isDir
    ? items?.find((it) => it.id === details.id && it.path === details.path) : undefined, [details, items])
  const openButton = useRef<HTMLButtonElement>(null)
  const backToDetails = useRef(false)
  useEffect(() => {
    if (viewing || !backToDetails.current) return
    backToDetails.current = false
    // Discard changes can close in this same render. Its native dialog
    // still makes the sidebar inert until the shell's close effect runs.
    // Leave focus alone if the user has since opened a menu or moved on.
    const button = openButton.current
    if (!button) return
    const frame = requestAnimationFrame(() => {
      if (openButton.current === button && document.activeElement === document.body) button.focus({ preventScroll: true })
    })
    return () => cancelAnimationFrame(frame)
  }, [viewing])
  // The details' section to open at: Sharing from a row's share button.
  const [detailsAt, setDetailsAt] = useState<string | undefined>(undefined)
  const [dialog, setDialog] = useState<null | { kind: 'mkdir' }>(null)
  // The organisation's encryption policy for folders made at the top of
  // one's files (O4; the server refuses a plain one under "required"),
  // and New folder's switch, on by default under it.
  const folderRule = dir === '/' ? currentBoot()?.e2ee : undefined
  const [endToEnd, setEndToEnd] = useState(true)
  useEffect(() => {
    if (dialog?.kind === 'mkdir') setEndToEnd(true)
  }, [dialog])
  const [dragging, setDragging] = useState(false)
  const [dropOn, setDropOn] = useState<string | null>(null)
  const phone = usePhone()
  const gridRef = useRef<HTMLDivElement>(null)
  const fileInput = useRef<HTMLInputElement>(null)
  const folderInput = useRef<HTMLInputElement>(null)
  const main = useRef<HTMLDivElement>(null)
  // openAfter: the route named a file; open it once its folder is listed.
  const openAfter = useRef<string | null>(null)
  // toReveal: a row to bring into view once the list has it (?select=, a
  // file just made, the file a viewer was closed on); select: also select
  // it and, beside the list on a computer, open its details. found: the
  // row marked for a moment (files.css, .found).
  const toReveal = useRef<{ id: number; select: boolean } | null>(null)
  const [found, setFound] = useState<number | null>(null)
  const foundTimer = useRef<ReturnType<typeof setTimeout>>(undefined)
  useEffect(() => () => clearTimeout(foundTimer.current), [])
  // selectedFor: the ?select= already acted on, so a reload of the folder
  // (a live change) does not take the selection back after the person
  // moved on; the address keeps it, so it can be copied and shared.
  const selectedFor = useRef('')
  // A ?select= arriving while this folder is already shown (Show from
  // the Copilot beside Files): no new listing comes, so it is taken here
  // and the reveal asked to look again (revealTick).
  const search = useSearch()
  const [revealTick, setRevealTick] = useState(0)

  // shownDir is the folder on screen now; loads numbers the listings asked
  // for and keeps the number of the last one used. An answer is used only
  // when it is for the folder on screen and newer than the one shown: a
  // reload of the folder just left (an upload that finished there, a
  // burst of live changes) can answer after the new folder's listing and
  // must not replace it, nor may an older listing of the same folder
  // replace a newer one.
  const shownDir = useRef(dir)
  // listedDir is the folder whose listing is on screen (set with the
  // items, so the drawing that follows reads it). A reload of it that
  // fails (the network gone a moment, a phone waking, the stream's
  // catch-up) keeps the listing and says so above it: replacing it with
  // the error closed the file open over it, a Typst editor's typing with
  // it (typst-live.spec, offline and back).
  const listedDir = useRef<string | null>(null)
  const loads = useRef({ asked: 0, applied: 0 })
  // remembered: what shows is from memory (listings.ts), not yet answered.
  // still: before other rows take the place of the ones on screen.
  const remembered = useRef(false)
  const still = useRef(() => {})
  // now gives chosen items as the folder has them: nothing is changed or
  // deleted on the word of a remembered list. It waits for the answer, then
  // finds each by its id; what is gone is left out, and with none left (or
  // no answer) it throws why.
  const answered = useRef<Promise<void>>(undefined)
  const now = async (chosen: Item[]) => {
    await answered.current
    const by = new Map(shown.current?.map((x) => [x.id, x]))
    const found = remembered.current ? [] : chosen.flatMap((it) => by.get(it.id) ?? [])
    if (!found.length) throw new Error(remembered.current ? UNREAD : GONE)
    return found
  }
  const load = useCallback(async (d: string) => {
    const n = ++loads.current.asked
    const current = () => d === shownDir.current && n > loads.current.applied
    try {
      const withLinks = wantLinks()
      const r = await askFolder(d, withLinks)
      // The downloads from links already going (the transfers panel's
      // rows) come with the first listing; kept even when this answer is
      // no longer the folder on screen.
      if (withLinks) seedLinks(r.links)
      if (!current()) return
      loads.current.applied = n
      listedDir.current = d
      remembered.current = false
      setListed(d)
      setFolder(r.folder)
      const had = shown.current
      const same = !!had && unchanged(had, r.children)
      if (had && !same) still.current()
      // The same rows keep their items, so none is drawn again; the list
      // is a new one all the same (a place waiting for it is restored).
      // Set here too, not only once drawn: an action waiting for the
      // answer (now) goes on before the rows are.
      shown.current = same ? [...had] : r.children
      setItems(shown.current)
      setQuota(r.quota)
      setError(null)
      // ?new=folder (a link to it): the New folder dialog;
      // ?new=<entry> another New menu entry's dialog.
      const query = new URLSearchParams(location.search)
      const want = query.get('new')
      // Shared names the file and its mount. A second grant on the
      // same file can have different rights. Use this one listing.
      // Unknown formats still lead to the file's details.
      // An explicit ?details=<id> always asks for the pane.
      const requested = Number(query.get('open'))
      const detailsOf = Number(query.get('details')) || requested
      if (detailsOf) {
        readdress(location.pathname)
        openAfter.current = null
        const opening = requested && !query.has('details')
        const name = query.get('name')
        const it = r.folder.id === detailsOf && !opening ? r.folder
          : r.children.find((c) => c.id === detailsOf && (!name || c.name === name))
        const opener = it && opening ? reader(it) : undefined
        if (it && opener) {
          byAddress.current = true
          opener.prepare?.(it, 'open')
          setViewing(it)
        } else if (it) setDetails(it)
        else if (opening) setLost(d)
        else if (name) toast('This file is unavailable or no longer shared with you')
      }
      // ?select=<id> (Show in Files: a Copilot source, a link copied
      // from the address bar, /files/id/<id>): that row scrolled to,
      // selected and marked, its details beside it on a computer.
      const selectOf = Number(query.get('select'))
      const asked = d + '?' + selectOf
      if (selectOf && selectedFor.current !== asked) {
        selectedFor.current = asked
        toReveal.current = { id: selectOf, select: true }
      }
      if (want) {
        readdress(location.pathname)
        const entry = registry.newFile(currentBoot()).find((n) => n.id === want && n.dialog)
        if (want === 'folder') setDialog({ kind: 'mkdir' })
        else if (entry) setNewDialog(entry)
      }
      if (openAfter.current) {
        const it = r.children.find((c) => c.name === openAfter.current)
        openAfter.current = null
        if (it) setViewing(it)
      }
    } catch (e) {
      if (!current()) return
      loads.current.applied = n
      if (e instanceof ApiError && e.code === 'not_folder') {
        // The route is a file: show its folder and open it.
        openAfter.current = basename(d)
        setDir(parent(d))
        return
      }
      // Drawn from memory, and gone or no longer allowed: that, at once.
      if (e instanceof ApiError && (e.status === 404 || e.status === 403)) {
        forget(d)
        if (remembered.current) listedDir.current = null
      }
      setError(e)
      if (listedDir.current !== d) setItems([])
    }
  }, [reader, setQuota])

  useEffect(() => {
    setDir(path)
  }, [path])
  useEffect(() => {
    shownDir.current = dir
    // A folder seen before is drawn as it was, while it is asked for again.
    const was = seen(dir)
    remembered.current = !!was
    listedDir.current = was ? dir : null
    setItems(was?.children ?? null)
    if (was) {
      setListed(dir)
      setFolder(was.folder)
      setError(null)
    }
    setLost('')
    answered.current = load(dir)
  }, [dir, load])
  const reload = useCallback(() => load(dir), [dir, load])
  useRetryOnline(error, reload)
  // What is on screen is what is remembered, one's own changes with it.
  useEffect(() => {
    if (items && folder && listed === dir && !error) keep(dir, { folder, children: items })
  }, [items, folder, listed, dir, error])
  // The details pane's own sections, fetched once the folder is drawn
  // and the page is idle, so opening the pane waits for no chunk (it
  // took one request on every first open; performance.md, "A file's
  // details pane").
  useEffect(() => whenIdle(() => void import('./details/sections')), [])
  // The path as text (PathField) in place of the crumbs, on a computer;
  // a phone keeps its crumbs as they are.
  const [pathText, setPathText] = useState(false)
  useEffect(() => setPathText(false), [dir])
  const viewingNow = useRef(viewing)
  viewingNow.current = viewing
  const phoneNow = useRef(phone)
  phoneNow.current = phone
  // Ctrl+L (Cmd+L on a Mac) while Files has the focus, as in a file
  // manager: the field in the folder's own text boxes and editors keeps
  // the key, and so does an item open over the list.
  useEffect(() => {
    const k = (e: globalThis.KeyboardEvent) => {
      if (phoneNow.current || !(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey || e.key.toLowerCase() !== 'l') return
      const a = document.activeElement
      const here = !viewingNow.current && (a === document.body || (!!a && !!main.current?.contains(a)))
      if (!here || (a instanceof HTMLElement && (a.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(a.tagName)))) return
      e.preventDefault()
      setPathText(true)
    }
    addEventListener('keydown', k)
    return () => removeEventListener('keydown', k)
  }, [])

  // Live: a change anywhere one can see reloads this folder (a burst of
  // changes, one reload).
  useEffect(() => {
    let t: ReturnType<typeof setTimeout> | undefined
    const later = () => {
      clearTimeout(t)
      t = setTimeout(() => void load(dir), 300)
    }
    // A reconnected stream (after a deploy, a phone waking) may have
    // missed changes: the folder is read again.
    const offs = [on('files', later), onCatchUp(later)]
    return () => {
      offs.forEach((f) => f())
      clearTimeout(t)
    }
  }, [dir, load])

  // The Timeline view says so itself, when its first rows are laid out.
  useUsable(items !== null && view !== 'timeline')
  useEffect(() => onReloadable(() => void reload()), [onReloadable, reload])
  // An upload into the folder on screen: its items answer what is already
  // here, without a request; but not remembered ones (null: it asks).
  const send = (src: Source, into = dir) => uploader.send(src, into, into === dir && !remembered.current ? items : null)

  const all = useMemo(() => sortItems(items ?? [], sort.key, sort.asc), [items, sort])
  // The folder by pages; sorted is the page on screen.
  const pages = useRows(items && all, (it) => it.name, 'Search this folder', { of: dir })
  const sorted = pages.rows
  const { first } = pages.paged
  const writable = folder ? can(folder, P.create) : false
  const gridWidth = useWidth(gridRef, view === 'grid' && items !== null)
  const gap = phone ? CARD.gap.phone : CARD.gap.desk
  const cols = phone ? 2 : Math.max(1, Math.floor((gridWidth + gap) / (CARD.min + gap)))
  // Rows are dragged to move them with a mouse; on a touch screen a hold
  // selects instead (and a drag would fight the scroll).
  const fine = useMedia('(hover: hover) and (pointer: fine)')
  const barAtFoot = useBarAtFoot()
  // Phones (up to 430 px, files.css): the view switch joins the head's
  // menu, so the open folder's name keeps room to be read; the menu
  // offers the views not in use.
  const narrowest = useMedia('(max-width: 430px)')

  const setSorting = (key: SortKey) => {
    const s = { key, asc: sort.key === key ? !sort.asc : true }
    setSort(s)
    pages.go(1, true)
    store('hearth-files-sort', s.key)
    store('hearth-files-asc', s.asc ? '1' : '0')
  }
  const setViewMode = (v: View) => {
    if (visit !== null) {
      // The visit's ?view=timeline goes with it: a reload is then the
      // view chosen now.
      const rest = new URLSearchParams(location.search)
      rest.delete('view')
      readdress(location.pathname + (rest.size ? '?' + rest : ''))
    }
    setVisit(null)
    const next = choose(timelines, dir, openID, v === 'timeline')
    setTimelines(next)
    saveMarks(next)
    if (v !== 'timeline') {
      setBase(v)
      store('hearth-files-view', v)
    }
  }

  // A file opens with the first module that takes it (modules/files.ts
  // registers the viewer, which takes every file and offers a download for
  // what it cannot show).
  const open = (it: Item) => {
    if (it.isDir) {
      place.leave(it.id)
      navigate(routeOf(it.path))
      return
    }
    const opener = registry.openWith(it)
    if (!opener) return
    opener.prepare?.(it, 'open')
    place.leave(it.id)
    byAddress.current = false
    setViewing(it)
  }
  // byAddress: the file open was asked for by the address (?open=), not chosen
  // in this folder.
  const byAddress = useRef(false)
  // The file open over the folder, else the folder. An end-to-end folder's own
  // name is the last one known here (E2EEBrowser.tsx has those inside it).
  useTitle(viewing?.name ?? (folder && listed === dir ? crumbs(folder.crypt?.mode === 'e2ee' && folder.crypt.root || dir).at(-1)!.name : undefined))
  const Opener = viewing ? registry.openWith(viewing)?.component : undefined
  // made puts a file just created here into the list at once (the New
  // menu's dialogs), rather than waiting for the event stream's word,
  // which a dropped stream never brings; the next listing replaces it.
  const made = (it: Item) => {
    if (parent(it.path) !== dir) return
    // A new array even when the stream's reload already has it: the
    // reveal below runs on a change of the rows.
    setItems((xs) => (xs ? (xs.some((x) => x.id === it.id) ? [...xs] : [...xs, it]) : xs))
    toReveal.current = { id: it.id, select: false }
  }
  // closed: a viewer or editor shut over the folder. The folder is read
  // again (the file may have been saved, renamed or copied meanwhile)
  // and the page put back as the person left it, the row it was on in
  // view and focused (place.ts).
  const closed = (it: Item, showDetails = false) => {
    setViewing(null)
    if (showDetails) {
      backToDetails.current = true
      if (details?.id !== it.id || details.path !== it.path) setDetailsAt(undefined)
      setDetails(it)
    }
    const here = pathOf(location.pathname)
    // Back has left this page already, and the file with it.
    if (here !== path) return
    // Opened from its own address (a link to it, a new tab from a
    // row's name): the address becomes the folder's, so reloading the
    // page does not open the file again.
    const own = here !== dir && parent(here) === dir
    if (own || byAddress.current) {
      // Chosen somewhere else (Recent, a search, Shared): back to there.
      // Its details are the folder's to show.
      byAddress.current = false
      if (!showDetails && cameFrom()) return goBack(routeOf(dir))
      if (own) navigate(routeOf(dir), true)
    }
    // A viewer's Next may have gone on to another page's file.
    pages.turnTo((x) => x.id === it.id)
    if (!backToDetails.current) place.again(it.id)
    void reload()
  }
  // A mouse or pen button going down on a file: its opener may start
  // ahead of the click (a touch may still turn into a scroll, so not then).
  const prepare = (e: PointerEvent, it: Item) => {
    if (it.isDir || e.button !== 0 || e.pointerType === 'touch') return
    registry.openWith(it)?.prepare?.(it, 'press')
  }
  // What the New menu's entries may do here.
  const newContext: NewFileContext = {
    folder: dir,
    mkdir: () => setDialog({ kind: 'mkdir' }),
    uploadFiles: () => fileInput.current?.click(),
    uploadFolder: () => pickFolder(folderInput.current, (h) => void send(fromHandle(h))),
    reload: () => void reload(),
  }

  // Selection is ui/selection's (the box, Ctrl and Shift, press and hold,
  // the keyboard); Files adds Delete and F2 for the focused row.
  const source = useMemo(() => arraySource(pages.found, (it) => it.id), [pages.found])
  const filesKeys = (e: KeyboardEvent, i: number) => {
    const cur = pages.found[i]
    if ((e.key === 'Delete' || e.key === 'Backspace') && selectedRef.current.length) { void work.remove(selectedRef.current); return true }
    if (e.key === 'F2' && cur && can(cur, P.update | P.delete)) { work.rename(cur); return true }
  }
  // The file a link of another screen selected (?select=): while it alone is
  // selected, a phone's Back leads to that screen.
  const linked = useRef<number | null>(null)
  const sel = useSelection({
    source, version: pages.found, reset: dir, paged: pages.paged, columns: view === 'grid' ? cols : 1, keys: filesKeys,
    open: (i) => open(pages.found[i]),
    back: () => {
      if (linked.current === null) return false
      goBack('/files/all')
      return true
    },
  })
  const selected = useMemo(() => pages.found.filter((i) => sel.keys.has(i.id)), [pages.found, sel.keys])

  // The folder's place (place.ts): coming back to it (Back, a viewer's
  // close, an editor's back arrow) puts the page where it was left, the
  // opened file's row in view and focused. The grid waits for its width.
  const layout = view === 'grid' ? `grid${cols}` : view
  const placeSig = useMemo(() => signature(sorted.map((it) => it.id), layout), [sorted, layout])
  const place = usePlace({
    list: `files:${dir}${pages.page > 1 ? `?page=${pages.page}` : ''}`, sig: placeSig, version: sorted,
    ready: items !== null && listed === dir && view !== 'timeline' && (view !== 'grid' || gridWidth > 0),
    focus: (id) => {
      const i = pages.found.findIndex((it) => it.id === id)
      if (i >= 0) sel.focusRow(i)
    },
  })
  still.current = () => place.still(() => {
    if (view === 'timeline' || scrollY < 56) return
    return sorted.find((it) => (topOfRow(it.id) ?? 0) > scrollY + 100)?.id
  })
  const selectedRef = useRef(selected)
  selectedRef.current = selected
  useEffect(() => { if (selected.length !== 1 || selected[0].id !== linked.current) linked.current = null }, [selected])

  useEffect(() => {
    const id = Number(new URLSearchParams(search).get('select'))
    const asked = dir + '?' + id
    if (!id || items === null || shownDir.current !== dir || selectedFor.current === asked) return
    selectedFor.current = asked
    toReveal.current = { id, select: true }
    setRevealTick((n) => n + 1)
    // Only a new address: the listing's own arrival is read in load.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [search])

  // The row asked for (toReveal), once the list holds it: drawn and
  // focused, its page turned to, selected if asked, and
  // marked for a moment so the eye finds it.
  useEffect(() => {
    const want = toReveal.current
    if (!want) return
    if (!sorted.some((it) => it.id === want.id)) { pages.turnTo((it) => it.id === want.id); return }
    const i = pages.found.findIndex((it) => it.id === want.id)
    toReveal.current = null
    if (want.select) {
      sel.setKeys([want.id])
      linked.current = cameFrom() ? want.id : null
      if (!phone) setDetails(pages.found[i])
    }
    sel.focusRow(i)
    // Into the middle, not just inside the edge: on a phone the selection
    // bar at the foot would cover a row brought only to the bottom.
    const centre = (tries: number) => requestAnimationFrame(() => {
      const el = [...document.querySelectorAll<HTMLElement>(`.files-main [data-sel-index="${i}"]`)].find((r) => r.getClientRects().length > 0)
      if (el) el.scrollIntoView({ block: 'center' })
      else if (tries > 0) centre(tries - 1)
    })
    centre(4)
    setFound(want.id)
    // Not cleared with the effect: a live reload within the moment would
    // leave the mark on for good.
    clearTimeout(foundTimer.current)
    foundTimer.current = setTimeout(() => setFound(null), FOUND_MS)
    // Only when the rows change: sel and phone are read as they are then.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sorted, revealTick])

  // The row menu, its work and its dialogs (itemWork.tsx), on this folder's
  // rows: each is found again in the folder's answer before it is changed.
  const work = useItemWork({
    dir, now, open, reload: () => void reload(), done: sel.clear,
    names: () => shown.current?.map((i) => i.name),
    details: (it, section) => {
      if (section) setDetailsAt(section)
      setDetails(it)
    },
    patch: (id, p) => setItems((xs) => xs?.map((x) => (x.id === id ? { ...x, ...p } : x)) ?? null),
    drop: (ids) => setItems((xs) => xs?.filter((x) => !ids.has(x.id)) ?? null),
  })
  const { pane, starts, withNow } = work

  const onDrop = async (e: DragEvent, into = dir) => {
    e.preventDefault()
    e.stopPropagation()
    setDragging(false)
    setDropOn(null)
    const moving = e.dataTransfer.getData('application/x-hearth-paths')
    if (moving) {
      const paths: string[] = JSON.parse(moving)
      // The items the drag began on, not what has their paths now.
      const held = dragged.current.filter((i) => paths.includes(i.path))
      const list = held.length ? held : (items ?? []).filter((i) => paths.includes(i.path))
      if (into !== dir && !paths.includes(into)) await work.relocate('move', list, into).catch((err) => toast(err.message))
      return
    }
    await send(fromDrop(captureDrop(e.dataTransfer)), into)
  }

  const rowMenu = (e: MouseEvent, it: Item) => {
    e.preventDefault()
    e.stopPropagation()
    setMenu({ at: { x: e.clientX, y: e.clientY }, item: it })
  }

  const dragged = useRef<Item[]>([])
  const dragStart = (e: DragEvent, it: Item) => {
    dragged.current = sel.has(it.id) ? selected : [it]
    e.dataTransfer.setData('application/x-hearth-paths', JSON.stringify(dragged.current.map((i) => i.path)))
    e.dataTransfer.effectAllowed = 'move'
  }
  // A drag of files from the computer shows the overlay while dragover
  // keeps coming, and for 300 ms after (ui/dropzone.tsx says why: counting
  // dragenter and dragleave over the rows flickered and stuck).
  const quiet = useRef<ReturnType<typeof setTimeout>>(undefined)
  const filesOver = (e: DragEvent) => {
    if (!carriesFiles(e)) return
    setDragging(true)
    clearTimeout(quiet.current)
    quiet.current = setTimeout(() => { setDragging(false); setDropOn(null) }, 300)
  }
  useEffect(() => () => clearTimeout(quiet.current), [])
  // A folder takes what is dropped on it when one may add there. A folder
  // above is known by its path only: a guest's top takes nothing, and one in
  // between has the rights of the folder open, as both are in the one share.
  const takes = (it: Item | { path: string; isDir: true }) => it.isDir && ('permissions' in it ? can(it, P.create) : !guest || (writable && it.path !== '/'))
  const dropTarget = (it: Item | { path: string; isDir: true }) => ({
    onDragOver: (e: DragEvent) => {
      if (!takes(it)) return
      e.preventDefault()
      e.stopPropagation()
      setDropOn(it.path)
      if (writable) filesOver(e)
    },
    onDragLeave: () => setDropOn((d) => (d === it.path ? null : d)),
    onDrop: (e: DragEvent) => (takes(it) ? void onDrop(e, it.path) : undefined),
  })

  // The selection bar's actions: Files' own around the modules' (Edit pictures).
  const deletable = selected.length > 0 && selected.every((s) => can(s, P.delete))
  const more = registry.selectionActions(selected)
  const barActions: BarAction[] = [
    { label: 'Share', icon: 'userPlus', hidden: guest || selected.length !== 1, run: () => pane(selected[0], 'sharing') },
    { label: 'Download', icon: 'download', run: () => download(selected.length === 1 && !selected[0].isDir ? urls.content(selected[0].path, true) : urls.zip(selected.map((s) => s.path), basename(dir) || 'files')) },
    // Pictures' and the modules' actions (Edit pictures) next: a phone shows the first
    // four and puts the rest in More, where the danger item goes last
    // (docs/design-system.md, "Menus").
    ...[...editPictures(selected), ...more.filter((a) => a.order < 70)].map(starts(selected)),
    { label: 'Move', icon: 'move', hidden: !deletable, run: () => work.send('move', selected) },
    { label: 'Copy', icon: 'copy', run: () => work.send('copy', selected) },
    { label: 'Compress', icon: 'archive', hidden: selected.some((s) => s.crypt), run: () => work.archive('compress', selected) },
    { label: 'Extract', icon: 'unarchive', hidden: selected.length !== 1 || !extractable(selected[0]), run: () => work.archive('extract', selected) },
    ...[...makeOfPictures(selected), ...more.filter((a) => a.order >= 70)].map(starts(selected)),
    { label: 'Request signatures', icon: 'signature', hidden: selected.length !== 1 || !mayRequest(selected[0]), run: () => navigate(requestHref(selected[0].id)) },
    { label: 'Rename', icon: 'pencil', hidden: selected.length < 2 || !deletable, run: () => withNow(selected, setRenaming) },
    { label: 'Delete', icon: 'trash', danger: true, hidden: !deletable, run: () => void work.remove(selected) },
    { label: 'Details', icon: 'info', hidden: selected.length !== 1, run: () => pane(selected[0]) },
  ]
  // Sorting, the list's first row: the selection bar takes its place
  // while selecting (on a computer), so nothing below moves.
  const sortRow = (
    <>
      <button onClick={() => setSorting('name')} aria-label="Sort by name">Name{sort.key === 'name' && (sort.asc ? ' ↑' : ' ↓')}</button>
      <button className="c-size" onClick={() => setSorting('size')} aria-label="Sort by size">Size{sort.key === 'size' && (sort.asc ? ' ↑' : ' ↓')}</button>
      <button className="c-date" onClick={() => setSorting('mtime')} aria-label="Sort by date">Modified{sort.key === 'mtime' && (sort.asc ? ' ↑' : ' ↓')}</button>
    </>
  )
  const bar = <SelectionBar sel={sel} actions={barActions} label="Selection" />
  const barInPlace = sel.selecting && !barAtFoot
  // Not while another folder is on its way: the page asked for is its own.
  const foot = dir === path && listed === dir && pages.pager

  // The breadcrumb: each folder above a link up to it. A press anywhere on
  // the bar but those links (the free space, the open folder's own name,
  // a chevron) turns it into the path as text, on a computer.
  // refocus: back to the folder after Escape or Enter; a press elsewhere
  // keeps the focus where it went.
  const closePath = (refocus: boolean) => {
    setPathText(false)
    if (refocus) main.current?.focus({ preventScroll: true })
  }
  const crumbBar = (
    <nav className="crumbs" aria-label="Folder" onClick={(e) => { if (!phone && !(e.target as Element).closest('a')) setPathText(true) }}>
      {crumbs(dir).map((c, i, all) => (
        <span key={c.path} className="row" style={{ gap: 2, minWidth: 0 }}>
          {i > 0 && <Icon name="chevron" size={16} />}
          {i === all.length - 1 ? <span aria-current="page">{c.name}</span>
            : <Link href={routeOf(c.path)} className={dropOn === c.path ? 'drop-target' : ''} {...dropTarget({ path: c.path, isDir: true })}
              aria-label={c.name}><span className="crumb-up" aria-hidden><Icon name="folderUp" size={18} /></span><span className="crumb-name">{c.name}</span></Link>}
        </span>
      ))}
    </nav>
  )

  if (folder?.crypt?.mode === 'e2ee' && items !== null) {
    return <Suspense fallback={null}><E2EEBrowser dir={dir} folder={folder} items={items} reload={() => void reload()} /></Suspense>
  }

  if (lost === dir) {
    return (
      <div className="files-main">
        <NoAccess what="file"><Button onClick={() => { setLost(''); setItems(null); void load(dir) }}>Files</Button></NoAccess>
      </div>
    )
  }

  if (error && listedDir.current !== dir) {
    return (
      <div className="files-main">
        {error instanceof ApiError ? <NoAccess what="file" error={error}><Link href="/files" className="btn btn-secondary">Files</Link></NoAccess>
          : <Empty icon="folder" text="Cannot open this folder"><Button onClick={() => void reload()}>Try again</Button><Link href="/files">Files</Link></Empty>}
      </div>
    )
  }

  return (
    <div
      ref={main} className={`files-main${barInPlace ? ' bar-top' : ''}`} tabIndex={-1}
      onKeyDown={(e) => {
        // Details is a portal beside the list. Its arrows and shortcuts
        // must never move, rename or delete a row behind the pane.
        if (e.currentTarget.contains(e.target as Node)) sel.onKeyDown(e)
      }}
      onDragOver={(e) => { if (writable && carriesFiles(e)) { e.preventDefault(); setDropOn(null); filesOver(e) } }}
      onDrop={(e) => writable && void onDrop(e)}
      onClick={(e) => { if (e.target === e.currentTarget) sel.clear() }}
      onPointerOver={(e) => {
        const it = e.pointerType === 'mouse' && e.buttons === 0 ? pages.found[Number((e.target as Element).closest('[data-sel-index]')?.getAttribute('data-sel-index') ?? -1)] : undefined
        rest(it?.isDir && it.mount !== 'external' ? it.path : null)
      }}
      onPointerLeave={() => rest(null)}
    >
      <div className="files-head" data-ring-above ref={stickyHead}>
        <NavToggle />
        {writable && <Button kind="primary" icon="plus" className="files-new" aria-haspopup="menu"
          onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setNewMenu({ x: r.left, y: r.bottom + 4 }) }}>New</Button>}
        {pathText && !phone ? <Suspense fallback={crumbBar}><PathField dir={dir} onClose={closePath} /></Suspense> : crumbBar}
        <div className="files-tools">
          {sorted.length > 0 && view !== 'timeline' && <IconButton icon="select" label="Select" className="icon-btn files-wide" onClick={sel.enter} />}
          {/* Every view, the one in use pressed: what is on shows. */}
          <span className="files-views" role="group" aria-label="View">
            {views.map((v) => (
              <IconButton key={v.id} icon={v.icon} label={v.label} aria-pressed={v.id === view} onClick={() => setViewMode(v.id)} />
            ))}
          </span>
          {folder && folder.path !== '/' && <IconButton icon="info" label="Folder details" className="icon-btn files-wide" onClick={() => setDetails(folder)} />}
          {/* On a phone Select and the folder's details share one menu, so the
              open folder's name keeps its room in the row. */}
          <IconButton icon="more" label="Folder actions" className="icon-btn files-narrow" aria-haspopup="menu"
            onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setToolsMenu({ x: r.right - 220, y: r.bottom + 4 }) }} />
        </div>
        <input ref={fileInput} type="file" multiple hidden aria-label="Choose files" onChange={(e) => { void send(fromInput(e.target.files!)); e.target.value = '' }} />
        <input ref={folderInput} type="file" multiple hidden aria-label="Choose a folder" {...{ webkitdirectory: '' }} onChange={(e) => { void send(fromInput(e.target.files!)); e.target.value = '' }} />
      </div>

      {view === 'timeline' ? (
        <FolderTimeline dir={dir} />
      ) : items === null ? (
        <div className="flist" aria-busy="true" aria-label="Loading">
          {Array.from({ length: 8 }, (_, i) => <div key={i} className="frow skeleton-row"><span /><span className="ficon skel" /><span className="skel-line" /></div>)}
        </div>
      ) : all.length === 0 ? (
        <Empty icon="folder" text="Empty folder">
          {writable && <Button icon="upload" onClick={() => fileInput.current?.click()}>Upload</Button>}
        </Empty>
      ) : view === 'list' ? (
        <>{pages.find}{bar}
        <div className="flist" role="grid" aria-label="Files" aria-rowcount={pages.found.length + 1} {...sel.listProps} onKeyDown={undefined}>
          {!barInPlace && (
            <div className="frow head" role="row">
              <span />
              {sortRow}
              <span /><span /><span />
            </div>
          )}
          {sorted.map((it, k) => { const i = first + k; return (
            <div key={it.id} data-place={it.id} role="row" aria-rowindex={i + 2} {...sel.rowProps(i)}
              className={`frow${dropOn === it.path ? ' drop-target' : ''}${found === it.id ? ' found' : ''}`}
              onClick={() => open(it)} onPointerDown={(e) => prepare(e, it)} onContextMenu={(e) => rowMenu(e, it)}
              draggable={fine && can(it, P.delete)} onDragStart={(e) => dragStart(e, it)} {...dropTarget(it)}>
              <span className={`ficon sel-slot ${kindOf(it.mime, it.isDir)}`} role="gridcell"><FileIcon item={it} /><SelectBox sel={sel} i={i} label={it.name} /></span>
              <span className="fname" role="gridcell">
                <NameLink href={routeOf(it.path)} open={() => open(it)}>{it.name}</NameLink>
                <ShareMark item={it} />
                {it.mount && it.owner && <span className="badge">{it.owner}</span>}
                {it.mount === 'team' && <span className="badge">Team</span>}
                {it.mount === 'external' && <span className="badge">External</span>}
                {it.crypt?.own && <span className="badge"><Icon name="lock" size={14} />{it.crypt.mode === 'e2ee' ? 'End-to-end' : 'Encrypted'}</span>}
                <VirusMark item={it} />
                {badges.get(it.id)?.map((b) => <span key={b.label} className="badge" title={b.title}><Icon name={b.icon} size={14} />{b.label}</span>)}
                <span className="sub"><ShareMark item={it} />{it.isDir ? ago(it.mtime) : `${size(it.size)} · ${ago(it.mtime)}`}</span>
              </span>
              <span className="fmeta c-size" role="gridcell">{size(it.size)}</span>
              <span className="fmeta c-date" role="gridcell" title={when(it.mtime)}>{ago(it.mtime)}</span>
              {guest ? <span className="c-share" /> : <IconButton icon="userPlus" label={`Share ${it.name}`} tabIndex={-1} className="icon-btn c-share" onClick={(e) => { e.stopPropagation(); pane(it, 'sharing') }} />}
              <button className={`fav c-fav${it.favourite ? ' on' : ''}`} tabIndex={-1} aria-label={it.favourite ? `Unfavourite ${it.name}` : `Favourite ${it.name}`} aria-pressed={it.favourite}
                onClick={(e) => { e.stopPropagation(); void work.favourite(it) }}><Icon name="star" size={18} filled={it.favourite} /></button>
              <IconButton icon="more" label={`Actions for ${it.name}`} tabIndex={-1} onClick={(e) => rowMenu(e, it)} />
            </div>
          ) })}
        </div>{foot}</>
      ) : (
        <>{pages.find}{bar}{!barInPlace && <div className="fgrid-head">{sortRow}</div>}
        <div role="grid" aria-label="Files" aria-rowcount={pages.found.length} {...sel.listProps} onKeyDown={undefined}>
          <div ref={gridRef} className="fgrid"
            style={{ gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))` }}>
            {sorted.map((it, k) => { const i = first + k; return (
              <div key={it.id} data-place={it.id} role="row" {...sel.rowProps(i)} aria-label={it.name} className={`fcard${found === it.id ? ' found' : ''}`}
                onClick={() => open(it)} onPointerDown={(e) => prepare(e, it)} onContextMenu={(e) => rowMenu(e, it)}
                draggable={fine && can(it, P.delete)} onDragStart={(e) => dragStart(e, it)} {...dropTarget(it)}>
                <SelectBox sel={sel} i={i} label={it.name} round />
                <span className={`thumb ${kindOf(it.mime, it.isDir)}`}><FileIcon item={it} size={36} thumb={256} /></span>
                <span className="cname-row"><NameLink className="cname" href={routeOf(it.path)} open={() => open(it)}>{it.name}</NameLink><ShareMark item={it} /></span>
                <VirusMark item={it} />
              </div>
            ) })}
          </div>
        </div>{foot}</>
      )}
      {dragging && <DropOverlay text={`Upload to ${folderWords(dropOn ?? dir)}`} />}
      <ErrorText error={error} />

      {menu && <RowMenu at={menu.at} actions={work.actions(menu.item)} close={() => setMenu(null)} />}
      {toolsMenu && <RowMenu at={toolsMenu} close={() => setToolsMenu(null)} actions={[
        { label: 'Select', icon: 'select', run: sel.enter, hidden: sorted.length === 0 || view === 'timeline' },
        ...views.map((v) => ({ label: v.label, icon: v.icon, run: () => setViewMode(v.id), hidden: !narrowest || v.id === view })),
        { label: 'Folder details', icon: 'info', run: () => folder && setDetails(folder), hidden: !folder || folder.path === '/' },
      ]} />}
      {newMenu && <RowMenu at={newMenu} actions={registry.newFile(currentBoot()).map((n) => ({ label: n.label, icon: n.icon, run: () => (n.dialog ? setNewDialog(n) : n.run?.(newContext)) }))} close={() => setNewMenu(null)} />}
      {newDialog?.dialog && <Suspense fallback={null}><newDialog.dialog folder={dir} onDone={(it) => { setNewDialog(null); made(it); open(it) }} onClose={() => setNewDialog(null)} /></Suspense>}
      {renaming && <Suspense fallback={null}><RenameMany items={renaming} dir={dir} names={(items ?? []).map((i) => i.name)} onDone={() => void reload()} onClose={() => { setRenaming(null); sel.clear() }} /></Suspense>}
      {viewing && Opener && <Suspense fallback={null}><Opener item={viewing} items={pages.found} onOpen={setViewing} onClose={() => closed(viewing)} onDetails={(it) => closed(it, true)} replace={pathOf(location.pathname) === viewing.path} /></Suspense>}
      {details && <Details key={details.id + (detailsAt ?? '')} item={listedDetails ?? details} section={detailsAt}
        opener={listedDetails && reader(listedDetails) ? { button: openButton, run: () => { backToDetails.current = true; open(listedDetails) } } : undefined}
        onClose={() => { if (!viewing) { setDetails(null); setDetailsAt(undefined) } }} onChanged={() => void reload()} />}
      <NameDialog open={dialog?.kind === 'mkdir'} title="New folder" action="Create" initial={uniqueName('New folder', (items ?? []).map((i) => i.name))}
        onSave={async (name) => {
          // End to end at birth (the organisation's encryption policy):
          // the folder opens to take its first metadata on this device.
          const sealed = folderRule === 'required' || (folderRule === 'default' && endToEnd)
          const made = await filesApi.mkdir(join(dir, name), sealed)
          if (sealed) navigate(routeOf(made.path))
          else void reload()
        }} onClose={() => setDialog(null)}>
        {folderRule && (
          <div className="row-switch">
            <span>End-to-end encrypted</span>
            <Switch label="End-to-end encrypted" checked={folderRule === 'required' || endToEnd} disabled={folderRule === 'required'} onChange={setEndToEnd} />
          </div>
        )}
      </NameDialog>
      {work.elements}
    </div>
  )
}
