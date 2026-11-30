// Photos (/photos, docs/photos.md 4): the timeline and its views
// (favourites, videos, archive, hidden), the trash and the settings, in
// Hearth's frame. The timeline's first data comes with the page
// (Boot.photos), so it draws with no request.
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ApiError, type Boot } from '../../api/client'
import { on } from '../../lib/events'
import { navigate, usePath, useSearch } from '../../lib/router'
import type { ScreenProps } from '../../shell/modules'
import { AppFrame, AppNavigation, NavItem, NavSettings, NavToggle } from '../../ui/layout'
import { Button, Empty, ErrorText, IconButton, Loading, ask, toast } from '../../ui/ui'
import { rangeSource, SelectionBar, useBarAtFoot, useSelection, type BarAction } from '../../ui/selection'
import { uploadFile } from '../files/upload'
import { download, urls } from '../files/fapi'
import { F, Library, photosApi, type View } from './api'
import { Timeline } from './timeline/Timeline'
import { Viewer } from './viewer/Viewer'
import { Settings } from './settings/Settings'
import { Trash } from './Trash'
import './photos.css'

const views: { id: View; path: string; title: string; icon: 'photos' | 'star' | 'video' | 'archive' | 'hidden' }[] = [
  { id: '', path: '/photos', title: 'Photos', icon: 'photos' },
  { id: 'favourites', path: '/photos/favourites', title: 'Favourites', icon: 'star' },
  { id: 'videos', path: '/photos/videos', title: 'Videos', icon: 'video' },
  { id: 'archive', path: '/photos/archive', title: 'Archive', icon: 'archive' },
  { id: 'hidden', path: '/photos/hidden', title: 'Hidden', icon: 'hidden' },
]

export default function PhotosScreen({ boot }: ScreenProps) {
  const path = usePath()
  const current = views.find((v) => v.path === path)
  const nav = (
    <AppNavigation label="Photos" footer={
      <>
        <NavItem name="Trash" icon="trash" href="/photos/trash" active={path === '/photos/trash'} />
        <NavSettings name="Photos settings" href="/photos/settings" active={path === '/photos/settings'} />
      </>
    }>
      {views.map((v) => <NavItem key={v.path} name={v.title} icon={v.icon} href={v.path} active={path === v.path} />)}
    </AppNavigation>
  )
  let body
  if (current) body = <TimelineView key={current.id} view={current.id} title={current.title} first={current.id === '' ? boot.photos : undefined} />
  else if (path === '/photos/trash') body = <Simple title="Trash"><Trash /></Simple>
  else if (path === '/photos/settings') body = <Simple title="Photos settings"><Settings /></Simple>
  else body = <Simple title="Photos"><Empty icon="photos" text="Not found" /></Simple>
  return <AppFrame navigation={nav} className="ph-frame">{body}</AppFrame>
}

function Simple({ title, children }: { title: string; children: ReactNode }) {
  useEffect(() => { document.title = `${title} - Hearth` }, [title])
  return (
    <div className="ph-page">
      <div className="ph-bar">
        <NavToggle />
        <h1>{title}</h1>
      </div>
      <div className="ph-page-body">{children}</div>
    </div>
  )
}

// TimelineView is one view: its spine, the timeline, the selection
// (ui/selection, over the photos' places in the timeline) and its actions, the viewer (its photo in the address: ?photo=<index>, so
// Back closes it), and uploading into the Photos folder.
function TimelineView({ view, title, first }: { view: View; title: string; first?: Boot['photos'] }) {
  const [lib, setLib] = useState<Library | null>(() => first ? new Library(view, first.spine, first.window) : null)
  const [error, setError] = useState<unknown>(null)
  const [uploading, setUploading] = useState<{ done: number; total: number } | null>(null)
  const search = useSearch()
  const open = new URLSearchParams(search).get('photo')
  const scrollTo = useRef<((i: number) => void) | null>(null)
  const stepTo = useRef<((i: number, key: string) => number) | null>(null)
  const fileInput = useRef<HTMLInputElement>(null)

  useEffect(() => { document.title = `${title} - Hearth` }, [title])

  // reload fetches the spine; the windows are kept while the version is
  // the same, unless fresh is asked for (an action changed marks the
  // windows carry, such as a favourite, which is not a library change).
  const reload = useCallback((fresh = false) => {
    photosApi.spine(view).then((sp) => {
      setLib((old) => (!fresh && old && old.spine.version === sp.version ? old : new Library(view, sp)))
    }, (e) => setError(e))
  }, [view])
  useEffect(() => {
    if (!lib) reload()
  }, [])
  // Changes made elsewhere (an upload indexed, another tab): the spine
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

  // A new spine (a change, or an action just done) starts selection
  // again: the places it was keyed by belong to the old one.
  const source = useMemo(() => rangeSource(lib?.count ?? 0), [lib])
  const sel = useSelection({
    source, version: lib, reset: lib,
    open: (i) => navigate(`${location.pathname}?photo=${i}`),
    step: (i, key) => stepTo.current?.(i, key) ?? i,
    reveal: (i) => scrollTo.current?.(i),
  })
  const foot = useBarAtFoot()
  // The selected photos' ids, fetching the windows of any not here (a
  // range or "all" reaches photos never scrolled to).
  const ids = () => lib ? lib.idsOf(sel.selected()) : Promise.resolve([])
  const act = async (action: Parameters<typeof photosApi.act>[1], note: string) => {
    const list = await ids()
    if (action === 'delete' && !(await ask(`Move ${list.length === 1 ? 'this photo' : list.length + ' photos'} to the trash?`, 'Delete'))) return
    try {
      const r = await photosApi.act(list, action)
      toast(note.replace('{n}', String(r.done)))
      reload(true)
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    }
  }
  const downloadSelected = async () => {
    const list = await ids()
    const ds = await Promise.all(list.slice(0, 200).map((id) => photosApi.details(id)))
    if (ds.length === 1) download(urls.content(ds[0].path, true))
    else download(urls.zip(ds.map((d) => d.path), 'Photos'))
  }

  const upload = async (files: FileList | null) => {
    if (!files || files.length === 0) return
    const list = [...files]
    setUploading({ done: 0, total: list.length })
    let failed = 0
    const ctrl = new AbortController()
    for (let i = 0; i < list.length; i++) {
      try {
        await uploadFile(list[i], '/Photos/' + list[i].name, { overwrite: false, signal: ctrl.signal, onProgress: () => {} })
      } catch {
        failed++
      }
      setUploading({ done: i + 1, total: list.length })
    }
    setUploading(null)
    toast(failed ? `${list.length - failed} uploaded, ${failed} not (already there?)` : `${list.length} uploaded`)
  }

  const allFav = sel.size > 0 && [...sel.keys].every((i) => ((lib?.at(i)?.flags ?? 0) & F.favourite) !== 0)
  const actions: BarAction[] = [
    { label: allFav ? 'Remove from favourites' : 'Add to favourites', icon: allFav ? 'starFilled' : 'star',
      run: () => act(allFav ? 'unfavourite' : 'favourite', allFav ? 'Removed from favourites' : 'Added to favourites') },
    view === 'archive'
      ? { label: 'Unarchive', icon: 'archive', run: () => act('unarchive', '{n} back in the timeline') }
      : { label: 'Archive', icon: 'archive', run: () => act('archive', '{n} archived') },
    view === 'hidden'
      ? { label: 'Unhide', icon: 'eye', run: () => act('unhide', '{n} no longer hidden') }
      : { label: 'Hide', icon: 'hidden', run: () => act('hide', '{n} hidden') },
    { label: 'Download', icon: 'download', hidden: sel.size > 200, run: downloadSelected },
    { label: 'Delete', icon: 'trash', danger: true, run: () => act('delete', '{n} moved to the trash') },
  ]
  // On a computer the selection bar takes the top bar's place; on a phone
  // it floats at the foot and the top bar stays.
  const bar = (
    <div className="ph-bar">
      <NavToggle />
      <h1>{title}</h1>
      <div className="ph-bar-actions">
        {uploading && <span className="ph-uploading" role="status">{uploading.done} of {uploading.total}</span>}
        {view === '' && <Button icon="upload" onClick={() => fileInput.current?.click()} busy={!!uploading}>Upload</Button>}
        {lib && lib.count > 0 && <IconButton icon="select" label="Select" onClick={sel.enter} />}
        <input ref={fileInput} type="file" multiple accept="image/*,video/*,.heic,.heif,.dng,.cr2,.cr3,.nef,.arw,.orf,.rw2,.raf"
          hidden onChange={(e) => { upload(e.target.files); e.target.value = '' }} />
      </div>
    </div>
  )

  const index = open !== null ? Number(open) : -1
  const viewer = lib && index >= 0 && index < lib.count && (
    <Viewer lib={lib} index={index} onIndex={(i) => navigate(`${location.pathname}?photo=${i}`, true)}
      onClose={() => { scrollTo.current?.(index); history.length > 1 ? history.back() : navigate(location.pathname) }} onChanged={() => reload(true)} />
  )
  const content = useMemo(() => {
    if (!lib) return error ? <div className="ph-page-body"><ErrorText error={error} /></div> : <Loading />
    if (lib.count === 0) {
      return (
        <div className="ph-page-body">
          <Empty icon={view === 'hidden' ? 'hidden' : 'photos'} text={emptyText(view)}>
            {view === '' && (
              <div className="actions">
                <Button kind="primary" icon="upload" onClick={() => fileInput.current?.click()}>Upload</Button>
                <Button icon="folderPlus" onClick={() => navigate('/photos/settings')}>Add a folder</Button>
              </div>
            )}
          </Empty>
        </div>
      )
    }
    return <Timeline lib={lib} sel={sel} scrollToRef={scrollTo} stepRef={stepTo}
      onOpen={(i) => navigate(`${location.pathname}?photo=${i}`)} />
  }, [lib, error, sel, view])
  return (
    <div className={`ph-page${sel.selecting ? ' selecting' : ''}`}>
      {(!sel.selecting || foot) && bar}
      <SelectionBar sel={sel} actions={actions} label="Selection" />
      {content}
      {viewer}
    </div>
  )
}

function emptyText(view: View) {
  switch (view) {
    case 'favourites': return 'No favourites yet'
    case 'videos': return 'No videos yet'
    case 'archive': return 'Nothing archived'
    case 'hidden': return 'Nothing hidden'
  }
  return 'No photos yet'
}

