// The composer's GIFs, stickers and xkcd: one picker, its own chunk,
// fetched when its button is first pointed at or pressed (decisions.md,
// "Talk: GIFs, stickers and xkcd").
//
// - GIFs and stickers from GIPHY, searched and loaded by this browser from
//   GIPHY itself, as GIPHY's rules require, with the key the server hands
//   out while the admins have GIFs on; "Powered by GIPHY" below them.
// - Sticker packs: the person's own, brought in from Telegram
//   (Stickers.tsx, its own chunk: sent by reference to the server's
//   picture), and those an admin uploaded (sealed on this device and sent
//   into the chat as a sealed picture).
// - xkcd by number or words, from Hearth's own index; the comic's picture
//   comes through Hearth (from xkcd) and is sealed like a sticker.
//
// A popover over the composer on a computer, a sheet on a phone, as the
// emoji picker (the same look: ui/emoji/picker.css's surface).
import { lazy, Suspense, useEffect, useMemo, useRef, useState } from 'react'
import { api, csrfToken, type Schemas } from '../../../api/client'
import { useBackCloses } from '../../../lib/viewport'
import { ErrorText, Loading } from '../../../ui/ui'
import { call } from '../crypt'
import { send as sendMessage } from '../store'
import type { Gif, Rich } from './types'
import '../../../ui/emoji/picker.css'
import './media.css'

// The packs brought in from Telegram, with their recents and their
// management: a chunk of its own, fetched when the Stickers tab shows.
const PackStickers = lazy(() => import('./Stickers'))

type Media = Schemas['TalkMedia']
type Comic = Schemas['TalkComic']
export type Tab = 'gifs' | 'stickers' | 'xkcd'

// The button opens the tab used last (GIFs or Stickers), kept in this
// browser: someone who sends stickers lands on them.
const LAST = 'hearth-talk-media-tab'
const lastTab = (): Tab => {
  try {
    return localStorage.getItem(LAST) === 'stickers' ? 'stickers' : 'gifs'
  } catch {
    return 'gifs'
  }
}

// The offer is asked for once per page: the admins' switch, the key and
// the packs change rarely, and a reload asks again.
let offer: Promise<Media> | null = null
const media = () => (offer ??= api<Media>('GET', '/talk/media').catch((e) => ((offer = null), Promise.reject(e))))

// One GIPHY result as the API gives it (only the fields used).
type GiphyItem = { id: string; title: string; url: string; images: Record<string, { url?: string; webp?: string; width?: string; height?: string }> }

// giphy searches GIPHY from this browser: GIFs or stickers, trending when
// nothing is typed. Rated G: chats include guests and teams.
async function giphy(key: string, kind: 'gifs' | 'stickers', q: string, signal: AbortSignal): Promise<GiphyItem[]> {
  const p = new URLSearchParams({ api_key: key, limit: '24', rating: 'g', bundle: 'messaging_non_clips' })
  if (q) p.set('q', q)
  const res = await fetch(`https://api.giphy.com/v1/${kind}/${q ? 'search' : 'trending'}?${p}`, { signal, credentials: 'omit', referrerPolicy: 'no-referrer' })
  if (!res.ok) throw new Error(res.status === 429 ? 'GIPHY is busy; try again in a while' : 'GIPHY did not answer')
  return ((await res.json()) as { data: GiphyItem[] }).data
}

// toGif is what a message keeps of a GIPHY result: GIPHY's own addresses,
// unchanged.
function toGif(it: GiphyItem, kind: 'gif' | 'sticker'): Gif | null {
  const f = it.images.fixed_height
  if (!f?.webp) return null
  return { kind, id: it.id, title: it.title, webp: f.webp, w: Number(f.width) || 200, h: Number(f.height) || 200, page: it.url }
}

const phone = () => typeof matchMedia === 'function' && matchMedia('(max-width: 720px)').matches

// sizeOf measures a picture's size in this browser (a layout hint for
// the others, who draw its box before it opens).
async function sizeOf(blob: Blob): Promise<[number, number]> {
  const bm = await createImageBitmap(blob)
  const s: [number, number] = [bm.width, bm.height]
  bm.close()
  return s
}

// sealAndSend seals picture bytes into the room and sends them with what
// the message says of them.
async function sealPicture(room: number, blob: Blob, name: string) {
  const [w, h] = await sizeOf(blob)
  const bytes = new Uint8Array(await blob.arrayBuffer())
  const { id, key } = await call('sealFile', { room, bytes, csrf: csrfToken() })
  return { id, key, mime: blob.type, w, h, name }
}

export default function MediaPicker({ room, far, anchor, tab: first, query, onClose }: {
  room: number; far?: boolean; anchor: DOMRect; tab: Tab; query?: string; onClose: () => void
}) {
  const [m, setM] = useState<Media | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [tab, setTab] = useState<Tab>(() => (first === 'gifs' ? lastTab() : first))
  const choose = (t: Tab) => {
    setTab(t)
    try {
      if (t !== 'xkcd') localStorage.setItem(LAST, t)
    } catch {
      // Storage refused: the button opens GIFs.
    }
  }
  const [q, setQ] = useState(query ?? '')
  const [busy, setBusy] = useState(false)
  const sheet = useMemo(phone, [])
  const ref = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null)
  useBackCloses(true, onClose)
  useEffect(() => {
    media().then(setM, setError)
  }, [])
  useEffect(() => {
    if (sheet || !ref.current) return
    const r = ref.current.getBoundingClientRect()
    setPos({ left: Math.max(8, Math.min(anchor.left, innerWidth - r.width - 8)), top: Math.max(8, anchor.top - r.height - 8) })
  }, [anchor, sheet, m])
  useEffect(() => {
    const k = (e: KeyboardEvent) => e.key === 'Escape' && onClose()
    addEventListener('keydown', k)
    return () => removeEventListener('keydown', k)
  }, [onClose])

  const tabs: Array<[Tab, string]> = [...(m?.gifs ? [['gifs', 'GIFs'] as [Tab, string]] : []), ['stickers', 'Stickers'], ['xkcd', 'xkcd']]
  const shownTab = m && !m.gifs && tab === 'gifs' ? 'stickers' : tab
  const send = async (make: () => Promise<Rich>) => {
    setBusy(true)
    try {
      const rich = await make()
      onClose()
      void sendMessage(room, '', rich)
    } catch (e) {
      setError(e)
      setBusy(false)
    }
  }
  // sticker is a pack's sticker sealed into the chat as a picture.
  const sticker = async (at: string, name: string): Promise<Rich> => {
    const res = await fetch(`/api/v1/talk/${at}`, { credentials: 'same-origin' })
    if (!res.ok) throw new Error('The sticker is not there')
    return { pic: await sealPicture(room, await res.blob(), name), sticker: true }
  }
  const style = sheet ? undefined : pos ? { left: pos.left, top: pos.top } : { visibility: 'hidden' as const }
  return (
    <>
      <div className="menu-scrim emoji-scrim" onClick={onClose} />
      <div ref={ref} className={`emoji-picker talk-media${sheet ? ' sheet' : ''}`} role="dialog" aria-label="GIFs and stickers" data-surface="menu" style={style} aria-busy={busy}>
        <div className="tabs talk-media-tabs" role="tablist" aria-label="Kind">
          {tabs.map(([t, label]) => <button key={t} role="tab" aria-selected={shownTab === t} onClick={() => choose(t)}>{label}</button>)}
        </div>
        <div className="search-field emoji-search">
          <input type="search" aria-label="Search" value={q} onChange={(e) => setQ(e.target.value)} autoFocus={!sheet}
            placeholder={shownTab === 'xkcd' ? 'Number or words' : shownTab === 'gifs' ? 'Search GIPHY' : 'Search stickers'} />
        </div>
        <ErrorText error={error} />
        <div className="emoji-scroll">
          {!m ? <Loading /> : shownTab === 'xkcd' ? <XkcdTab q={q} busy={busy} onPick={(c) => void send(async () => {
            const res = await fetch(`/api/v1/talk/xkcd/${c.num}/picture`, { credentials: 'same-origin' })
            if (!res.ok) throw new Error('The comic is not there')
            return { pic: await sealPicture(room, await res.blob(), c.title), xkcd: { num: c.num, title: c.title, alt: c.alt } }
          })} /> : (
            <>
              {shownTab === 'stickers' && <Suspense fallback={null}><PackStickers q={q} busy={busy} onPick={(rich) => void send(async () => {
                // Another server does not have the pack: its people get the picture.
                if (!far || typeof rich.sticker !== 'object') return rich
                return sticker(`sticker-sets/stickers/${rich.sticker.id}`, rich.pic!.name)
              })} /></Suspense>}
              {shownTab === 'stickers' && m.packs.map((p) => {
                const hits = p.stickers.filter((s) => !q.trim() || s.name.toLowerCase().includes(q.trim().toLowerCase()) || p.name.toLowerCase().includes(q.trim().toLowerCase()))
                return hits.length ? (
                  <section key={p.id} className="talk-media-pack" aria-label={p.name}>
                    <h3>{p.name}</h3>
                    <div className="talk-media-grid stickers">
                      {hits.map((s) => (
                        <button key={s.id} type="button" disabled={busy} aria-label={s.name} title={s.name} onClick={() => void send(() => sticker(`stickers/${s.id}`, s.name))}>
                          <img src={`/api/v1/talk/stickers/${s.id}`} alt="" loading="lazy" />
                        </button>
                      ))}
                    </div>
                  </section>
                ) : null
              })}
              {m.gifs && m.giphyKey && <GiphyTab key={shownTab} giphyKey={m.giphyKey} kind={shownTab === 'gifs' ? 'gifs' : 'stickers'} q={q} busy={busy}
                onPick={(g) => void send(async () => ({ gif: g }))} />}
            </>
          )}
        </div>
        {m?.gifs && shownTab !== 'xkcd' && <p className="talk-media-credit">Powered by GIPHY</p>}
      </div>
    </>
  )
}

// GiphyTab searches GIPHY as the person types (a pause of 300 ms first).
function GiphyTab({ giphyKey, kind, q, busy, onPick }: { giphyKey: string; kind: 'gifs' | 'stickers'; q: string; busy: boolean; onPick: (g: Gif) => void }) {
  const [items, setItems] = useState<GiphyItem[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    const ctl = new AbortController()
    const t = setTimeout(() => {
      giphy(giphyKey, kind, q.trim(), ctl.signal).then((x) => (setItems(x), setError(null)), (e) => !ctl.signal.aborted && setError(e))
    }, q ? 300 : 0)
    return () => {
      clearTimeout(t)
      ctl.abort()
    }
  }, [giphyKey, kind, q])
  if (error) return <ErrorText error={error} />
  if (!items) return <Loading />
  return (
    <div className={`talk-media-grid ${kind}`} role="list" aria-label={kind === 'gifs' ? 'GIFs' : 'GIPHY stickers'}>
      {items.map((it) => {
        const thumb = it.images.fixed_height_small ?? it.images.fixed_height
        const g = toGif(it, kind === 'gifs' ? 'gif' : 'sticker')
        return g && thumb?.webp ? (
          <button key={it.id} type="button" role="listitem" disabled={busy} aria-label={it.title || 'GIF'} title={it.title} onClick={() => onPick(g)}>
            <img src={thumb.webp} alt="" loading="lazy" referrerPolicy="no-referrer" />
          </button>
        ) : null
      })}
    </div>
  )
}

// XkcdTab finds comics in Hearth's index as the person types.
function XkcdTab({ q, busy, onPick }: { q: string; busy: boolean; onPick: (c: Comic) => void }) {
  const [comics, setComics] = useState<Comic[] | null>(null)
  useEffect(() => {
    const t = q.trim()
    if (!t) {
      setComics([])
      return
    }
    let live = true
    const h = setTimeout(() => {
      void api<{ comics: Comic[] }>('GET', `/talk/xkcd?q=${encodeURIComponent(t)}`).then((r) => live && setComics(r.comics), () => live && setComics([]))
    }, 200)
    return () => {
      live = false
      clearTimeout(h)
    }
  }, [q])
  if (comics === null) return <Loading />
  if (!comics.length) return q.trim() ? <p className="emoji-none">No comic found</p> : null
  return (
    <ul className="talk-xkcd-list" aria-label="Comics">
      {comics.map((c) => (
        <li key={c.num}>
          <button type="button" disabled={busy} onClick={() => onPick(c)}>
            <span className="talk-xkcd-num">{c.num}</span>
            <span className="talk-xkcd-name">{c.title}</span>
          </button>
        </li>
      ))}
    </ul>
  )
}
