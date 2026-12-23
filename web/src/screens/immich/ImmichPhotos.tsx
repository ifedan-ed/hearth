// The Immich side of Photos (Maintainer, 2026-12-23): the person's own Immich
// in the timeline Photos already has: everything by month with the
// scrubber, favourites, albums (theirs and those shared with them), the
// people Immich knows, and Immich's own search. Read live with their key;
// nothing is kept in Hearth but what they save to Files.
//
// Where one is stands in the address (im: the view, id: the album or
// person, q and by: a search, photo: the open photo), so Back, a reload
// and a copied link work as elsewhere. What the key may not do is not
// shown, and an Immich that is down or refuses the key says so here and
// nowhere else.
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ApiError } from '../../api/client'
import { navigate, useSearch } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { rangeSource, SelectionBar, useSelection, type BarAction } from '../../ui/selection'
import { Button, Empty, ErrorText, IconButton, Loading, toast } from '../../ui/ui'
import { download } from '../files/fapi'
import { dayLabel, monthLabel } from '../photos/api'
import type { Shown } from '../photos/source'
import { Timeline } from '../photos/timeline/Timeline'
import { coverURL, immichApi, type Album, type Status } from './api'
import { askTrash, ImmichViewer } from './ImmichViewer'
import { FLAG, Found, ImmichLibrary, type Pictures } from './library'
import { MOST, useOriginals } from './use'
import { faceURL, originalURL, photosApi, type By, type Person, type Ways } from './viewerApi'
import './photos.css'

type View = '' | 'favourites' | 'albums' | 'people' | 'search'
type Place = { im: View; id: string; q: string; by: By | ''; photo: number }

const VIEWS: { id: View; label: string }[] = [{ id: '', label: 'All' }, { id: 'favourites', label: 'Favourites' }, { id: 'albums', label: 'Albums' }, { id: 'people', label: 'People' }]
const WAYS: { id: By; label: string }[] = [{ id: 'meaning', label: 'Meaning' }, { id: 'name', label: 'File name' }, { id: 'description', label: 'Description' }, { id: 'text', label: 'Text in the picture' }]

function placeOf(search: string): Place {
  const p = new URLSearchParams(search)
  const photo = p.get('photo')
  return { im: (p.get('im') ?? '') as View, id: p.get('id') ?? '', q: p.get('q') ?? '', by: (p.get('by') ?? '') as By | '', photo: photo === null ? -1 : Number(photo) }
}

// The address of a place. The view is kept in it, so a reload is Photos.
function hrefOf(p: Partial<Place>): string {
  const q = new URLSearchParams({ view: 'timeline' })
  for (const k of ['im', 'id', 'q', 'by'] as const) if (p[k]) q.set(k, p[k])
  if (p.photo !== undefined && p.photo >= 0) q.set('photo', String(p.photo))
  return `${location.pathname}?${q}`
}

const nameOf = (it: Shown) => `${it.flags & FLAG.video ? 'Video' : 'Photo'}, ${dayLabel(Math.floor(it.taken / 86400))}`
const said = (e: unknown) => (e instanceof ApiError ? e.message : 'That did not work')

export default function ImmichPhotos({ sides }: { sides: ReactNode }) {
  const search = useSearch()
  const at = useMemo(() => placeOf(search), [search])
  const [can, setCan] = useState<Status | null>(null)
  const [title, setTitle] = useState('')
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  // The grid's own part of the bar: Select, and what is being done.
  const [tools, setTools] = useState<ReactNode>(null)
  const [selecting, setSelecting] = useState(false)
  useEffect(() => { immichApi.status().then(setCan, () => {}) }, [])
  useEffect(() => setTitle(''), [at.im, at.id])

  const go = (p: Partial<Place>) => navigate(hrefOf(p))
  const inside = !!at.id && (at.im === 'albums' || at.im === 'people')
  const narrow = at.im === 'favourites' ? 'favourites=true' : at.im === 'albums' && at.id ? `album=${at.id}` : at.im === 'people' && at.id ? `person=${at.id}` : ''
  const actions: MenuAction[] = VIEWS.map((v) => ({ label: v.label, checked: at.im === v.id, hidden: v.id === 'people' && !can?.people, run: () => go({ im: v.id }) }))
  const grid = { at, can, onTools: setTools, onSelecting: setSelecting }
  return (
    <div className={`ph-page ft-page ip-page${selecting ? ' selecting' : ''}`}>
      <div className="ft-bar">
        {sides}
        {inside || at.im === 'search'
          ? <><IconButton icon="back" label={at.im === 'albums' ? 'Albums' : at.im === 'people' ? 'People' : 'All photos'} onClick={() => go(inside ? { im: at.im } : {})} />
            <h2 className="ip-title">{at.im === 'search' ? 'Search' : title}</h2></>
          : <Button kind="ghost" icon="chevronDown" className="ft-mode" aria-haspopup="menu"
            onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setMenu({ x: r.left, y: r.bottom + 4 }) }}>
            <span className="ip-view">{VIEWS.find((v) => v.id === at.im)?.label ?? 'All'}</span>
          </Button>}
        <span className="ip-tools">
          {at.im !== 'search' && <IconButton icon="search" label="Search Immich" onClick={() => go({ im: 'search' })} />}
          {tools}
        </span>
      </div>
      {menu && <RowMenu at={menu} close={() => setMenu(null)} actions={actions} />}
      {at.im === 'albums' && !at.id ? <Albums onOpen={(a) => go({ im: 'albums', id: a.id })} />
        : at.im === 'people' && !at.id ? <People onOpen={(p) => go({ im: 'people', id: p.id })} />
          : at.im === 'search' ? <Search {...grid} />
            : <Dated key={narrow} narrow={narrow} {...grid} />}
      {inside && <Named key={at.id} at={at} onName={setTitle} />}
    </div>
  )
}

// Named finds the open album's or person's name, whichever way one came to
// it (its list, a reload, a link).
function Named({ at, onName }: { at: Place; onName: (name: string) => void }) {
  useEffect(() => {
    let live = true
    const name = at.im === 'albums'
      ? immichApi.albums().then((r) => r.albums?.find((a) => a.id === at.id)?.name ?? '')
      : photosApi.person(at.id).then((p) => p.name || 'Unnamed')
    name.then((n) => live && onName(n), () => {})
    return () => { live = false }
  }, [at.im, at.id, onName])
  return null
}

/** Trouble says why Immich's photos are not here, and the way on. */
function Trouble({ error, retry }: { error: unknown; retry: () => void }) {
  useUsable()
  const code = error instanceof ApiError ? error.code : ''
  if (code === 'immich_key' || code === 'immich_not_connected') {
    return <Empty icon="photos" text={code === 'immich_key' ? 'Immich refused your API key' : 'Immich is not connected'}>
      <Button onClick={() => navigate('/settings/immich')}>Immich settings</Button>
    </Empty>
  }
  return <Empty icon="photos" text={error instanceof ApiError ? error.message : 'Immich did not answer'}><Button onClick={retry}>Try again</Button></Empty>
}

type GridProps = { at: Place; can: Status | null; onTools: (n: ReactNode) => void; onSelecting: (on: boolean) => void }

// How long a view left alone in another tab or app is taken as current.
const FRESH_MS = 60_000

/** Dated is a view by month: the timeline, the favourites, an album, a person. */
function Dated({ narrow, ...grid }: GridProps & { narrow: string }) {
  const [lib, setLib] = useState<ImmichLibrary | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [stalled, setStalled] = useState(false)
  const read = useRef(0)
  const load = useCallback(() => {
    const mine = ++read.current
    setError(null)
    setStalled(false)
    photosApi.open(narrow).then((o) => {
      if (mine !== read.current) return
      const get = (bucket: string) => photosApi.month(narrow, bucket).then((m) => { setStalled(false); return m }, (e) => { setStalled(true); throw e })
      setLib((old) => {
        const months = o.months ?? []
        // Nothing new: the photos on screen, and what is selected, stay.
        if (old && old.months.length === months.length && old.months.every((m, i) => m.bucket === months[i].bucket && m.count === months[i].count)) return old
        return new ImmichLibrary(months, get, setLib, o.first ?? [], old ?? undefined)
      })
    }, (e) => { if (mine === read.current) setError(e) })
  }, [narrow])
  useEffect(() => {
    load()
    // Immich sends Hearth no word of its changes: the months are asked for
    // again when one comes back to the page after a while.
    let left = 0
    const seen = () => {
      if (document.hidden) left = Date.now()
      else if (left && Date.now() - left > FRESH_MS) load()
    }
    document.addEventListener('visibilitychange', seen)
    return () => { read.current++; document.removeEventListener('visibilitychange', seen) }
  }, [load])
  if (error && !lib) return <Trouble error={error} retry={load} />
  if (!lib) return <Loading />
  return (
    <>
      {stalled && <p className="ip-note" role="status">Immich did not answer <Button kind="ghost" onClick={() => { setStalled(false); setLib(lib.without(new Set())) }}>Try again</Button></p>}
      <Grid lib={lib} setLib={setLib as (l: Pictures) => void} empty={narrow === 'favourites=true' ? 'No favourites' : 'No photos or videos'} head={monthLabel} {...grid} />
    </>
  )
}

/** Grid is the timeline over any of Immich's libraries, with selecting and the viewer. */
function Grid({ lib, setLib, empty, head, at, can, onTools, onSelecting }: GridProps & { lib: Pictures; setLib: (l: Pictures) => void; empty: string; head?: (day: number) => string }) {
  const scrollTo = useRef<((i: number) => void) | null>(null)
  const stepTo = useRef<((i: number, key: string) => number) | null>(null)
  const [, again] = useState(0)
  const use = useOriginals()
  const photo = (i: number, replace = false) => navigate(hrefOf({ ...at, photo: i }), replace)
  const { known } = lib
  const source = useMemo(() => rangeSource(known), [known])
  const sel = useSelection({
    source, version: source, reset: lib,
    open: (i) => photo(i),
    step: (i, key) => stepTo.current?.(i, key) ?? i,
    reveal: (i) => scrollTo.current?.(i),
  })
  const { selecting, enter } = sel
  useEffect(() => onSelecting(selecting), [selecting, onSelecting])
  useEffect(() => {
    onTools(<>
      {use.doing && <span className="ft-note muted" role="status">{use.doing}</span>}
      {known > 0 && <IconButton icon="select" label="Select" onClick={enter} />}
    </>)
  }, [use.doing, known, enter, onTools])
  useEffect(() => () => { onTools(null); onSelecting(false) }, [onTools, onSelecting])
  useUsable(lib.count === 0)

  const favourited = (ids: Set<string>, on: boolean) => {
    lib.setFavourite(ids, on)
    again((n) => n + 1)
  }
  const gone = (ids: Set<string>) => setLib(lib.without(ids))

  // Known of the selection now: a photo not fetched yet is looked at when
  // the action runs.
  const chosen = [...sel.keys].slice(0, MOST + 1).map((i) => lib.at(i))
  const allMine = chosen.every((p) => !p || p.mine)
  const allFav = chosen.length > 0 && chosen.every((p) => p && p.flags & FLAG.favourite)
  const run = async (f: (pics: Awaited<ReturnType<Pictures['picsOf']>>) => Promise<void>) => {
    try {
      await f(await lib.picsOf(sel.selected()))
    } catch (e) {
      toast(said(e))
    }
  }
  const favourite = () => run(async (pics) => {
    const ids = pics.filter((p) => p.mine).map((p) => p.id)
    const done = new Set<string>()
    try {
      // Immich takes one at a time.
      for (const id of ids) {
        await immichApi.favourite(id, !allFav)
        done.add(id)
      }
      toast(allFav ? 'Removed from favourites' : 'Added to favourites')
      sel.clear()
    } finally {
      favourited(done, !allFav)
    }
  })
  const remove = () => run(async (pics) => {
    const ids = pics.filter((p) => p.mine).map((p) => p.id)
    if (!ids.length || !(await askTrash(ids.length))) return
    const done = new Set<string>()
    try {
      for (let i = 0; i < ids.length; i += 500) {
        const some = ids.slice(i, i + 500)
        await immichApi.trash(some)
        some.forEach((id) => done.add(id))
      }
      toast(ids.length === 1 ? "Moved to Immich's trash" : `${ids.length} moved to Immich's trash`)
    } finally {
      if (done.size) gone(done)
    }
  })
  const actions: BarAction[] = [
    { label: allFav ? 'Remove from favourites' : 'Add to favourites', icon: allFav ? 'starFilled' : 'star', hidden: !can?.favourite || !allMine || sel.size > MOST, run: () => void favourite() },
    ...use.actions(sel.size, () => lib.picsOf(sel.selected()).then((v) => { sel.clear(); return v.map((p) => p.id) })),
    { label: 'Download', icon: 'download', hidden: sel.size !== 1, run: () => void run(async ([p]) => download(originalURL(p.id, true))) },
    { label: 'Delete', icon: 'trash', danger: true, hidden: !can?.trash || !allMine, run: () => void remove() },
  ]
  const close = () => {
    scrollTo.current?.(at.photo)
    if (history.length > 1) history.back()
    else navigate(hrefOf({ ...at, photo: -1 }), true)
  }
  return (
    <>
      <SelectionBar sel={sel} actions={actions} label="Selection" />
      {lib.count === 0 ? <Empty icon="photos" text={empty} />
        : <Timeline lib={lib} head={head} name={nameOf} sel={sel} scrollToRef={scrollTo} stepRef={stepTo} onOpen={photo} />}
      {at.photo >= 0 && at.photo < lib.count && <ImmichViewer lib={lib} can={can} index={at.photo} onIndex={(i) => photo(i, true)} onClose={close} onFavourite={favourited} onGone={gone} />}
      {use.dialog}
    </>
  )
}

/** Search is Immich's own, in the way chosen of those it has on. */
function Search(grid: GridProps) {
  const { q, by } = grid.at
  const [ways, setWays] = useState<Ways | null>(null)
  const [text, setText] = useState(q)
  const [lib, setLib] = useState<Pictures | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [tries, setTries] = useState(0)
  const [, setPages] = useState(0)
  useEffect(() => { photosApi.ways().then(setWays, setError) }, [tries])
  useEffect(() => setText(q), [q])
  const offered = WAYS.filter((w) => (w.id === 'meaning' ? ways?.meaning : w.id === 'text' ? ways?.text : true))
  // The way asked for, if this Immich still has it.
  const way = ways ? (offered.find((w) => w.id === by) ?? offered[0]).id : null
  useEffect(() => {
    setLib(null)
    setError(null)
    if (!q || !way) return
    let live = true
    const get = (page: number) => photosApi.search(q, way, page)
    get(1).then((p) => live && setLib(new Found(get, p, () => setPages((n) => n + 1))), (e) => live && setError(e))
    return () => { live = false }
  }, [q, way, tries])
  useUsable()
  const ask = (next: Partial<Place>) => {
    const p: Partial<Place> = { im: 'search', q: text.trim(), by: way ?? '', ...next }
    // The way may be chosen before there are words.
    if (p.q || next.by) navigate(hrefOf(p), !q)
  }
  return (
    <>
      <form className="ip-search" role="search" onSubmit={(e) => { e.preventDefault(); (document.activeElement as HTMLElement | null)?.blur(); ask({}) }}>
        <div className="field ip-words">
          <input type="search" enterKeyHint="search" aria-label="Search Immich" placeholder="Search Immich" value={text} onChange={(e) => setText(e.target.value)} autoFocus={!q} />
        </div>
        {way && <div className="field">
          <select aria-label="Search by" value={way} onChange={(e) => ask({ by: e.target.value as By })}>
            {offered.map((w) => <option key={w.id} value={w.id}>{w.label}</option>)}
          </select>
        </div>}
      </form>
      {error ? <Trouble error={error} retry={() => setTries((n) => n + 1)} />
        : q && !lib ? <Loading />
          : lib && <Grid lib={lib} setLib={setLib} empty={`Nothing found for ${q}`} {...grid} />}
    </>
  )
}

function Albums({ onOpen }: { onOpen: (a: Album) => void }) {
  const [albums, setAlbums] = useState<Album[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const load = useCallback(() => { setError(null); immichApi.albums().then((r) => setAlbums(r.albums ?? []), setError) }, [])
  useEffect(load, [load])
  useUsable(albums !== null)
  if (error) return <Trouble error={error} retry={load} />
  if (!albums) return <Loading />
  if (!albums.length) return <Empty icon="photos" text="No albums" />
  return (
    <ul className="ph-page-body ip-albums" aria-label="Albums">
      {albums.map((a) => (
        <li key={a.id}>
          <button type="button" className="ip-album" onClick={() => onOpen(a)}>
            <span className="ip-cover">{a.cover && <img src={coverURL(a)} alt="" loading="lazy" />}</span>
            <span className="ip-name">{a.name || 'Untitled'}</span>
            <span className="muted">{[a.count === 1 ? '1 item' : `${a.count.toLocaleString()} items`, a.by || (a.shared ? 'Shared' : '')].filter(Boolean).join(' · ')}</span>
          </button>
        </li>
      ))}
    </ul>
  )
}

function People({ onOpen }: { onOpen: (p: Person) => void }) {
  const [people, setPeople] = useState<Person[] | null>(null)
  const [next, setNext] = useState(1)
  const [error, setError] = useState<unknown>(null)
  const load = useCallback((page: number) => {
    setError(null)
    photosApi.people(page).then((r) => {
      setPeople((old) => [...(page > 1 ? old ?? [] : []), ...(r.people ?? [])])
      setNext(r.next)
    }, setError)
  }, [])
  useEffect(() => load(1), [load])
  useUsable(people !== null)
  if (error && !people) return <Trouble error={error} retry={() => load(1)} />
  if (!people) return <Loading />
  if (!people.length) return <Empty icon="people" text="No people" />
  return (
    <div className="ph-page-body">
      <ul className="ip-people" aria-label="People">
        {people.map((p) => (
          <li key={p.id}>
            <button type="button" className="ip-person" onClick={() => onOpen(p)}>
              <span className="ip-face"><img src={faceURL(p)} alt="" loading="lazy" /></span>
              <span className="ip-name">{p.name || 'Unnamed'}</span>
            </button>
          </li>
        ))}
      </ul>
      <ErrorText error={error} />
      {next > 0 && <div className="actions"><Button onClick={() => load(next)}>Show more</Button></div>}
    </div>
  )
}
