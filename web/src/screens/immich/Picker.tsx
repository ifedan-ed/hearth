// The Immich picker: a person's own Immich library offered where Hearth
// takes a picture (Talk's +, Mail's attachments, a Notes page, a Spaces
// picture block). Three tabs, each read live from Immich through Hearth:
// Photos (the timeline, month by month, a month's photos fetched only as
// it nears the screen), Albums, and Search (Immich's search by meaning).
// The chosen photos' originals are fetched as files and handed to the
// target's own upload, so they land as if picked from the device.
import { useEffect, useMemo, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { Icon } from '../../ui/icons'
import { Button, Dialog, ErrorText, Field, Loading } from '../../ui/ui'
import { thumbHashURL } from '../photos/timeline/thumbhash'
import { immichApi, original, thumbURL, type Album, type Items, type Month } from './api'
import './immich.css'

type Tab = 'photos' | 'albums' | 'search'
type Pick = { id: string; hash: string }

// FLAG_VIDEO marks a video in a month's flags (internal/immichlive).
const FLAG_VIDEO = 2

export function ImmichPicker({ title = 'From Immich', action = 'Add', multiple = true, onClose, onPick }: {
  title?: string; action?: string; multiple?: boolean; onClose: () => void; onPick: (files: File[]) => void
}) {
  const [tab, setTab] = useState<Tab>('photos')
  const [album, setAlbum] = useState<Album | null>(null)
  const [chosen, setChosen] = useState<Pick[]>([])
  const [fetching, setFetching] = useState<{ done: number; total: number } | null>(null)
  const [error, setError] = useState<unknown>(null)

  const toggle = (p: Pick) => {
    if (!multiple) return void take([p])
    setChosen((c) => (c.some((x) => x.id === p.id) ? c.filter((x) => x.id !== p.id) : [...c, p]))
  }
  const take = async (list: Pick[]) => {
    setFetching({ done: 0, total: list.length })
    setError(null)
    const out: File[] = []
    try {
      for (const p of list) {
        out.push(await original(p.id))
        setFetching({ done: out.length, total: list.length })
      }
      onPick(out)
    } catch (e) {
      setError(e)
      setFetching(null)
    }
  }
  const on = useMemo(() => new Set(chosen.map((c) => c.id)), [chosen])
  const grid = { on, toggle }

  return (
    <Dialog open wide title={title} onClose={onClose}>
      <div className="im-tabs" role="tablist">
        {(['photos', 'albums', 'search'] as const).map((t) => (
          <button key={t} type="button" role="tab" aria-selected={tab === t} className={tab === t ? 'on' : ''}
            onClick={() => { setTab(t); setAlbum(null) }}>{t === 'photos' ? 'Photos' : t === 'albums' ? 'Albums' : 'Search'}</button>
        ))}
      </div>
      <div className="im-body">
        {tab === 'photos' && <Months {...grid} />}
        {tab === 'albums' && (album
          ? <><button type="button" className="im-back" onClick={() => setAlbum(null)}><Icon name="back" size={18} />{album.name}</button><Months album={album.id} {...grid} /></>
          : <Albums onOpen={setAlbum} />)}
        {tab === 'search' && <Search {...grid} />}
      </div>
      <ErrorText error={error} />
      <div className="actions">
        {fetching && <span className="muted im-progress" role="status">{fetching.done} of {fetching.total}</span>}
        <Button kind="ghost" type="button" onClick={onClose}>Cancel</Button>
        {multiple && <Button kind="primary" type="button" disabled={!chosen.length} busy={!!fetching} onClick={() => void take(chosen)}>
          {chosen.length ? `${action} ${chosen.length}` : action}</Button>}
      </div>
    </Dialog>
  )
}

type GridProps = { on: Set<string>; toggle: (p: Pick) => void }

// Months lists the timeline (or an album) month by month; a month's
// photos are fetched when it comes within a screen of view.
function Months({ album = '', on, toggle }: GridProps & { album?: string }) {
  const [months, setMonths] = useState<Month[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    let live = true
    setMonths(null)
    immichApi.months(album).then((r) => live && setMonths(r.months ?? []), (e) => live && setError(e))
    return () => { live = false }
  }, [album])
  if (error) return <ErrorText error={error} />
  if (!months) return <Loading />
  if (!months.length) return <p className="muted im-empty">No photos</p>
  return <>{months.map((m) => <MonthGrid key={m.bucket} month={m} album={album} on={on} toggle={toggle} />)}</>
}

function MonthGrid({ month, album, on, toggle }: GridProps & { month: Month; album: string }) {
  const ref = useRef<HTMLElement>(null)
  const [items, setItems] = useState<Items | null>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    let live = true
    const io = new IntersectionObserver((es) => {
      if (!es.some((e) => e.isIntersecting)) return
      io.disconnect()
      immichApi.month(month.bucket, album).then((r) => live && setItems(r), () => {})
    }, { rootMargin: '100% 0px' })
    io.observe(el)
    return () => { live = false; io.disconnect() }
  }, [month.bucket, album])
  const label = new Date(month.bucket + 'T00:00:00Z').toLocaleDateString(undefined, { month: 'long', year: 'numeric', timeZone: 'UTC' })
  return (
    <section ref={ref} className="im-month" aria-label={label}>
      <h3>{label}</h3>
      <Tiles items={items} count={month.count} on={on} toggle={toggle} />
    </section>
  )
}

// Tiles draws photos as square tiles: the ThumbHash first, the thumbnail
// over it; placeholders hold the month's place until it is fetched.
function Tiles({ items, count, on, toggle }: GridProps & { items: Items | null; count: number }) {
  if (!items) return <div className="im-grid">{Array.from({ length: Math.min(count, 60) }, (_, i) => <span key={i} className="im-tile im-wait" />)}</div>
  return (
    <div className="im-grid" role="listbox" aria-multiselectable>
      {items.ids.map((id, i) => {
        const hash = items.hashes[i]
        const sel = on.has(id)
        return (
          <button key={id} type="button" role="option" aria-selected={sel} className={`im-tile${sel ? ' on' : ''}`}
            style={hash ? { backgroundImage: `url(${thumbHashURL(hash)})` } : undefined} onClick={() => toggle({ id, hash })}>
            <img src={thumbURL(id, hash)} alt="" loading="lazy" onLoad={(e) => e.currentTarget.classList.add('in')} />
            {(items.flags[i] & FLAG_VIDEO) !== 0 && <span className="im-video"><Icon name="video" size={16} /></span>}
            {sel && <span className="im-check"><Icon name="check" size={16} /></span>}
          </button>
        )
      })}
    </div>
  )
}

function Albums({ onOpen }: { onOpen: (a: Album) => void }) {
  const [albums, setAlbums] = useState<Album[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => { immichApi.albums().then((r) => setAlbums(r.albums ?? []), setError) }, [])
  if (error) return <ErrorText error={error} />
  if (!albums) return <Loading />
  if (!albums.length) return <p className="muted im-empty">No albums</p>
  return (
    <div className="im-albums">
      {albums.map((a) => (
        <button key={a.id} type="button" className="im-album" onClick={() => onOpen(a)}>
          <span className="im-cover">{a.cover && <img src={thumbURL(a.cover, '')} alt="" loading="lazy" />}</span>
          <span className="im-album-name">{a.name}</span>
          <span className="muted">{a.count}</span>
        </button>
      ))}
    </div>
  )
}

function Search({ on, toggle }: GridProps) {
  const [q, setQ] = useState('')
  const [asked, setAsked] = useState('')
  const [items, setItems] = useState<Items | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const run = (text: string) => {
    if (!text.trim()) return
    setAsked(text)
    setBusy(true)
    setError(null)
    immichApi.search(text).then((p) => setItems(p.items), (e) => setError(e instanceof ApiError ? e : new Error('Search failed'))).finally(() => setBusy(false))
  }
  return (
    <>
      <form className="im-search" role="search" onSubmit={(e) => { e.preventDefault(); run(q) }}>
        <Field label="Search" type="search" value={q} onChange={(e) => setQ(e.target.value)} autoFocus />
      </form>
      <ErrorText error={error} />
      {busy ? <Loading /> : items && (items.ids.length
        ? <Tiles items={items} count={items.ids.length} on={on} toggle={toggle} />
        : <p className="muted im-empty">Nothing found for {asked}</p>)}
    </>
  )
}
