// A message's media, drawn: a GIF or sticker from GIPHY, a picture sealed
// into the chat (a sticker from an uploaded pack, a comic), a sticker of a
// pack brought in from Telegram (the server's picture, by reference), an
// xkcd card and a link's preview card (made by the sender's device). Its own
// chunk, loaded by the first message that carries any, so a chat of words
// fetches none of it. Every box is sized from the message before its
// picture comes, so nothing in the chat moves when it arrives.
import { lazy, memo, Suspense, useEffect, useRef, useState, type ReactNode } from 'react'
import { navigate } from '../../../lib/router'
import { Icon, type IconName } from '../../../ui/icons'
import { IconButton, toast } from '../../../ui/ui'
import { call } from '../crypt'
import { useOpenCard } from '../openctx'
import { state, subscribe, type Msg } from '../store'
import { box } from './box'
import { gone } from './gone'
import { inSight } from './insight'
import { EVERYWHERE, HEAD, INLINE, kindOfFile, safeType, typeOf } from './kind'
import type { Card, FileRef, Gif, LinkPreview, Pic, Rich as RichT, StickerRef } from './types'
import './media.css'

// The picker's sticker tiles watch for coming into sight the same way;
// they take the watcher from here, so it stays in this chunk and makes
// none of its own.
export { inSight }
// So do open.tsx and attach.ts what a file is (kind.ts): a chunk of its
// own would add its name to what Talk's screen loads first.
export { EVERYWHERE, HEAD, kindOfFile, typeOf }

// The voice player: a chunk of its own.
const VoicePlayer = lazy(() => import('./Voice'))
// The viewers over the window (open.tsx): fetched when something is opened.
const loadOpen = () => import('./open')
const cannotOpen = () => toast('Not available')

// GIPHY's media hosts: a GIF is drawn only from there, so a member cannot
// make the others' browsers load an address of their choosing (the page's
// policy allows GIPHY alone besides Hearth).
const GIPHY = /^https:\/\/(media\d*|i)\.giphy\.com\//


// Opened pictures, by chat and attachment (a chat kept by another server
// numbers its own, so two chats can have the same number): a blob address
// each, kept while the chat is there (its pictures come back when it is
// opened again) and let go when it is deleted (gone.ts).
const opened = new Map<string, { room: number; url: Promise<string> }>()

let rooms = state.rooms
subscribe(() => {
  if (state.rooms === rooms) return
  const went = gone(rooms, state.rooms)
  rooms = state.rooms
  for (const [id, o] of went.length ? opened : []) {
    if (!went.includes(o.room)) continue
    opened.delete(id)
    void o.url.then((u) => URL.revokeObjectURL(u), () => {})
  }
})

// openSealed opens a sealed attachment of the chat into an address for an
// <img>, <video> or <audio>: of the type it really is, and never of one
// that would open as a page (kind.ts, safeType; an SVG as data:).
export function openSealed(room: number, p: { id: number; key: string; mime: string; name?: string }): Promise<string> {
  const key = `${room}/${p.id}`
  let u = opened.get(key)?.url
  if (!u) {
    u = call('openFile', { room, id: p.id, key: p.key }).then((bytes) => {
      const b = new Blob([bytes as BlobPart], { type: safeType(typeOf(p.name ?? '', p.mime, bytes.subarray(0, HEAD))) })
      return /xml/.test(b.type) ? import('../../../crypt/picture').then((m) => m.pictureURL(b)) : URL.createObjectURL(b)
    })
    u.catch(() => opened.delete(key))
    opened.set(key, { room, url: u })
  }
  return u
}

// saveSealed opens an attachment and hands it to the browser as a download.
export async function saveSealed(room: number, f: { id: number; key: string; name: string }) {
  const bytes = await call('openFile', { room, id: f.id, key: f.key })
  // Typed as bytes: without a type a browser may add an ending of its own.
  const url = URL.createObjectURL(new Blob([bytes as BlobPart], { type: 'application/octet-stream' }))
  const a = document.createElement('a')
  a.href = url
  a.download = f.name || 'Picture'
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 60_000)
}

// sticker: the picture is a sticker, which stands on the chat with no
// bubble (media.css, .talk-sticker). opens: a press shows it large, over
// the chat, with the chat's other pictures beside it.
export function SealedPicture({ room, p, alt, max, sticker, opens }: { room: number; p: Pic; alt: string; max?: [number, number]; sticker?: boolean; opens?: boolean }) {
  const [src, setSrc] = useState<string | null>(null)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    let live = true
    openSealed(room, p).then((u) => live && setSrc(u), () => live && setFailed(true))
    return () => {
      live = false
    }
  }, [room, p])
  const size = box(p.w, p.h, ...(max ?? []))
  const cls = sticker ? 'talk-pic talk-sticker' : 'talk-pic'
  const drawn = failed ? <span className={`${cls} missing`} style={size}>Picture not available</span>
    : src ? <img className={cls} src={src} alt={alt} {...size} onError={() => setFailed(true)} /> : <span className={`${cls} loading`} style={size} aria-label={alt} role="img" />
  if (!opens) return drawn
  return (
    <button type="button" className="talk-pic-open" aria-label={`Open ${alt || 'picture'}`} onClick={() => void loadOpen().then((o) => o.openPicture(room, p), cannotOpen)}>{drawn}</button>
  )
}

// PackSticker is a sticker of a pack brought in from Telegram: the
// server's own WebP of it, by its id (an ordinary image; a browser keeps
// it for good, its bytes never change). An animated one moves only while
// it is in sight and shows its small still otherwise (insight.ts), so a
// long chat of stickers animates no more than fit in the window.
function PackSticker({ s, p }: { s: StickerRef; p: Pic }) {
  const [gone, setGone] = useState(false)
  const [on, setOn] = useState(false)
  const ref = useRef<HTMLImageElement>(null)
  useEffect(() => (s.animated && ref.current ? inSight(ref.current, setOn) : undefined), [s.animated])
  const size = box(p.w, p.h, 160, 160)
  if (gone) return <span className="talk-pic talk-sticker missing" style={size}>Sticker not available</span>
  const at = `/api/v1/talk/sticker-sets/stickers/${s.id}`
  return <img ref={ref} className="talk-sticker" src={s.animated && !on ? `${at}/thumb` : at} alt={p.name || 'Sticker'} {...size} loading="lazy" decoding="async" onError={() => setGone(true)} />
}

function GifView({ g }: { g: Gif }) {
  if (!GIPHY.test(g.webp)) return <span className="talk-unreadable">GIF not available</span>
  return (
    <figure className="talk-gif">
      <img src={g.webp} alt={g.title || (g.kind === 'sticker' ? 'Sticker' : 'GIF')} {...box(g.w, g.h, 240, 200)} loading="lazy" referrerPolicy="no-referrer" />
      <figcaption>via GIPHY</figcaption>
    </figure>
  )
}

// fileIcon is a file's icon by its type.
export function fileIcon(mime: string, name: string): IconName {
  if (mime.startsWith('image/')) return 'image'
  if (mime.startsWith('video/')) return 'film'
  if (mime.startsWith('audio/')) return 'music'
  if (/\.(docx?|odt)$/i.test(name)) return 'doc'
  if (/\.(xlsx?|ods|csv)$/i.test(name)) return 'sheet'
  if (/\.(pptx?|odp)$/i.test(name)) return 'slides'
  if (/\.pdf$/i.test(name)) return 'pdf'
  if (/\.excalidraw\.png$/i.test(name)) return 'sketch'
  return 'file'
}

function size(n: number) {
  return n < 1024 * 1024 ? `${Math.max(1, Math.round(n / 1024))} KB` : `${(n / 1024 / 1024).toFixed(1)} MB`
}

// FileView is a file sent in the chat. What a browser can show opens over
// the chat (open.tsx), sound and video play in the message; the rest is
// saved. A picture sent as a file (an SVG, a BMP) is drawn like any other
// when its sender measured it.
export function FileView({ room, f }: { room: number; f: FileRef }) {
  const [src, setSrc] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState(false)
  const mime = typeOf(f.name, f.mime)
  const kind = kindOfFile(f.name, f.mime)
  const plays = kind === 'video' || kind === 'audio'
  const run = async (what: () => Promise<unknown>) => {
    setBusy(true)
    setFailed(false)
    try {
      await what()
    } catch {
      setFailed(true)
    } finally {
      setBusy(false)
    }
  }
  const save = () => void run(() => saveSealed(room, f))
  const open = () => void run(async () => {
    if (plays) setSrc(await openSealed(room, f))
    else (await loadOpen()).openFile(room, f)
  })
  const download = <IconButton icon="download" label={`Download ${f.name}`} disabled={busy} onClick={save} />
  if (kind === 'image' && INLINE.test(mime) && f.w && f.h) return <SealedPicture room={room} p={{ ...f, mime, w: f.w, h: f.h }} alt={f.name} opens />
  if (plays && src) {
    return (
      <span className="talk-playing">
        {kind === 'video' ? <video className="talk-video" src={src} controls playsInline aria-label={f.name} {...box(f.w || 320, f.h || 180, 320, 240)} />
          : <audio className="talk-sound" src={src} controls autoPlay aria-label={f.name} />}
        {download}
      </span>
    )
  }
  const row = (
    <button type="button" className={kind ? 'talk-file talk-file-main' : 'talk-file'} onClick={kind ? open : save} disabled={busy} aria-label={`${plays ? 'Play' : kind ? 'Open' : 'Save'} ${f.name}`}>
      <Icon name={plays ? 'play' : fileIcon(mime, f.name)} size={28} />
      <span className="talk-file-text"><span className="talk-file-name">{f.name}</span><span className="talk-file-sub">{failed ? 'Not available' : size(f.size)}</span></span>
      {!kind && <Icon name="download" size={20} />}
    </button>
  )
  return kind ? <span className="talk-file-row">{row}{download}</span> : row
}

const cardIcons: Record<Card['kind'], IconName> = {
  file: 'file', document: 'doc', sketch: 'sketch', note: 'notes', task: 'checkSquare', event: 'calendar', deck: 'deck', talk: 'chat', link: 'link',
}

// CardView is a link to something in Hearth; a press opens it over the
// chat (openctx.ts: a file in its editor or viewer, a whiteboard in the
// sketch editor) or, outside a chat, at its address.
export function CardView({ c }: { c: Card }) {
  const openCard = useOpenCard()
  const icon = c.kind === 'file' || c.kind === 'document' ? fileIcon(c.mime ?? '', c.title) : cardIcons[c.kind]
  const open = () => {
    if (openCard) openCard(c)
    else if (/^\/(?!\/)/.test(c.url)) navigate(c.url)
  }
  return (
    <button type="button" className="talk-card" onClick={open}>
      <Icon name={icon} size={28} />
      <span className="talk-file-text"><span className="talk-file-name">{c.title}</span>{c.sub && <span className="talk-file-sub">{c.sub}</span>}</span>
      <Icon name="chevron" size={18} />
    </button>
  )
}

// LinkCardView is a link's preview under the words: the site, the title,
// the description and the page's picture, as the sender's device read
// them (sealed with the message in an Encrypted chat). Nothing is fetched
// from the page; the picture is the room's sealed attachment. Only a
// preview of an https link is drawn (a message names whatever its writer
// put there).
function LinkCardView({ room, v }: { room: number; v: LinkPreview }) {
  if (typeof v.url !== 'string' || !v.url.startsWith('https://')) return null
  return (
    <a className="talk-linkcard" href={v.url} target="_blank" rel="noopener noreferrer">
      {v.site && <span className="talk-linkcard-site">{v.site}</span>}
      {v.title && <span className="talk-linkcard-title">{v.title}</span>}
      {v.text && <span className="talk-linkcard-text">{v.text}</span>}
      {v.pic && v.pic.id > 0 && <SealedPicture room={room} p={{ ...v.pic, w: v.pic.w ?? 400, h: v.pic.h ?? 220 }} alt="" max={[360, 200]} />}
    </a>
  )
}

// Grid draws pictures sent one after another together. Each has its own
// actions, over itself: on the way to them the mouse crosses no other.
// onPress is told which was pressed or took the focus (the row's hold and
// swipe are for that one); active: the one whose actions a touch opened.
export type GridProps = { pics: Msg[]; active: number; onPress: (m: Msg) => void; actions: (m: Msg) => ReactNode }

export function Grid({ room, pics, active, ...on }: GridProps & { room: number }) {
  return (
    <span className={`talk-grid n${Math.min(pics.length, 4)}`}>
      {pics.map((m) => <GridPicture key={m.client || m.seq} room={room} m={m} active={active === m.seq} {...on} />)}
    </span>
  )
}

function GridPicture({ room, m, active, onPress, actions }: {
  room: number; m: Msg; active: boolean; onPress: (m: Msg) => void; actions: (m: Msg) => ReactNode
}) {
  const [hot, setHot] = useState(false)
  return (
    <span className="talk-grid-cell" data-seq={m.seq} onPointerDownCapture={() => onPress(m)}
      onPointerOver={(e) => e.pointerType === 'mouse' && setHot(true)} onPointerLeave={() => setHot(false)}
      onFocus={() => (setHot(true), onPress(m))} onBlur={(e) => !e.currentTarget.contains(e.relatedTarget) && setHot(false)}>
      <Rich room={room} rich={m.rich!} />
      {(hot || active) && actions(m)}
    </span>
  )
}

const Rich = memo(function Rich({ room, rich }: { room: number; rich: RichT }) {
  if (rich.fwdBy) return <span className="talk-fwd">Forwarded from {rich.fwdBy}</span>
  if (rich.preview) return <LinkCardView room={room} v={rich.preview} />
  if (rich.gif) return <GifView g={rich.gif} />
  if (rich.voice) return <Suspense fallback={<span className="talk-voice loading" />}><VoicePlayer room={room} v={rich.voice} /></Suspense>
  if (rich.file) return <FileView room={room} f={rich.file} />
  if (rich.card) return <CardView c={rich.card} />
  const p = rich.pic
  if (!p) return null
  if (rich.xkcd) {
    const x = rich.xkcd
    const link = `https://xkcd.com/${x.num}/`
    return (
      <figure className="talk-xkcd">
        <a className="talk-xkcd-title" href={link} target="_blank" rel="noopener noreferrer">{`xkcd ${x.num}: ${x.title}`}</a>
        <SealedPicture room={room} p={p} alt={x.title} max={[400, 520]} />
        {x.alt && <figcaption>{x.alt}</figcaption>}
        <a className="talk-xkcd-credit" href="https://xkcd.com/license.html" target="_blank" rel="noopener noreferrer">xkcd by Randall Munroe, CC BY-NC 2.5</a>
      </figure>
    )
  }
  if (typeof rich.sticker === 'object') return <PackSticker s={rich.sticker} p={p} />
  return <SealedPicture room={room} p={p} alt={p.name} max={rich.sticker ? [160, 160] : undefined} sticker={rich.sticker} opens={!rich.sticker} />
})
export default Rich
