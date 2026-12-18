// A message's media, drawn: a GIF or sticker from GIPHY, a picture sealed
// into the chat (a sticker from an uploaded pack, a comic), a sticker of a
// pack brought in from Telegram (the server's picture, by reference), an
// xkcd card and a link's preview card (made by the sender's device). Its own
// chunk, loaded by the first message that carries any, so a chat of words
// fetches none of it. Every box is sized from the message before its
// picture comes, so nothing in the chat moves when it arrives.
import { lazy, memo, Suspense, useEffect, useRef, useState } from 'react'
import { isPDF } from '../../../modules/pdf'
import { navigate } from '../../../lib/router'
import { Icon, type IconName } from '../../../ui/icons'
import { call } from '../crypt'
import { useOpenCard } from '../openctx'
import { box } from './box'
import { inSight } from './insight'
import type { Card, FileRef, Gif, LinkPreview, Pic, Rich as RichT, StickerRef } from './types'
import './media.css'

// The picker's sticker tiles watch for coming into sight the same way;
// they take the watcher from here, so it stays in this chunk and makes
// none of its own.
export { inSight }

// The voice player: a chunk of its own.
const VoicePlayer = lazy(() => import('./Voice'))
const DocumentView = lazy(() => import('../../files/DocumentView'))

// GIPHY's media hosts: a GIF is drawn only from there, so a member cannot
// make the others' browsers load an address of their choosing (the page's
// policy allows GIPHY alone besides Hearth).
const GIPHY = /^https:\/\/(media\d*|i)\.giphy\.com\//


// Opened pictures, by attachment: a blob address each, kept for the
// page's life (a chat's pictures come back when it is opened again).
const opened = new Map<number, Promise<string>>()

// openSealed opens a sealed attachment of the chat into a blob address.
export function openSealed(room: number, p: { id: number; key: string; mime: string }): Promise<string> {
  let u = opened.get(p.id)
  if (!u) {
    u = call('openFile', { room, id: p.id, key: p.key }).then((bytes) => URL.createObjectURL(new Blob([bytes as BlobPart], { type: p.mime })))
    u.catch(() => opened.delete(p.id))
    opened.set(p.id, u)
  }
  return u
}
const openPic = openSealed

// sticker: the picture is a sticker, which stands on the chat with no
// bubble (media.css, .talk-sticker).
export function SealedPicture({ room, p, alt, max, sticker }: { room: number; p: Pic; alt: string; max?: [number, number]; sticker?: boolean }) {
  const [src, setSrc] = useState<string | null>(null)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    let live = true
    openPic(room, p).then((u) => live && setSrc(u), () => live && setFailed(true))
    return () => {
      live = false
    }
  }, [room, p])
  const size = box(p.w, p.h, ...(max ?? []))
  const cls = sticker ? 'talk-pic talk-sticker' : 'talk-pic'
  if (failed) return <span className={`${cls} missing`} style={size}>Picture not available</span>
  return src ? <img className={cls} src={src} alt={alt} {...size} /> : <span className={`${cls} loading`} style={size} aria-label={alt} role="img" />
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

// Sealed PDFs stay on this device. Release their bytes when the reader closes.
export function FileView({ room, f }: { room: number; f: FileRef }) {
  const [src, setSrc] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState(false)
  const video = f.mime.startsWith('video/')
  const pdf = !video && isPDF(f.name, f.mime)
  const [data, setData] = useState<Uint8Array | null>(null)
  const get = async () => {
    setBusy(true)
    try {
      if (pdf) {
        setData(new Uint8Array(await call('openFile', { room, id: f.id, key: f.key })))
        return
      }
      const u = await openSealed(room, f)
      if (video) setSrc(u)
      else {
        const a = document.createElement('a')
        a.href = u
        a.download = f.name
        a.click()
      }
    } catch {
      setFailed(true)
    } finally {
      setBusy(false)
    }
  }
  if (video && src) return <video className="talk-video" src={src} controls playsInline {...box(f.w || 320, f.h || 180, 320, 240)} />
  return (
    <>
    {data && <Suspense fallback={null}><DocumentView data={data} name={f.name} onClose={() => setData(null)} /></Suspense>}
    <button type="button" className="talk-file" onClick={() => void get()} disabled={busy} aria-label={`${video ? 'Play' : pdf ? 'Open' : 'Save'} ${f.name}`}>
      <Icon name={video ? 'play' : fileIcon(f.mime, f.name)} size={28} />
      <span className="talk-file-text"><span className="talk-file-name">{f.name}</span><span className="talk-file-sub">{failed ? 'Not available' : size(f.size)}</span></span>
      {!video && !pdf && <Icon name="download" size={20} />}
    </button>
    </>
  )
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

export default memo(function Rich({ room, rich }: { room: number; rich: RichT }) {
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
  return <SealedPicture room={room} p={p} alt={p.name} max={rich.sticker ? [160, 160] : undefined} sticker={rich.sticker} />
})
