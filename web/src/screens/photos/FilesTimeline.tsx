// Files' Timeline view (Maintainer, 2026-12-04): the pictures and videos of
// the open folder and its subfolders, or of all of Files at the top, by
// the date they were taken, with the scrubber, blurred previews and the
// full-screen viewer (videos play there). It is Photos' timeline
// (timeline/, viewer/), narrowed to a folder; Photos as an app of its own
// is gone and its addresses open this view.
//
// A small bar above it: the view (All, Archived, Hidden: archived and
// hidden photos are the person's own marks, the files untouched; Hidden
// asks to confirm it is you first, as Passwords does), the external and
// network mounts in the folder (left out until included), a quiet note
// naming a mount that did not answer, and Select: the timeline keeps its
// own selection (Files' head's Select picks rows of the list, not
// photos), so without it a phone could start selecting only by a hold.
//
// With an Immich connected, the timeline of all of Files has a switch,
// "Hearth | Immich", kept on the device: Immich's side
// (screens/immich/ImmichPhotos.tsx) is a chunk of its own, fetched when it
// is chosen, and draws with this side's timeline and viewer.
//
// Loaded only when the view is chosen, with its own styles.
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ApiError } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import { on } from '../../lib/events'
import { navigate, useSearch } from '../../lib/router'
import { Button, Empty, ErrorText, IconButton, Loading, ask, toast } from '../../ui/ui'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { rangeSource, SelectionBar, useSelection, type BarAction } from '../../ui/selection'
import { download, urls } from '../files/fapi'
import { lazyScreen } from '../../shell/modules'
import { F, Library, photosApi, type View } from './api'
import { Timeline } from './timeline/Timeline'
import { OwnViewer } from './viewer/OwnViewer'
import './photos.css'

// The bar's views.
type Mode = '' | 'archive' | 'hidden'
const MODES: { id: Mode; label: string }[] = [{ id: '', label: 'All' }, { id: 'archive', label: 'Archived' }, { id: 'hidden', label: 'Hidden' }]
type Mark = 'archive' | 'unarchive' | 'hide' | 'unhide'

const ImmichPhotos = lazyScreen(() => import('../immich/ImmichPhotos'))
// Which side was used last on this device.
const SIDE = 'photos.immich'

export default function FilesTimeline({ dir }: { dir: string }) {
  const [immich, setImmich] = useState(() => { try { return localStorage.getItem(SIDE) === '1' } catch { return false } })
  if (dir !== '/' || !currentBoot()?.immich) return <OwnTimeline dir={dir} />
  const pick = (on: boolean) => {
    try { localStorage.setItem(SIDE, on ? '1' : '0') } catch { /* private window */ }
    navigate(`${location.pathname}?view=timeline`, true)
    setImmich(on)
  }
  const sides = (
    <div className="segmented ft-sides" role="tablist" aria-label="Photos from">
      {['Hearth', 'Immich'].map((name, i) => <button key={name} type="button" role="tab" aria-selected={immich === !!i} onClick={() => pick(!!i)}>{name}</button>)}
    </div>
  )
  return immich ? <ImmichPhotos sides={sides} /> : <OwnTimeline dir={dir} sides={sides} />
}

function OwnTimeline({ dir, sides }: { dir: string; sides?: ReactNode }) {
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
  const reload = useCallback((fresh = false) => {
    const view: View = mode
    photosApi.spine(view, dir, true).then((sp) => {
      setError(null)
      setLib((old) => (!fresh && old && old.folder === dir && old.view === view && old.spine.version === sp.version ? old : new Library(view, sp, dir, sp.first)))
    }, (e) => {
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
  // Changes made elsewhere (an upload read, another tab): the spine
  // again, at most every two seconds while they keep coming.
  useEffect(() => {
    let t: number | undefined
    let lastRun = 0
    const off = on('photos', () => {
      clearTimeout(t)
      const wait = Math.max(0, 2000 - (Date.now() - lastRun))
      t = window.setTimeout(() => { lastRun = Date.now(); reload() }, wait)
    })
    return () => { off(); clearTimeout(t) }
  }, [reload])

  const here = () => `${location.pathname}`
  const source = useMemo(() => rangeSource(lib?.count ?? 0), [lib])
  const sel = useSelection({
    source, version: lib, reset: lib,
    open: (i) => navigate(`${here()}?photo=${i}`),
    step: (i, key) => stepTo.current?.(i, key) ?? i,
    reveal: (i) => scrollTo.current?.(i),
  })
  const ids = () => lib ? lib.idsOf(sel.selected()) : Promise.resolve([])
  const act = async (action: 'favourite' | 'unfavourite' | 'delete', note: string) => {
    const list = await ids()
    if (action === 'delete' && !(await ask(`Move ${list.length === 1 ? 'this' : list.length + ' items'} to the trash?`, 'Delete'))) return
    try {
      const r = await photosApi.act(list, action)
      toast(note.replace('{n}', String(r.done)))
      sel.clear()
      reload(true)
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    }
  }
  // mark archives or hides the selected photos (or undoes it); Undo in
  // the toast puts them back.
  const mark = async (action: Mark, undo: Mark, note: string) => {
    const list = await ids()
    try {
      const r = await photosApi.act(list, action)
      toast(note.replace('{n}', String(r.done)), { label: 'Undo', run: () => void photosApi.act(list, undo).then(() => reload(true), () => toast('That did not work')) })
      sel.clear()
      reload(true)
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    }
  }
  const details = async () => Promise.all((await ids()).slice(0, 200).map((id) => photosApi.details(id)))
  const downloadSelected = async () => {
    const ds = await details()
    if (ds.length === 1) download(urls.content(ds[0].path, true))
    else download(urls.zip(ds.map((d) => d.path), 'Photos'))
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

  const index = open !== null ? Number(open) : -1
  const viewer = lib && index >= 0 && index < lib.count && (
    <OwnViewer lib={lib} index={index} onIndex={(i) => navigate(`${here()}?photo=${i}`, true)}
      onClose={() => { scrollTo.current?.(index); history.length > 1 ? history.back() : navigate(here()) }} onChanged={() => reload(true)} />
  )
  let content
  if (!lib) content = error ? <div className="ph-page-body"><ErrorText error={error} /></div> : <Loading />
  else if (lib.count === 0) content = <Empty icon={mode === 'hidden' ? 'hidden' : mode === 'archive' ? 'archive' : 'photos'}
    text={mode === 'hidden' ? 'Nothing hidden' : mode === 'archive' ? 'Nothing archived' : 'No photos or videos'} />
  else content = <Timeline lib={lib} sel={sel} scrollToRef={scrollTo} stepRef={stepTo} onOpen={(i) => navigate(`${here()}?photo=${i}`)} />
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
    ...MODES.map((m) => ({ label: m.label, checked: mode === m.id, run: () => { setLib(null); setMode(m.id) } })),
    ...(mounts.length ? ['sep' as const, ...mounts.map((m) => ({ label: m.name, icon: 'monitor' as const, checked: m.shown, run: () => void include(m.point, !m.shown) }))] : []),
    ...(dir === '/' && !currentBoot()?.immich ? ['sep' as const, { label: 'Connect Immich', icon: 'link' as const, run: () => navigate('/settings/immich') }] : []),
  ]
  return (
    <div className={`ph-page ft-page${sel.selecting ? ' selecting' : ''}`} data-folder={dir}>
      <div className="ft-bar">
        {sides}
        <Button kind="ghost" icon="chevronDown" className="ft-mode" aria-haspopup="menu"
          onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setMenu({ x: r.left, y: r.bottom + 4 }) }}>
          {MODES.find((m) => m.id === mode)!.label}
        </Button>
        {offline.length > 0 && <span className="ft-note muted" role="status">{offline.map((m) => m.name).join(', ')} offline</span>}
        {lib && lib.count > 0 && <IconButton icon="select" label="Select" className="icon-btn ft-select" onClick={sel.enter} />}
      </div>
      {menu && <RowMenu at={menu} close={() => setMenu(null)} actions={menuActions} />}
      <SelectionBar sel={sel} actions={actions} label="Selection" />
      {content}
      {viewer}
    </div>
  )
}
