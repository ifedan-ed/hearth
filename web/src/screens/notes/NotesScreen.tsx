// Notes, as OneNote lays it out, inside Hearth's frame: the notebooks
// and their sections on the left, the section's pages beside them, and
// the open page. On a phone one of the three shows at a time (the
// navigation slides in; the page list gives way to the open page).
//
// Routes: /notes (the last section, else one's default folder), /notes/s/<section>, /notes/p/<page>
// (?s=<section> when opened from a section it is filed in), /notes/new
// (a page in the default folder, made when missing),
// /notes/file/<file id> (Files opens a page here), /notes/clip (the web
// clipper's tab).
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { ScreenProps } from '../../shell/modules'
import { api, ApiError, type Schemas } from '../../api/client'
import { on } from '../../lib/events'
import { match, navigate, useSearch } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { NoAccess } from '../../shell/noaccess'
import { AppFrame, AppNavigation, NavCaption, NavItem, NavSettings, NavToggle, useNavigationDrawerOpen } from '../../ui/layout'
import { Icon } from '../../ui/icons'
import { NavTreeRow } from '../../ui/navtree'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { arraySource, SelectionBar, SelectMark, useBarAtFoot, useSelection, type BarAction } from '../../ui/selection'
import { ask, Button, Dialog, Empty, ErrorText, IconButton, Loading, toast } from '../../ui/ui'
import { Details } from '../files/Details'
import { filesApi, type Item } from '../files/fapi'
import { routeOf } from '../files/paths'
import { NameDialog } from '../files/parts'
import { foldedBooks, fullWidth, lastSection, napi, rememberFolded, rememberFullWidth, rememberSection, type Notebook, type Page, type PageInfo, type Section } from './napi'
import { PageEditor } from './PageEditor'
import { accountZone, dayTitle, isDiary } from './diary'
import './notes.css'
import '../../ui/shared.css'

// The import dialog, with its styles, loads when it is opened.
const ImportDialog = lazy(() => import('./Import').then((m) => ({ default: m.ImportDialog })))
// The web clipper's tab loads only on /notes/clip, which the bookmarklet
// opens; opening Notes itself never needs it.
const ClipScreen = lazy(() => import('./Clip').then((m) => ({ default: m.ClipScreen })))

const palette = ['', '#0070ad', '#2e7d32', '#c62828', '#6a1b9a', '#ef6c00', '#00838f', '#5d4037']

type Dialogs =
  | { kind: 'notebook' }
  | { kind: 'rename-notebook'; nb: Notebook }
  | { kind: 'section'; nb: Notebook }
  | { kind: 'rename-section'; id: number; name: string }
  | { kind: 'color'; id: number; what: 'notebook' | 'section'; color: string }
  | { kind: 'pick'; title: string; action: string; run: (section: number) => Promise<void> }
  | { kind: 'import' }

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
function LandingSection({ sections, defaultFolder, busy }: { sections: Section[]; defaultFolder: () => Promise<number>; busy: boolean }) {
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
    if (section && !drawer && !busy && location.pathname === '/notes') navigate(`/notes/s/${section}`, true)
  }, [section, drawer, busy])
  return null
}

function Notes({ path, me }: { path: string; me: number }) {
  const search = useSearch()
  const pageID = match('/notes/p/:id', path)?.id ?? ''
  const fromSection = Number(new URLSearchParams(search).get('s')) || 0
  const routeSection = Number(match('/notes/s/:id', path)?.id) || 0
  const [books, setBooks] = useState<Notebook[] | null>(null)
  const [pages, setPages] = useState<PageInfo[] | null>(null)
  const [page, setPage] = useState<Page | null>(null)
  const [pageError, setPageError] = useState<unknown>(null)
  const [error, setError] = useState<unknown>(null)
  // Why the open section's pages could not be read, and an address that
  // led to no page or notebook of this person's.
  const [sectionError, setSectionError] = useState<unknown>(null)
  const [gone, setGone] = useState<{ path: string; what: 'note' | 'notebook' } | null>(null)
  const [dialog, setDialog] = useState<Dialogs | null>(null)
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; actions: MenuAction[] } | null>(null)
  const [panel, setPanel] = useState<{ item: Item; section: string } | null>(null)
  const [loadNo, setLoadNo] = useState(0)
  const [wide, setWide] = useState(fullWidth)
  const [bookKind, setBookKind] = useState<'notebook' | 'diary'>('notebook')

  const section = routeSection || fromSection || (pageID ? page?.section.id ?? 0 : 0)
  const allSections = useMemo(() => (books ?? []).flatMap((b) => b.sections.map((s) => ({ ...s, notebook: b }))), [books])
  const current = allSections.find((s) => s.id === section)
  const canEditHere = current?.notebook.canEdit ?? false
  const diary = isDiary(current?.notebook)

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

  const loadBooks = useCallback(async () => {
    try {
      setBooks(await napi.notebooks())
      setError(null)
    } catch (e) {
      setError(e)
    }
  }, [])
  useEffect(() => { void loadBooks() }, [loadBooks])
  useEffect(() => { document.title = (page?.title ? page.title + ' - ' : '') + 'Notes - Hearth Suite' }, [page?.title])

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
    // ?section=<id>: a section's link opened by someone the notebook is
    // shared with (the link's page sends them here) opens at that section.
    const wanted = Number(new URLSearchParams(search).get('section')) || 0
    const openIn = (list: Notebook[], file: number) => {
      const secs = list.find((b) => b.id === file)?.sections ?? []
      const to = secs.find((x) => x.id === wanted) ?? secs[0]
      navigate(to ? `/notes/s/${to.id}` : '/notes', true)
    }
    void (async () => {
      const { shares } = await api<{ shares: Schemas['Incoming'][] }>('GET', '/shares/with-me')
      const s = shares.find((x) => x.shareId === share)
      if (!s) {
        setGone({ path, what: 'notebook' })
      } else if (s.path) {
        openIn(books, s.fileId)
      } else if (await ask(`${s.name} · ${s.ownerName || s.owner}`, 'Add to my notes', false)) {
        await api('POST', `/shares/${share}/place`)
        const list = await napi.notebooks()
        setBooks(list)
        openIn(list, s.fileId)
      } else {
        navigate('/notes', true)
      }
    })().catch(setError)
  }, [path, books])

  // The section's pages. Only the latest load's answer is kept: loads
  // overlap (a section opened while a reload after a change, such as an
  // import's files arriving, is still on its way), and an older answer
  // landing last put the previous section's pages under the new one's
  // name (notes-width.spec, after its import).
  const pagesLoad = useRef(0)
  const loadPages = useCallback(async (id: number) => {
    const n = ++pagesLoad.current
    try {
      const list = await napi.pages(id)
      if (n !== pagesLoad.current) return
      setPages(list)
      setSectionError(null)
    } catch (e) {
      if (n !== pagesLoad.current) return
      setPages([])
      setSectionError(e)
    }
  }, [])
  useEffect(() => {
    if (!section) { setPages(null); return }
    rememberSection(section)
    setPages(null)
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
  const newPage = async (sec = canEditHere ? section : 0, replace = false) => {
    try {
      if (!sec) sec = allSections.find((s) => s.default)?.id ?? await defaultFolder()
      const p = await napi.createPage(sec, 'Untitled page')
      void loadPages(sec)
      navigate(`/notes/p/${p.id}`, replace)
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not make a page')
      if (replace) navigate('/notes', true)
    }
  }

  // today opens the diary's page for today in the account's zone, made
  // (and put first, so the newest day leads the list) when there is none
  // yet. One at a time: a second press while the first is on its way
  // must not make a second page for the same day.
  const opening = useRef(false)
  const today = async () => {
    if (opening.current || !section) return
    opening.current = true
    try {
      const title = dayTitle(new Date(), await accountZone())
      const list = await napi.pages(section)
      const have = list.find((p) => p.title === title && !p.placed)
      if (have) {
        navigate(`/notes/p/${have.id}`)
        return
      }
      const p = await napi.createPage(section, title)
      await napi.change(p.id, { after: '' })
      void loadPages(section)
      navigate(`/notes/p/${p.id}`)
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not open today')
    } finally {
      opening.current = false
    }
  }

  const share = async (p: string, section: string) => {
    try {
      setPanel({ item: await filesApi.stat(p), section })
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not open it')
    }
  }

  const bookMenu = (e: React.MouseEvent, nb: Notebook) => {
    e.preventDefault()
    e.stopPropagation()
    setMenu({ at: { x: e.clientX, y: e.clientY }, actions: [
      { label: 'New section', icon: 'plus', run: () => setDialog({ kind: 'section', nb }), hidden: !nb.canEdit },
      { label: 'Rename', icon: 'pencil', run: () => setDialog({ kind: 'rename-notebook', nb }), hidden: nb.shared || nb.default },
      { label: 'Colour', icon: 'palette', run: () => setDialog({ kind: 'color', id: nb.id, what: 'notebook', color: nb.color }), hidden: !nb.canEdit },
      { label: 'Share', icon: 'share', run: () => void share(nb.path, 'sharing'), hidden: nb.shared },
      // Files' folder routes are /files/all/<path> (routeOf); a shared
      // notebook's path is where its share is placed in one's files.
      { label: 'Show in Files', icon: 'folder', run: () => navigate(routeOf(nb.path)) },
      // The default folder's notebook has no Delete, nor its separator.
      ...(nb.default ? [] : ['sep', { label: nb.shared ? 'Leave' : 'Delete', icon: 'trash', danger: true, run: () => void deleteBook(nb) }] satisfies MenuAction[]),
    ] })
  }
  const deleteBook = async (nb: Notebook) => {
    if (!(await ask(nb.shared ? `Stop seeing ${nb.name}?` : `Delete ${nb.name} and all its pages? It goes to the trash in Files.`, nb.shared ? 'Leave' : 'Delete'))) return
    try {
      await napi.deleteNotebook(nb.id)
      navigate('/notes')
      void loadBooks()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Could not delete it')
    }
  }
  const sectionMenu = (e: React.MouseEvent, { id, name, color, default: isDefault }: Section, nb: Notebook) => {
    e.preventDefault()
    e.stopPropagation()
    setMenu({ at: { x: e.clientX, y: e.clientY }, actions: [
      { label: 'New page', icon: 'plus', run: () => void newPage(id), hidden: !nb.canEdit },
      { label: 'Rename', icon: 'pencil', run: () => setDialog({ kind: 'rename-section', id, name }), hidden: !nb.canEdit || isDefault },
      { label: 'Colour', icon: 'palette', run: () => setDialog({ kind: 'color', id, what: 'section', color }), hidden: !nb.canEdit },
      // A section is its notebook's folder of that name.
      { label: 'Show in Files', icon: 'folder', run: () => navigate(routeOf(nb.path + '/' + name)) },
      // The separator goes with Delete (not the default folder's).
      ...(nb.canEdit && !isDefault ? ['sep' as const] : []),
      { label: 'Delete', icon: 'trash', danger: true, hidden: !nb.canEdit || isDefault, run: async () => {
        if (!(await ask(`Delete the section ${name} and its pages? It goes to the trash in Files.`, 'Delete'))) return
        try {
          await napi.deleteSection(id)
          navigate('/notes')
          void loadBooks()
        } catch (err) {
          toast(err instanceof ApiError ? err.message : 'Could not delete it')
        }
      } },
    ] })
  }

  const pageMenu = (e: React.MouseEvent, info: { id: string; title: string; placed?: boolean }, p?: Page | null) => {
    e.preventDefault()
    e.stopPropagation()
    const canEdit = current?.notebook.canEdit ?? false
    setMenu({ at: { x: e.clientX, y: e.clientY }, actions: [
      { label: 'Move to section…', icon: 'move', hidden: !canEdit || info.placed, run: () => setDialog({ kind: 'pick', title: `Move “${info.title}” to`, action: 'Move', run: async (to) => {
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
        await napi.unplace(info.id, section)
        void loadPages(section)
      } },
      { label: 'Versions', icon: 'history', hidden: !p, run: () => p && void share(p.path, 'versions') },
      // The page's file in its folder, selected (Files' /files/id/<id>
      // finds it in one's tree, a share placed there included). A page
      // in the list is read first for its file.
      { label: 'Show in Files', icon: 'folder', run: async () => {
        try {
          navigate(`/files/id/${(p ?? (await napi.page(info.id))).fileId}`)
        } catch (err) {
          toast(err instanceof ApiError ? err.message : 'Could not open it')
        }
      } },
      { label: 'Copy link', icon: 'link', run: () => { void navigator.clipboard?.writeText(`${location.origin}/notes/p/${info.id}`); toast('Link copied') } },
      // Only for the open page, and only where the pane has room beyond
      // the sheet (notes.css): elsewhere it would change nothing.
      { label: 'Full width', icon: 'fullWidth', checked: wide, hidden: !p || !roomBeyondSheet(), run: () => {
        rememberFullWidth(!wide)
        setWide(!wide)
      } },
      'sep',
      { label: 'Delete', icon: 'trash', danger: true, hidden: !canEdit || info.placed, run: async () => {
        if (!(await ask(`Delete “${info.title}”? It goes to the trash in Files.`, 'Delete'))) return
        try {
          await napi.deletePage(info.id)
          void loadPages(section)
          if (pageID === info.id) navigate(`/notes/s/${section}`)
        } catch (err) {
          toast(err instanceof ApiError ? err.message : 'Could not delete it')
        }
      } },
    ] })
  }

  const pageHref = (p: PageInfo) => `/notes/p/${p.id}${p.placed ? `?s=${section}` : ''}`
  const openPage = (p: PageInfo) => navigate(pageHref(p))
  const showList = !pageID

  // The section's pages select as every list does (ui/selection); a
  // selection moves, takes out or deletes pages together.
  const rows = useMemo(() => pages ?? [], [pages])
  const source = useMemo(() => arraySource(rows, (p) => p.id), [rows])
  const sel = useSelection({ source, version: rows, reset: section, open: (i) => openPage(rows[i]) })
  const foot = useBarAtFoot()
  const chosen = rows.filter((p) => sel.keys.has(p.id))
  const filed = chosen.filter((p) => !p.placed)
  const bulk = async (fn: (p: PageInfo) => Promise<unknown>, done: string) => {
    let failed = 0
    for (const p of chosen) await fn(p).catch(() => failed++)
    toast(failed ? `${failed} could not be changed` : done)
    sel.clear()
    void loadPages(section)
    reload()
  }
  const count = (n: number) => (n === 1 ? '1 page' : `${n} pages`)
  const barActions: BarAction[] = [
    { label: 'Move to section…', icon: 'move', hidden: !canEditHere || filed.length !== chosen.length, run: () => setDialog({ kind: 'pick', title: `Move ${count(chosen.length)} to`, action: 'Move',
      run: (to) => bulk((p) => napi.change(p.id, { sectionId: to }), `${count(chosen.length)} moved`) }) },
    { label: 'Take out of this section', icon: 'x', hidden: filed.length > 0, run: () => void bulk((p) => napi.unplace(p.id, section), `${count(chosen.length)} taken out`) },
    { label: 'Delete', icon: 'trash', danger: true, hidden: !canEditHere || filed.length !== chosen.length, run: async () => {
      if (!(await ask(`Delete ${count(chosen.length)}? They go to the trash in Files.`, 'Delete'))) return
      const open = chosen.some((p) => p.id === pageID)
      await bulk((p) => napi.deletePage(p.id), `${count(chosen.length)} deleted`)
      if (open) navigate(`/notes/s/${section}`)
    } },
  ]
  const { toggle, extendTo } = sel
  return (
    <AppFrame className={`notes-app${pageID ? ' has-page' : ''}`} navigation={
      <AppNavigation label="Notebooks" top={
        <Button kind="primary" icon="plus" onClick={() => void newPage()}>New page</Button>
      } footer={
        <>
          <NavItem name="Import notes" icon="importIn" onClick={() => setDialog({ kind: 'import' })} />
          <NavSettings name="Notes settings" href="/settings/notes" />
        </>
      }>
        {/* NavCaption and NavItem close the drawer in click capture. Open
            the dialog or menu in that same phase, so LandingSection
            never sees a closed drawer before the action takes over. */}
        <NavCaption title="Notebooks" action={<IconButton icon="plus" label="New notebook" onClickCapture={() => setDialog({ kind: 'notebook' })} />} />
        {books === null && <Loading />}
        {books?.map((nb) => {
          const open = !folded.includes(nb.id)
          // Folded: its sections go, but for the one open now.
          const shown = open ? nb.sections : nb.sections.filter((s) => s.id === section)
          return (
            <div key={nb.id} className="note-book" style={{ ['--book' as string]: nb.color || 'var(--accent)' }}>
              <NavTreeRow depth={0} className="note-book-row" name={<>{nb.name}{nb.shared && <span className="muted"> · {nb.owner}</span>}</>} icon={isDiary(nb) ? 'calendar' : 'notebook'}
                fold={nb.sections.length ? { open, toggle: () => toggleFold(nb.id), label: nb.name, controls: `note-book-${nb.id}` } : undefined}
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
      </AppNavigation>
    }>
      {path === '/notes' && allSections.length > 0 &&
        <LandingSection sections={allSections} defaultFolder={defaultFolder} busy={!!(menu || dialog || panel)} />}
      {gone?.path === path ? <NoAccess what={gone.what} /> : <div className="notes-panes">
        <section className={`notes-list${showList ? ' shown' : ''}`} aria-label="Pages">
          {sel.selecting && !foot ? <SelectionBar sel={sel} actions={barActions} label="Selection" /> : (
            <div className="notes-list-head">
              <NavToggle />
              <h1>{current ? current.name : 'Notes'}</h1>
              {current && canEditHere && diary && <Button kind="primary" icon="calendar" onClick={() => void today()}>Today</Button>}
              {current && canEditHere && <IconButton icon="plus" label="New page" onClick={() => void newPage()} />}
              {rows.length > 0 && <IconButton icon="select" label="Select" onClick={sel.enter} />}
            </div>
          )}
          {(!sel.selecting || foot) && <SelectionBar sel={sel} actions={barActions} label="Selection" />}
          <ErrorText error={error} />
          {section && sectionError ? <NoAccess what="notebook" error={sectionError} /> : books && books.length === 0 ? (
            <Empty icon="notebook" text="No notebooks yet">
              <div className="actions">
                <Button kind="primary" onClick={() => setDialog({ kind: 'notebook' })}>New notebook</Button>
                <Button onClick={() => setDialog({ kind: 'import' })}>Import notes</Button>
              </div>
            </Empty>
          ) : !section ? null : pages === null ? <Loading /> : pages.length === 0 ? (
            <Empty icon="doc" text="No pages in this section">
              {canEditHere && (diary ? <Button kind="primary" icon="calendar" onClick={() => void today()}>Today</Button>
                : <Button kind="primary" onClick={() => void newPage()}>New page</Button>)}
            </Empty>
          ) : (
            <ul className="notes-pages" role="grid" aria-label="Pages" {...sel.listProps}>
              {pages.map((p, i) => (
                <li key={p.id} role="row" {...sel.rowProps(i)} className={p.id === pageID ? 'active' : ''} onContextMenu={(e) => pageMenu(e, p)}>
                  <span className="np-lead sel-slot" role="gridcell">
                    <Icon name={p.placed ? 'fileIn' : 'doc'} size={18} />
                    <SelectMark on={sel.keys.has(p.id)} tab={sel.focus === i} label={p.title} onPick={(shift) => (shift ? extendTo(i) : toggle(i))} />
                  </span>
                  {/* A grid row holds cells only: the link and the menu
                      button each sit in one (the button stays placed by
                      the row, the cell around it is static). Ctrl or
                      Cmd-click on the title opens the page in a new tab
                      (data-name-link: useSelection lets it through);
                      elsewhere on the row it selects, as in every list. */}
                  <span className="np-cell" role="gridcell">
                    <a href={pageHref(p)} tabIndex={-1} onClick={(e) => { e.preventDefault(); openPage(p) }}
                      aria-current={p.id === pageID ? 'page' : undefined}>
                      <span className="np-title"><span data-name-link="">{p.title}</span></span>
                      <span className="np-snippet">{p.snippet || 'No text'}</span>
                      <span className="np-date">{new Date(p.updated).toLocaleDateString()}</span>
                    </a>
                  </span>
                  <span role="gridcell"><button className="icon-btn np-more" tabIndex={-1} aria-label={`Actions for ${p.title}`} onClick={(e) => pageMenu(e, p)}><Icon name="more" size={18} /></button></span>
                </li>
              ))}
            </ul>
          )}
        </section>
        <section className={`notes-page${pageID ? ' shown' : ''}`} aria-label="Page">
          {pageID ? (
            page ? (
              <PageEditor key={page.id} page={page} me={me} reload={reload} fullWidth={wide}
                onRenamed={(p) => { setPage((cur) => cur && { ...cur, title: p.title, path: p.path }); void loadPages(section) }}
                onMenu={(e) => pageMenu(e, { id: page.id, title: page.title, placed: !!fromSection && fromSection !== page.section.id }, page)}
                back={() => navigate(`/notes/s/${section || page.section.id}`)} />
            ) : pageError ? <NoAccess what="note" error={pageError} /> : <Loading />
          ) : (
            <Empty icon="notebook" text={section && !sectionError ? 'Pick a page, or make a new one' : 'Pick a section'} />
          )}
        </section>
      </div>}

      {panel && <Details key={panel.item.id + panel.section} item={panel.item} section={panel.section} onClose={() => setPanel(null)} onChanged={() => void loadBooks()} />}
      {menu && <RowMenu at={menu.at} actions={menu.actions} close={() => setMenu(null)} />}
      <NameDialog open={dialog?.kind === 'notebook'} title="New notebook" action="Create" initial="" onClose={() => { setDialog(null); setBookKind('notebook') }}
        lead={
          <div className="segmented" role="tablist" aria-label="Kind">
            {(['notebook', 'diary'] as const).map((k) => (
              <button key={k} type="button" role="tab" aria-selected={bookKind === k} onClick={() => setBookKind(k)}>{k === 'notebook' ? 'Notebook' : 'Diary'}</button>
            ))}
          </div>
        }
        onSave={async (name) => {
          const nb = await napi.createNotebook(name, bookKind)
          await loadBooks()
          navigate(`/notes/s/${nb.sections[0].id}`)
        }} />
      <NameDialog open={dialog?.kind === 'rename-notebook'} title="Rename notebook" action="Rename" initial={dialog?.kind === 'rename-notebook' ? dialog.nb.name : ''} onClose={() => setDialog(null)}
        onSave={async (name) => { if (dialog?.kind === 'rename-notebook') { await napi.updateNotebook(dialog.nb.id, { name }); await loadBooks() } }} />
      <NameDialog open={dialog?.kind === 'section'} title="New section" action="Create" initial="" onClose={() => setDialog(null)}
        onSave={async (name) => {
          if (dialog?.kind !== 'section') return
          const s = await napi.createSection(dialog.nb.id, name)
          await loadBooks()
          navigate(`/notes/s/${s.id}`)
        }} />
      <NameDialog open={dialog?.kind === 'rename-section'} title="Rename section" action="Rename" initial={dialog?.kind === 'rename-section' ? dialog.name : ''} onClose={() => setDialog(null)}
        onSave={async (name) => { if (dialog?.kind === 'rename-section') { await napi.updateSection(dialog.id, { name }); await loadBooks() } }} />
      <Dialog open={dialog?.kind === 'color'} title="Colour" onClose={() => setDialog(null)}>
        {dialog?.kind === 'color' && (
          <div className="note-colors" role="radiogroup" aria-label="Colour">
            {palette.map((c) => (
              <button key={c || 'none'} type="button" role="radio" aria-checked={dialog.color === c} aria-label={c || 'No colour'} className="note-color"
                style={{ background: c || 'var(--surface-3)' }} onClick={async () => {
                  try {
                    await (dialog.what === 'notebook' ? napi.updateNotebook(dialog.id, { color: c }) : napi.updateSection(dialog.id, { color: c }))
                    setDialog(null)
                    void loadBooks()
                  } catch (e) {
                    toast(e instanceof ApiError ? e.message : 'Could not change it')
                  }
                }} />
            ))}
          </div>
        )}
      </Dialog>
      <SectionPicker open={dialog?.kind === 'pick'} books={books ?? []} title={dialog?.kind === 'pick' ? dialog.title : ''} action={dialog?.kind === 'pick' ? dialog.action : ''}
        onPick={async (id) => { if (dialog?.kind === 'pick') await dialog.run(id) }} onClose={() => setDialog(null)} />
      {dialog?.kind === 'import' && <Suspense fallback={null}><ImportDialog open onClose={() => setDialog(null)} onDone={() => void loadBooks()} /></Suspense>}
    </AppFrame>
  )
}

// SectionPicker lists every section one may add pages to.
function SectionPicker({ open, books, title, action, onPick, onClose }: { open: boolean; books: Notebook[]; title: string; action: string; onPick: (id: number) => Promise<void>; onClose: () => void }) {
  const [sel, setSel] = useState(0)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => { if (open) { setSel(0); setError(null) } }, [open])
  return (
    <Dialog open={open} title={title} onClose={onClose}>
      <div className="note-picker" role="listbox" aria-label="Sections">
        {books.filter((b) => b.canEdit).map((b) => (
          <div key={b.id}>
            <div className="note-picker-book"><Icon name="notebook" size={18} /> {b.name}</div>
            {b.sections.map((s) => (
              <button key={s.id} type="button" role="option" aria-selected={sel === s.id} className={sel === s.id ? 'on' : ''} onClick={() => setSel(s.id)}>{s.name}</button>
            ))}
          </div>
        ))}
      </div>
      <ErrorText error={error} />
      <div className="actions">
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="primary" disabled={!sel} onClick={async () => {
          try {
            await onPick(sel)
            onClose()
          } catch (e) {
            setError(e)
          }
        }}>{action}</Button>
      </div>
    </Dialog>
  )
}
