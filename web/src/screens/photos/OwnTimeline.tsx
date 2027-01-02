// Hearth's own timeline: the pictures and videos of a folder and its
// subfolders, or of all of Files ("/"), by the date they were taken, with
// the scrubber, blurred previews and the full-screen viewer (videos play
// there). Photos draws it over everything (Photos.tsx), and a folder in
// Files as its Timeline view (files/Browser.tsx).
//
// A small bar above it: what the screen around it puts there (Photos: the
// two sides, Upload), the view (All, Archived, Hidden: archived and
// hidden photos are the person's own marks, the files untouched; Hidden
// asks to confirm it is you first, as Passwords does), the external and
// network mounts in the folder (left out until included), a quiet note
// naming a mount that did not answer, and Select: the timeline keeps its
// own selection, so without it a phone could start selecting only by a
// hold.
//
// Loaded only when it is shown, with its own styles.
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ApiError } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import { on, onCatchUp } from '../../lib/events'
import { goBack, navigate, useSearch } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Button, Empty, IconButton, Loading, ask, toast } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { rangeSource, SelectionBar, useSelection, type BarAction } from '../../ui/selection'
import { downloadItems } from '../files/fapi'
import { F, Library, photosApi, WINDOW, type View } from './api'
import { Timeline } from './timeline/Timeline'
import { OwnViewer } from './viewer/OwnViewer'
import './photos.css'

// The bar's views.
type Mode = '' | 'archive' | 'hidden'
const MODES: { id: Mode; label: string }[] = [{ id: '', label: 'All' }, { id: 'archive', label: 'Archived' }, { id: 'hidden', label: 'Hidden' }]
type Mark = 'archive' | 'unarchive' | 'hide' | 'unhide'

// lead and tail: the bar's first and last parts, empty: what stands under
// "No photos or videos", from the screen around the timeline.
export default function OwnTimeline({ dir, lead, tail, empty }: { dir: string; lead?: ReactNode; tail?: ReactNode; empty?: ReactNode }) {
  const [mode, setMode] = useState<Mode>('')
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const [lib, setLib] = useState<Library | null>(null)
  const [error, setError] = useState<unknown>(null)
  const search = useSearch()
  const open = new URLSearchParams(search).get('photo')
  const scrollTo = useRef<((i: number) => void) | null>(null)
  const stepTo = useRef<((i: number, key: string) => number) | null>(null)

  // reload fetches the spine; the windows are kept while the version is
  // the same, unless fresh is asked for (an action changed marks the
  // windows carry, such as a favourite, which is not a library change).
  // Only the newest answer counts: a slower one may be of the view before.
  // The photo open in the viewer stays open, at its new place.
  const libNow = useRef(lib)
  libNow.current = lib
  const openNow = useRef(-1)
  openNow.current = open === null ? -1 : Number(open)
  // The copy just saved of the open photo: shown in its place once the
  // library has it.
  const copy = useRef(0)
  const asked = useRef(0)
  const freshen = useRef(false)
  // How many are selected, and that a new library waits for them.
  const picked = useRef(0)
  const held = useRef(false)
  const reload = useCallback((fresh = false) => {
    const view: View = mode
    const n = ++asked.current
    freshen.current ||= fresh
    photosApi.spine(view, dir, true).then(async (sp) => {
      if (n !== asked.current) return
      setError(null)
      const old = libNow.current?.folder === dir && libNow.current.view === view ? libNow.current : null
      if (!freshen.current && old?.spine.version === sp.version) return
      const next = new Library(view, sp, dir, sp.first)
      const at = openNow.current
      const shown = old?.at(at)
      for (const id of old && shown ? [copy.current, shown.id] : []) if (id) await next.find(id, [at + next.count - old!.count, at, at + WINDOW, at - WINDOW])
      if (n !== asked.current) return
      // Selected from meanwhile: as below.
      if (!freshen.current && picked.current) { held.current = true; return }
      freshen.current = false
      setLib(next)
      // (Another may be open by now, or none.)
      const now = old?.at(openNow.current)
      const copied = now && copy.current ? next.indexOf(copy.current) : -1
      if (copied >= 0) copy.current = 0
      const to = copied >= 0 ? copied : now ? next.indexOf(now.id) : -1
      if (to >= 0 && to !== openNow.current) navigate(`${location.pathname}?photo=${to}`, true)
    }, (e) => {
      if (n !== asked.current) return
      // Hidden, not confirmed (the dialog closed): back to All.
      if (view === 'hidden' && e instanceof ApiError && e.code === 'confirm_required') {
        setMode('')
        return
      }
      setError(e)
    })
  }, [dir, mode])
  useEffect(() => {
    setLib(null)
    reload()
  }, [reload])
  // Changes made elsewhere (an upload read, another tab), perhaps while
  // the event stream was down: the spine again, at most every two seconds
  // while they keep coming. Not under a selection, which is of places in
  // this one: once it is let go.
  const again = useRef(() => {})
  useEffect(() => {
    let t: number | undefined
    let lastRun = 0
    const soon = () => {
      clearTimeout(t)
      const wait = Math.max(0, 2000 - (Date.now() - lastRun))
      t = window.setTimeout(() => {
        if (picked.current) { held.current = true; return }
        lastRun = Date.now()
        reload()
      }, wait)
    }
    again.current = soon
    const offs = [on('photos', soon), onCatchUp(soon)]
    return () => { offs.forEach((off) => off()); clearTimeout(t) }
  }, [reload])

  const here = () => `${location.pathname}`
  const source = useMemo(() => rangeSource(lib?.count ?? 0), [lib])
  const sel = useSelection({
    source, version: lib, reset: lib,
    open: (i) => navigate(`${here()}?photo=${i}`),
    step: (i, key) => stepTo.current?.(i, key) ?? i,
    reveal: (i) => scrollTo.current?.(i),
  })
  picked.current = sel.size
  useEffect(() => {
    if (sel.size || !held.current) return
    held.current = false
    reload()
  }, [sel.size, reload])
  // failed says what went wrong; photos that changed under the selection
  // are read again, which ends it.
  const failed = (e: unknown) => {
    toast(e instanceof ApiError ? e.message : 'That did not work')
    if (e instanceof ApiError && e.code === 'stale') reload(true)
  }
  const ids = () => lib ? lib.idsOf(sel.selected()) : Promise.resolve([])
  const act = async (action: 'favourite' | 'unfavourite' | 'delete', note: string) => {
    try {
      const list = await ids()
      if (action === 'delete' && !(await ask(`Move ${list.length === 1 ? 'this' : list.length + ' items'} to the trash?`, 'Delete'))) return
      const r = await photosApi.act(list, action)
      toast(note.replace('{n}', String(r.done)))
      sel.clear()
      reload(true)
    } catch (e) {
      failed(e)
    }
  }
  // mark archives or hides the selected photos (or undoes it); Undo in
  // the toast puts them back.
  const mark = async (action: Mark, undo: Mark, note: string) => {
    try {
      const list = await ids()
      const r = await photosApi.act(list, action)
      toast(note.replace('{n}', String(r.done)), { label: 'Undo', run: () => void photosApi.act(list, undo).then(() => reload(true), () => toast('That did not work')) })
      sel.clear()
      reload(true)
    } catch (e) {
      failed(e)
    }
  }
  const details = async () => Promise.all((await ids()).slice(0, 200).map((id) => photosApi.details(id)))
  const downloadSelected = async () => {
    try {
      downloadItems(await details(), 'Photos')
    } catch (e) {
      failed(e)
    }
  }
  const sendSelected = () => void import('../immich/send').then((m) => m.sendSelected(details, sel.size))

  const allFav = sel.size > 0 && [...sel.keys].every((i) => ((lib?.at(i)?.flags ?? 0) & F.favourite) !== 0)
  const actions: BarAction[] = [
    { label: allFav ? 'Remove from favourites' : 'Add to favourites', icon: allFav ? 'starFilled' : 'star', hidden: mode === 'hidden',
      run: () => act(allFav ? 'unfavourite' : 'favourite', allFav ? 'Removed from favourites' : 'Added to favourites') },
    mode === 'archive'
      ? { label: 'Unarchive', icon: 'unarchive', run: () => mark('unarchive', 'archive', '{n} unarchived') }
      : { label: 'Archive', icon: 'archive', hidden: mode === 'hidden', run: () => mark('archive', 'unarchive', '{n} archived') },
    mode === 'hidden'
      ? { label: 'Unhide', icon: 'eye', run: () => mark('unhide', 'hide', '{n} no longer hidden') }
      : { label: 'Hide', icon: 'hidden', run: () => mark('hide', 'unhide', '{n} hidden') },
    { label: 'Download', icon: 'download', hidden: sel.size > 200, run: downloadSelected },
    { label: 'Send to Immich', icon: 'upload', hidden: !currentBoot()?.immichSend || sel.size > 200, run: sendSelected },
    { label: 'Delete', icon: 'trash', danger: true, run: () => act('delete', '{n} moved to the trash') },
  ]

  // With photos the timeline says so itself, when its first rows are laid out.
  useUsable(lib?.count === 0)

  const index = open !== null ? Number(open) : -1
  const viewer = lib && index >= 0 && index < lib.count && (
    <OwnViewer lib={lib} index={index} onIndex={(i) => { copy.current = 0; navigate(`${here()}?photo=${i}`, true) }}
      onClose={() => { copy.current = 0; scrollTo.current?.(index); goBack(here()) }} onChanged={(id = 0) => { copy.current = id; reload(true) }} />
  )
  let content
  if (!lib) content = error ? <div className="ph-page-body"><NotNow error={error} retry={async () => reload(true)} /></div> : <Loading />
  else if (lib.count === 0) content = <Empty icon={mode === 'hidden' ? 'hidden' : mode === 'archive' ? 'archive' : 'photos'}
    text={mode === 'hidden' ? 'Nothing hidden' : mode === 'archive' ? 'Nothing archived' : 'No photos or videos'}>{!mode && empty}</Empty>
  else content = <Timeline lib={lib} sel={sel} scrollToRef={scrollTo} stepRef={stepTo} onStale={() => again.current()} onOpen={(i) => navigate(`${here()}?photo=${i}`)} />
  // The external and network mounts in this folder: each a check in the
  // menu (shown or left out); the offline ones also in the note.
  const mounts = lib?.spine.mounts ?? []
  const offline = mounts.filter((m) => m.shown && m.offline)
  const include = async (point: string, shown: boolean) => {
    try {
      await photosApi.mount(point, shown)
      reload(true)
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    }
  }
  const menuActions: MenuAction[] = [
    ...MODES.map((m) => ({ label: m.label, checked: mode === m.id, run: () => { if (m.id !== mode) { setLib(null); setMode(m.id) } } })),
    ...(mounts.length ? ['sep' as const, ...mounts.map((m) => ({ label: m.name, icon: 'monitor' as const, checked: m.shown, run: () => void include(m.point, !m.shown) }))] : []),
    ...(dir === '/' && !currentBoot()?.immich ? ['sep' as const, { label: 'Connect Immich', icon: 'link' as const, run: () => navigate('/settings/immich') }] : []),
  ]
  return (
    <div className={`ph-page ft-page${sel.selecting ? ' selecting' : ''}`} data-folder={dir}>
      <div className="ft-bar">
        {lead}
        <Button kind="ghost" icon="chevronDown" className="ft-mode" aria-haspopup="menu"
          onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setMenu({ x: r.left, y: r.bottom + 4 }) }}>
          {MODES.find((m) => m.id === mode)!.label}
        </Button>
        {offline.length > 0 && <span className="ft-note muted" role="status">{offline.map((m) => m.name).join(', ')} offline</span>}
        <span className="ft-end">
          {lib && lib.count > 0 && <IconButton icon="select" label="Select" onClick={sel.enter} />}
          {tail}
        </span>
      </div>
      {menu && <RowMenu at={menu} close={() => setMenu(null)} actions={menuActions} />}
      <SelectionBar sel={sel} actions={actions} label="Selection" />
      {content}
      {viewer}
    </div>
  )
}
