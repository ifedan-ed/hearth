// Notes, as OneNote lays it out, inside Hearth's frame: the notebooks
// and their sections on the left, the section's pages beside them, and
// the open page. On a phone one of the three shows at a time (the
// navigation slides in; the page list gives way to the open page).
//
// Routes: /notes (the last section, else one's default folder), /notes/s/<section>, /notes/p/<page>
// (?s=<section> when opened from a section it is filed in), /notes/new
// (a page in the default folder, made when missing),
// /notes/tags (every tag), /notes/tags?t=<tag> (its pages; ?t= on a page
// keeps them beside it),
// /notes/file/<file id> (Files opens a page here), /notes/clip (the web
// clipper's tab).
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { lazyScreen, type ScreenProps } from '../../shell/modules'
import { ApiError, wordsOf } from '../../api/client'
import { on } from '../../lib/events'
import { goBack, match, navigate, useSearch } from '../../lib/router'
import { see, useSeen } from '../../lib/seen'
import { useUsable } from '../../lib/usable'
import { useTitle } from '../../lib/title'
import { NoAccess } from '../../shell/noaccess'
import { AppFrame, AppNavigation, NavCaption, NavItem, NavSettings, NavToggle, useNavigationDrawerOpen } from '../../ui/layout'
import { NavTreeRow } from '../../ui/navtree'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { useRows } from '../../ui/find'
import { arraySource, SelectionBar, useBarAtFoot, useSelection, type BarAction, type SelectionApi } from '../../ui/selection'
import { copyText } from '../../ui/copy'
import { Button, Empty, ErrorText, IconButton, Loading, toast } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { filesApi, type Item } from '../files/fapi'
import { routeOf } from '../files/paths'
import { diaryOffered, foldedBooks, fullWidth, lastDiary, lastSection, napi, refuseDiary, rememberDiary, rememberFolded, rememberFullWidth, rememberSection, type Notebook, type Page, type PageInfo, type Section } from './napi'
import { PageEditor } from './PageEditor'
import { PageRow } from './PageRow'
import { dayLabel, isDiary } from './diary'
import './notes.css'
import '../../ui/shared.css'

const Details = lazy(() => import('../files/Details').then((m) => ({ default: m.Details })))
const NameDialog = lazy(() => import('../files/parts').then((m) => ({ default: m.NameDialog })))
const SavePage = lazy(() => import('./SavePage'))
// The import dialog, with its styles, loads when it is opened.
const ImportDialog = lazy(() => import('./Import'))
// Choosing a colour or a section, when it is asked.
const choose = () => import('./Choose')
const ColourDialog = lazy(() => choose().then((m) => ({ default: m.ColourDialog })))
const PlaceSection = lazy(() => choose().then((m) => ({ default: m.PlaceSection })))
const SectionPicker = lazy(() => choose().then((m) => ({ default: m.SectionPicker })))
type Props<F extends (p: never) => unknown> = Parameters<F>[0]
// A diary's calendar, years and months, only when one is opened.
const DiaryList = lazyScreen<Props<typeof import('./Diary').DiaryList>>(() => import('./Diary').then((m) => ({ default: m.DiaryList })))
const tagViews = () => import('./Tags')
const TagsNav = lazyScreen<Props<typeof import('./Tags').TagsNav>>(() => tagViews().then((m) => ({ default: m.TagsNav })))
const TagPages = lazyScreen<Props<typeof import('./Tags').TagPages>>(() => tagViews().then((m) => ({ default: m.TagPages })))
// The web clipper's tab loads only on /notes/clip, which the bookmarklet
// opens; opening Notes itself never needs it.
const ClipScreen = lazy(() => import('./Clip').then((m) => ({ default: m.ClipScreen })))

type Dialogs =
  | { kind: 'notebook' }
  | { kind: 'rename-notebook'; nb: Notebook }
  | { kind: 'section'; nb: Notebook }
  | { kind: 'rename-section'; id: number; name: string }
  | { kind: 'color'; id: number; what: 'notebook' | 'section'; color: string }
  | { kind: 'place'; sec: Section; nb: Notebook; merge: boolean }
  | { kind: 'pick'; title: string; action: string; run: (section: number) => Promise<void> }
  | { kind: 'import' }
  | { kind: 'save' }

// refused says why something was not done.
const refused = (e: unknown, other: string) => toast(e instanceof ApiError ? e.message : other)

// roomBeyondSheet says whether the open page's pane is wider than the
// sheet with its margins: the width notes.css's note-scroll container
// query switches at (892 px).
function roomBeyondSheet(): boolean {
  return (document.querySelector('.note-scroll')?.clientWidth ?? 0) >= 892
}

export default function NotesScreen({ path, boot }: ScreenProps) {
  if (path === '/notes/clip') return <Suspense fallback={<Loading />}><ClipScreen /></Suspense>
  return <Notes path={path} me={boot.user?.id ?? 0} />
}

// Only /notes mounts this child. A late reply can refresh the notebooks
// after a pick, but only the original visit can open its default section.
function LandingSection({ sections, defaultFolder, busy, landed }: { sections: Section[]; defaultFolder: () => Promise<number>; busy: boolean; landed: { current: number } }) {
  const drawer = useNavigationDrawerOpen()
  const [made, setMade] = useState(0)
  const section = useMemo(() => {
    // A shared notebook can sort first. Prefer the last section still
    // available, then this person's own default folder.
    const last = lastSection()
    return sections.find((s) => s.id === last)?.id ?? sections.find((s) => s.default)?.id
  }, [sections]) ?? made
  useEffect(() => {
    if (section) return
    let active = true
    void defaultFolder().then((id) => { if (active) setMade(id) }, () => { if (active) toast('Could not open your notebook') })
    return () => { active = false }
  }, [section, defaultFolder])
  useEffect(() => {
    if (section && !drawer && !busy && location.pathname === '/notes') {
      landed.current = section
      navigate(`/notes/s/${section}`, true)
    }
  }, [section, drawer, busy, landed])
  return null
}

function Notes({ path, me }: { path: string; me: number }) {
  const search = useSearch()
  const pageID = match('/notes/p/:id', path)?.id ?? ''
  const fromSection = Number(new URLSearchParams(search).get('s')) || 0
  const tag = new URLSearchParams(search).get('t') ?? ''
  const tags = !!tag || path === '/notes/tags'
  const [tagsOpen, setTagsOpen] = useState(!!tag)
  const routeSection = Number(match('/notes/s/:id', path)?.id) || 0
  const [books, setBooks] = useSeen<Notebook[] | null>('notebooks', null)
  const [page, setPage] = useState<Page | null>(null)
  const [pageError, setPageError] = useState<unknown>(null)
  const [error, setError] = useState<unknown>(null)
  // Why the open section's pages could not be read, and an address that
  // led to no page or notebook of this person's.
  const [sectionError, setSectionError] = useState<unknown>(null)
  const [gone, setGone] = useState<{ path: string; what: 'note' | 'notebook' } | null>(null)
  const [dialog, setDialog] = useState<Dialogs | null>(search === '?save' ? { kind: 'save' } : null)
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; actions: MenuAction[] } | null>(null)
  const [panel, setPanel] = useState<{ item: Item; section: string } | null>(null)
  const [loadNo, setLoadNo] = useState(0)
  const [wide, setWide] = useState(fullWidth)
  const [bookKind, setBookKind] = useState<'notebook' | 'diary'>('notebook')

  // While a page is on its way the section it was opened from stays, and its
  // list with it.
  const last = useRef(0)
  const section = routeSection || fromSection || (!pageID ? 0 : page?.id === pageID ? page.section.id : last.current)
  last.current = section
  const [pages, setPages] = useSeen<PageInfo[] | null>(section ? `leaves:${section}` : '', null)
  const allSections = useMemo(() => (books ?? []).flatMap((b) => b.sections.map((s) => ({ ...s, notebook: b }))), [books])
  const current = allSections.find((s) => s.id === section)
  const canEditHere = current?.notebook.canEdit ?? false
  // The open section is a diary's. Until the notebooks have loaded, as
  // this browser remembers it, so opening a diary asks for its days and
  // never for every page it has.
  const diary = books ? isDiary(current?.notebook) : !!section && section === lastDiary()
  // What a page is called: a diary's by its date written out.
  const label = useCallback((title: string) => (diary ? dayLabel(title) : title), [diary])

  // Notebooks folded away in the navigation (remembered per person on
  // this browser). Opening a section of a folded notebook unfolds it, and
  // while the open notebook is folded its open section stays in view.
  const [folded, setFoldedState] = useState<number[]>(() => foldedBooks(me))
  const setFolded = (ids: number[]) => { setFoldedState(ids); rememberFolded(me, ids) }
  const openBook = current?.notebook.id ?? 0
  useEffect(() => {
    if (openBook && folded.includes(openBook)) setFolded(folded.filter((x) => x !== openBook))
    // Only when another notebook opens, not on every fold.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [openBook])
  const toggleFold = (id: number) => setFolded(folded.includes(id) ? folded.filter((x) => x !== id) : [...folded, id])

  const landed = useRef(0)
  const loadBooks = useCallback(async () => {
    try {
      const list = await napi.notebooks()
      setBooks(list)
      setError(null)
      // The section /notes opened from memory is gone meanwhile: the next one.
      const at = landed.current
      if (location.pathname === `/notes/s/${at}` && !list.some((b) => b.sections.some((s) => s.id === at))) navigate('/notes', true)
    } catch (e) {
      setError(e)
    }
  }, [])
  useEffect(() => { void loadBooks() }, [loadBooks])
  useTitle(page?.title && `${label(page.title)} - Notes`)

  // New page can be pressed while /notes is still finding the same
  // folder. Both callers share the POST and the notebook refresh.
  const pendingFolder = useRef<Promise<number> | null>(null)
  const defaultFolder = useCallback(() => {
    pendingFolder.current ??= napi.defaultFolder()
      .then(({ sectionId }) => { void loadBooks(); return sectionId })
      .finally(() => { pendingFolder.current = null })
    return pendingFolder.current
  }, [loadBooks])

  // /notes/new and /notes/file/<id> lead somewhere real. One
  // page per visit to /notes/new: the notebooks reload while it is made
  // (the default folder may be new), and that must not make another.
  const making = useRef(false)
  useEffect(() => {
    if (!books) return
    const file = Number(match('/notes/file/:id', path)?.id)
    if (file) {
      void napi.byFile(file).then((id) => navigate(`/notes/p/${id}`, true), () => setGone({ path, what: 'note' }))
      return
    }
    if (path === '/notes/new') {
      if (making.current) return
      making.current = true
      void newPage(0, true).finally(() => { making.current = false })
    }
  }, [books, path])

  // /notes/shared/<share>: a notebook shared with one, opened from the
  // bell (shares.SetNotifyLink). In one's files it opens at its first
  // section; not yet, Add to my notes places the share at the top of
  // one's files, where Notes finds shared notebooks, and opens it. Asked
  // once per address (the effect runs again as the notebooks reload).
  const askedShare = useRef(0)
  useEffect(() => {
    const share = Number(match('/notes/shared/:id', path)?.id)
    if (!share || !books || askedShare.current === share) return
    askedShare.current = share
    void import('./openShare').then((m) => m.openShare(share, books, setBooks)).then((found) => { if (!found) setGone({ path, what: 'notebook' }) }, setError)
  }, [path, books])

  // The section's pages. Only the latest load's answer is kept: loads
  // overlap (a section opened while a reload after a change, such as an
  // import's files arriving, is still on its way), and an older answer
  // landing last put the previous section's pages under the new one's
  // name (notes-width.spec, after its import).
  // A diary loads its own (Diary.tsx): it is told to by daysNo.
  const pagesLoad = useRef(0)
  const [daysNo, setDaysNo] = useState(0)
  const loadPages = useCallback(async (id: number) => {
    const n = ++pagesLoad.current
    if (diary && id === section) return setDaysNo((x) => x + 1)
    try {
      const list = await napi.pages(id)
      if (id !== section) return see(`leaves:${id}`, list)
      if (n !== pagesLoad.current) return
      setPages(list)
      setSectionError(null)
    } catch (e) {
      if (n !== pagesLoad.current) return
      setPages(null)
      setSectionError(e)
    }
  }, [diary, section, setPages])
  useEffect(() => {
    if (!section) return
    rememberSection(section)
    if (diary) rememberDiary(section)
    setSectionError(null)
    void loadPages(section)
  }, [section, loadPages])

  // The open page. Only the latest load's answer is kept, as for the
  // pages above: a reload of the page being left (co-editing asked for
  // one, collab.ts) can still be on its way when another page is
  // clicked, and a long page's answer landing after a short one's put
  // the page left back on screen under the new page's address, where
  // typing would have edited it (notes-speed's 5,000-block page in
  // WebKit, 2026-12-05).
  const pageLoad = useRef(0)
  const loadPage = useCallback(async () => {
    const n = ++pageLoad.current
    if (!pageID) { setPage(null); return }
    try {
      const p = await napi.page(pageID)
      if (n !== pageLoad.current) return
      setPage(p)
      setPageError(null)
    } catch (e) {
      if (n !== pageLoad.current) return
      setPage(null)
      setPageError(e)
    }
  }, [pageID])
  useEffect(() => { void loadPage() }, [loadPage, loadNo])
  const reload = useCallback(() => setLoadNo((n) => n + 1), [])
  // Its notebook or section has another name: so has its path, which its
  // drawings are saved by.
  const spot = useRef({ id: '', at: '' })
  useEffect(() => {
    const id = page?.id ?? ''
    const at = current ? `${current.notebook.name}/${current.name}` : ''
    if (at && spot.current.at && spot.current.id === id && spot.current.at !== at && page?.section.id === current?.id) reload()
    spot.current = { id, at }
  }, [page?.id, current?.notebook.name, current?.name])
  useUsable(books !== null && (!pageID || page !== null || pageError !== null))

  // Files changing anywhere (a sync client, another tab, a co-editor's
  // save): the lists follow, a moment later.
  useEffect(() => {
    let t: ReturnType<typeof setTimeout> | undefined
    const off = on('files', () => {
      clearTimeout(t)
      t = setTimeout(() => {
        if (section) void loadPages(section)
        void loadBooks()
      }, 600)
    })
    return () => { off(); clearTimeout(t) }
  }, [section, loadPages, loadBooks])

  // newPage makes a page in sec; with none (0: made outside a section,
  // or the open one is read-only), in the default folder, which Hearth
  // makes when missing (decisions.md, 2026-12-09, "Notes' default
  // folder"). replace: the address is /notes/new, which the page takes.
  // fresh: the page just made, whose title is typed first (not on a phone,
  // where the keyboard would cover it).
  const fresh = useRef('')
  const newPage = async (sec = canEditHere ? section : 0, replace = false) => {
    try {
      if (!sec) sec = allSections.find((s) => s.default)?.id ?? await defaultFolder()
      const p = await napi.createPage(sec, 'Untitled page')
      void loadPages(sec)
      fresh.current = p.id
      navigate(`/notes/p/${p.id}`, replace)
    } catch (e) {
      refused(e, 'Could not make a page')
      if (replace) navigate('/notes', true)
    }
  }

  // The one offer of a diary, while the person has none and has not said
  // no: it makes the diary and opens today's page.
  const ownDiary = !!books?.some((b) => isDiary(b) && !b.shared)
  const [offered, setOffered] = useState(() => diaryOffered(me))
  const starting = useRef(false)
  const start = async () => {
    if (starting.current || !books) return
    starting.current = true
    try {
      const id = await (await import('./Diary')).startDiary(books)
      await loadBooks()
      navigate(`/notes/p/${id}`)
    } catch (e) {
      refused(e, 'Could not make the diary')
    } finally {
      starting.current = false
    }
  }
  // One's own diary leads the notebooks.
  const shelf = useMemo(() => books && [...books].sort((a, b) => Number(isDiary(b) && !b.shared) - Number(isDiary(a) && !a.shared)), [books])

  const share = async (p: string, section: string) => {
    try {
      setPanel({ item: await filesApi.stat(p), section })
    } catch (e) {
      refused(e, 'Could not open it')
    }
  }

  const openMenu = (e: React.MouseEvent, actions: MenuAction[]) => {
    e.preventDefault()
    e.stopPropagation()
    setMenu({ at: { x: e.clientX, y: e.clientY }, actions })
  }
  const bookMenu = (e: React.MouseEvent, nb: Notebook) => {
    openMenu(e, [
      { label: 'New section', icon: 'plus', run: () => setDialog({ kind: 'section', nb }), hidden: !nb.canEdit || isDiary(nb) },
      { label: 'Rename', icon: 'pencil', run: () => setDialog({ kind: 'rename-notebook', nb }), hidden: nb.shared || nb.default },
      { label: 'Colour', icon: 'palette', run: () => setDialog({ kind: 'color', id: nb.id, what: 'notebook', color: nb.color }), hidden: !nb.canEdit },
      { label: 'Share', icon: 'share', run: () => void share(nb.path, 'sharing'), hidden: nb.shared },
      // Files' folder routes are /files/all/<path> (routeOf); a shared
      // notebook's path is where its share is placed in one's files.
      { label: 'Show in Files', icon: 'folder', run: () => navigate(routeOf(nb.path)) },
      // The default folder's notebook has no Delete, nor its separator.
      ...(nb.default ? [] : ['sep', { label: nb.shared ? 'Leave' : 'Delete', icon: 'trash', danger: true, run: () => void remove({ nb }) }] satisfies MenuAction[]),
    ])
  }
  // remove asks, deletes (Choose.tsx) and leaves what is gone.
  const remove = async (what: Parameters<typeof import('./Choose').remove>[0]) => {
    if (!(await (await choose()).remove(what))) return
    navigate('/notes')
    void loadBooks()
  }
  const sectionMenu = (e: React.MouseEvent, sec: Section, nb: Notebook) => {
    const { id, name, color, default: isDefault } = sec
    const stays = !nb.canEdit || isDefault || isDiary(nb)
    openMenu(e, [
      { label: 'New page', icon: 'plus', run: () => void newPage(id), hidden: !nb.canEdit },
      { label: 'Rename', icon: 'pencil', run: () => setDialog({ kind: 'rename-section', id, name }), hidden: !nb.canEdit || isDefault },
      { label: 'Colour', icon: 'palette', run: () => setDialog({ kind: 'color', id, what: 'section', color }), hidden: !nb.canEdit },
      { label: 'Move to notebook…', icon: 'move', run: () => setDialog({ kind: 'place', sec, nb, merge: false }), hidden: stays },
      { label: 'Merge into section…', icon: 'fileIn', run: () => setDialog({ kind: 'place', sec, nb, merge: true }), hidden: stays },
      // A section is its notebook's folder of that name.
      { label: 'Show in Files', icon: 'folder', run: () => navigate(routeOf(nb.path + '/' + name)) },
      // The separator goes with Delete (not the default folder's).
      ...(nb.canEdit && !isDefault ? ['sep' as const] : []),
      { label: 'Delete', icon: 'trash', danger: true, hidden: !nb.canEdit || isDefault, run: () => void remove({ sec }) },
    ])
  }

  const pageMenu = (e: React.MouseEvent, info: { id: string; title: string; placed?: boolean }, p?: Page | null) => {
    openMenu(e, [
      { label: 'Move to section…', icon: 'move', hidden: !canEditHere || info.placed, run: () => setDialog({ kind: 'pick', title: `Move “${info.title}” to`, action: 'Move', run: async (to) => {
        await napi.change(info.id, { sectionId: to })
        void loadPages(section)
        navigate(`/notes/p/${info.id}`)
        reload()
      } }) },
      { label: 'Also file in…', icon: 'fileIn', run: () => setDialog({ kind: 'pick', title: `File “${info.title}” in another section too`, action: 'File it', run: async (to) => {
        await napi.place(info.id, to)
        toast('Filed')
        reload()
      } }) },
      { label: 'Take out of this section', icon: 'x', hidden: !info.placed, run: async () => {
        try {
          await napi.unplace(info.id, section)
        } catch (e) {
          return toast(wordsOf(e))
        }
        void loadPages(section)
      } },
      { label: 'Versions', icon: 'history', hidden: !p, run: () => p && void share(p.path, 'versions') },
      // The page's file in its folder, selected (Files' /files/id/<id>
      // finds it in one's tree, a share placed there included). A page
      // in the list is read first for its file.
      { label: 'Show in Files', icon: 'folder', run: async () => (await choose()).showInFiles(info.id, p) },
      { label: 'Copy link', icon: 'link', run: async () => {
        if (await copyText(`${location.origin}/notes/p/${info.id}`)) toast('Link copied')
      } },
      // Only for the open page, and only where the pane has room beyond
      // the sheet (notes.css): elsewhere it would change nothing.
      { label: 'Full width', icon: 'fullWidth', checked: wide, hidden: !p || !roomBeyondSheet(), run: () => {
        rememberFullWidth(!wide)
        setWide(!wide)
      } },
      'sep',
      { label: 'Delete', icon: 'trash', danger: true, hidden: !canEditHere || info.placed, run: async () => {
        if (!(await (await choose()).remove({ page: info }))) return
        void loadPages(section)
        if (pageID === info.id) navigate(`/notes/s/${section}`)
      } },
    ])
  }

  const pageHref = (p: PageInfo) => `/notes/p/${p.id}${p.placed ? `?s=${section}` : ''}`
  const openPage = (p: PageInfo) => navigate(pageHref(p))

  // The section's pages select as every list does (ui/selection); a
  // selection moves, takes out or deletes pages together.
  const shown = useRows(pages, (p) => `${label(p.title)} ${p.snippet}`, 'Search pages', { of: section, open: pageID, is: (p) => p.id === pageID })
  const rows = shown.found
  const source = useMemo(() => arraySource(rows, (p) => p.id), [rows])
  const sel = useSelection({ source, version: rows, reset: section, paged: shown.paged, open: (i) => openPage(rows[i]) })
  const foot = useBarAtFoot()
  const count = (n: number) => (n === 1 ? '1 page' : `${n} pages`)
  const barActions = (sel: SelectionApi<string>, rows: PageInfo[]): BarAction[] => {
    const chosen = rows.filter((p) => sel.keys.has(p.id))
    const filed = chosen.filter((p) => !p.placed)
    const bulk = async (fn: (p: PageInfo) => Promise<unknown>, done: string) => {
      await (await choose()).each(chosen, fn, done)
      sel.clear()
      void loadPages(section)
      reload()
    }
    return [
      { label: 'Move to section…', icon: 'move', hidden: !canEditHere || filed.length !== chosen.length, run: () => setDialog({ kind: 'pick', title: `Move ${count(chosen.length)} to`, action: 'Move',
        run: (to) => bulk((p) => napi.change(p.id, { sectionId: to }), `${count(chosen.length)} moved`) }) },
      { label: 'Take out of this section', icon: 'x', hidden: filed.length > 0, run: () => void bulk((p) => napi.unplace(p.id, section), `${count(chosen.length)} taken out`) },
      { label: 'Delete', icon: 'trash', danger: true, hidden: !canEditHere || filed.length !== chosen.length, run: async () => {
        if (!(await (await choose()).sure(count(chosen.length)))) return
        const open = chosen.some((p) => p.id === pageID)
        await bulk((p) => napi.deletePage(p.id), `${count(chosen.length)} deleted`)
        if (open) navigate(`/notes/s/${section}`)
      } },
    ]
  }
  const bar = <SelectionBar sel={sel} actions={barActions(sel, rows)} label="Selection" />
  return (
    <AppFrame className={`notes-app${pageID ? ' has-page' : ''}`} navigation={
      <AppNavigation label="Notebooks" top={
        <Button kind="primary" icon="plus" onClick={() => void newPage()}>New page</Button>
      } footer={
        <>
          <NavItem name="Save a web page" icon="globe" onClick={() => setDialog({ kind: 'save' })} />
          <NavItem name="Import notes" icon="importIn" onClick={() => setDialog({ kind: 'import' })} />
          <NavSettings name="Notes settings" href="/settings/notes" />
        </>
      }>
        {/* NavCaption and NavItem close the drawer in click capture. Open
            the dialog or menu in that same phase, so LandingSection
            never sees a closed drawer before the action takes over. */}
        <NavCaption title="Notebooks" action={<IconButton icon="plus" label="New notebook" onClickCapture={() => setDialog({ kind: 'notebook' })} />} />
        {books === null && !error && <Loading />}
        {books && !ownDiary && offered && (
          <NavItem name="Diary" icon="calendar" onClick={() => void start()} actions={<IconButton icon="x" label="Do not offer a diary" onClick={() => { refuseDiary(me); setOffered(false) }} />} />
        )}
        {shelf?.map((nb) => {
          // A diary is one row: its days are its one section.
          const only = isDiary(nb) && nb.sections.length === 1
          const open = !only && !folded.includes(nb.id)
          // Folded: its sections go, but for the one open now.
          const shown = open ? nb.sections : only ? [] : nb.sections.filter((s) => s.id === section)
          return (
            <div key={nb.id} className="note-book" style={{ ['--book' as string]: nb.color || 'var(--accent)' }}>
              <NavTreeRow depth={0} className="note-book-row" name={<>{nb.name}{nb.shared && <span className="muted"> · {nb.owner}</span>}</>} icon={isDiary(nb) ? 'calendar' : 'notebook'} active={only && nb.sections[0].id === section}
                fold={nb.sections.length && !only ? { open, toggle: () => toggleFold(nb.id), label: nb.name, controls: `note-book-${nb.id}` } : undefined}
                onContextMenu={(e) => bookMenu(e, nb)} onClick={() => nb.sections[0] && navigate(`/notes/s/${nb.sections[0].id}`)}
                actions={<IconButton icon="more" label={`Actions for ${nb.name}`} onClickCapture={(e) => bookMenu(e, nb)} />} />
              <div id={`note-book-${nb.id}`} role="group" aria-label={nb.name}>
                {shown.map((s) => (
                  <NavItem key={s.id} className="note-section-row" name={s.name} lead={<span className="note-tab" style={{ background: s.color || nb.color || 'var(--accent)' }} />}
                    href={`/notes/s/${s.id}`} active={s.id === section} onContextMenu={(e) => sectionMenu(e, s, nb)}
                    actions={<IconButton icon="more" label={`Actions for ${s.name}`} onClickCapture={(e) => sectionMenu(e, s, nb)} />} />
                ))}
              </div>
            </div>
          )
        })}
        <NavTreeRow depth={0} name="Tags" icon="tag" href="/notes/tags" active={tags && !(tag && tagsOpen)} fold={{ open: tagsOpen, toggle: () => setTagsOpen(!tagsOpen), label: 'Tags', controls: 'note-tags-list' }} />
        <div id="note-tags-list" role="group" aria-label="Tags">{tagsOpen && <Suspense fallback={<Loading />}><TagsNav active={tag} /></Suspense>}</div>
      </AppNavigation>
    }>
      {path === '/notes' && allSections.length > 0 &&
        <LandingSection sections={allSections} defaultFolder={defaultFolder} busy={!!(menu || dialog || panel)} landed={landed} />}
      {gone?.path === path ? <NoAccess what={gone.what} /> : <div className="notes-panes">
        <section className={`notes-list${pageID ? '' : ' shown'}`} aria-label="Pages">
          {tags ? <Suspense fallback={<Loading />}><TagPages key={tag} tag={tag} pageID={pageID} /></Suspense> : diary ? (
            <Suspense fallback={<Loading />}>
              <DiaryList key={section} section={section} name={!current || current.notebook.sections.length === 1 ? current?.notebook.name ?? 'Diary' : current.name} canEdit={canEditHere}
                pageID={pageID} pageTitle={page?.id === pageID ? page.title : ''} version={daysNo} bar={barActions} onMenu={pageMenu} onNewPage={() => void newPage()} />
            </Suspense>
          ) : <>
          {sel.selecting && !foot ? bar : (
            <div className="notes-list-head">
              <NavToggle />
              <h1>{current ? current.name : 'Notes'}</h1>
              {current && canEditHere && <IconButton icon="plus" label="New page" onClick={() => void newPage()} />}
              {rows.length > 0 && <IconButton icon="select" label="Select" onClick={sel.enter} />}
            </div>
          )}
          {(!sel.selecting || foot) && bar}
          {books !== null && <ErrorText error={error} />}
          {error && !books ? <NotNow error={error} retry={loadBooks} /> : section && sectionError ? <NoAccess what="notebook" error={sectionError} /> : books && books.length === 0 ? (
            <Empty icon="notebook" text="No notebooks yet">
              <div className="actions">
                <Button kind="primary" onClick={() => setDialog({ kind: 'notebook' })}>New notebook</Button>
                <Button onClick={() => setDialog({ kind: 'import' })}>Import notes</Button>
              </div>
            </Empty>
          ) : !section ? !books && <Loading /> : pages === null ? <Loading /> : pages.length === 0 ? (
            <Empty icon="doc" text="No pages in this section">
              {canEditHere && <Button kind="primary" onClick={() => void newPage()}>New page</Button>}
            </Empty>
          ) : (<>
            {shown.find}
            <ul key={shown.page} className="notes-pages" role="grid" aria-label="Pages" {...sel.listProps}>
              {shown.rows.map((p, k) => (
                <PageRow key={p.id} page={p} i={shown.paged.first + k} sel={sel} href={pageHref(p)} active={p.id === pageID} date={new Date(p.updated).toLocaleDateString()} onMenu={(e) => pageMenu(e, p)} />
              ))}
            </ul>
            {shown.pager}
          </>)}
          </>}
        </section>
        <section className={`notes-page${pageID ? ' shown' : ''}`} aria-label="Page">
          {pageID ? (
            page ? (
              <PageEditor key={page.id} page={page} me={me} fresh={fresh} reload={reload} fullWidth={wide} heading={diary && label(page.title) !== page.title ? label(page.title) : undefined}
                onRenamed={(p) => { setPage((cur) => cur && { ...cur, title: p.title, path: p.path }); void loadPages(section) }}
                onMenu={(e) => pageMenu(e, { id: page.id, title: label(page.title), placed: !!fromSection && fromSection !== page.section.id }, page)}
                back={() => goBack(`/notes/s/${section || page.section.id}`)} />
            ) : pageError ? <NoAccess what="note" error={pageError} /> : <Loading />
          ) : (
            <Empty icon="notebook" text={tags ? 'Pick a page' : section && !sectionError ? 'Pick a page, or make a new one' : 'Pick a section'} />
          )}
        </section>
      </div>}

      {panel && <Suspense fallback={null}><Details key={panel.item.id + panel.section} item={panel.item} section={panel.section} onClose={() => setPanel(null)} onChanged={() => void loadBooks()} /></Suspense>}
      {menu && <RowMenu at={menu.at} actions={menu.actions} close={() => setMenu(null)} />}
      <Suspense fallback={null}>
        {dialog?.kind === 'notebook' && <NameDialog open title="New notebook" action="Create" initial="" onClose={() => { setDialog(null); setBookKind('notebook') }}
          lead={!ownDiary &&
            <div className="segmented" role="tablist" aria-label="Kind">
              {(['notebook', 'diary'] as const).map((k) => (
                <button key={k} type="button" role="tab" aria-selected={bookKind === k} onClick={() => setBookKind(k)}>{k === 'notebook' ? 'Notebook' : 'Diary'}</button>
              ))}
            </div>
          }
          onSave={async (name) => {
            const nb = await napi.createNotebook(name, ownDiary ? 'notebook' : bookKind)
            await loadBooks()
            navigate(`/notes/s/${nb.sections[0].id}`)
          }} />}
        {dialog?.kind === 'rename-notebook' && <NameDialog open title="Rename notebook" action="Rename" initial={dialog.nb.name} onClose={() => setDialog(null)}
          onSave={async (name) => { await napi.updateNotebook(dialog.nb.id, { name }); await loadBooks() }} />}
        {dialog?.kind === 'section' && <NameDialog open title="New section" action="Create" initial="" onClose={() => setDialog(null)}
          onSave={async (name) => {
            const s = await napi.createSection(dialog.nb.id, name)
            await loadBooks()
            navigate(`/notes/s/${s.id}`)
          }} />}
        {dialog?.kind === 'rename-section' && <NameDialog open title="Rename section" action="Rename" initial={dialog.name} onClose={() => setDialog(null)}
          onSave={async (name) => { await napi.updateSection(dialog.id, { name }); await loadBooks() }} />}
        {dialog?.kind === 'color' && <ColourDialog color={dialog.color} onClose={() => setDialog(null)} onPick={async (c) => {
          await (dialog.what === 'notebook' ? napi.updateNotebook(dialog.id, { color: c }) : napi.updateSection(dialog.id, { color: c }))
          void loadBooks()
        }} />}
        {dialog?.kind === 'place' && <PlaceSection {...dialog} books={books ?? []} onClose={() => setDialog(null)} onDone={(id) => { void loadBooks(); navigate(`/notes/s/${id}`); void loadPages(id); reload() }} />}
        {dialog?.kind === 'pick' && <SectionPicker books={books ?? []} title={dialog.title} action={dialog.action} onPick={dialog.run} onClose={() => setDialog(null)} />}
      </Suspense>
      {dialog?.kind === 'save' && <Suspense fallback={null}><SavePage onClose={() => setDialog(null)} onSaved={(id) => { void loadBooks(); void loadPages(id) }} /></Suspense>}
      {dialog?.kind === 'import' && <Suspense fallback={null}><ImportDialog open onClose={() => setDialog(null)} onDone={() => void loadBooks()} /></Suspense>}
    </AppFrame>
  )
}
