// A message's media, drawn: a GIF or sticker from GIPHY, a picture sealed
// into the chat (a sticker from a pack, a comic) and an xkcd card. Its own
// chunk, loaded by the first message that carries any, so a chat of words
// fetches none of it. Every box is sized from the message before its
// picture comes, so nothing in the chat moves when it arrives.
import { lazy, memo, Suspense, useEffect, useState } from 'react'
import { navigate } from '../../../lib/router'
import { Icon, type IconName } from '../../../ui/icons'
import { call } from '../crypt'
import { me } from '../store'
import type { Card, FileRef, Gif, Pic, Rich as RichT } from './types'
import './media.css'

// The voice player and a whiteboard's editor: chunks of their own.
const VoicePlayer = lazy(() => import('./Voice'))
const SketchOpen = lazy(() => import('./SketchOpen'))

// GIPHY's media hosts: a GIF is drawn only from there, so a member cannot
// make the others' browsers load an address of their choosing (the page's
// policy allows GIPHY alone besides Hearth).
const GIPHY = /^https:\/\/(media\d*|i)\.giphy\.com\//

// box is a picture's shown size: at most 280 wide and 240 tall.
function box(w: number, h: number, maxW = 280, maxH = 240) {
  const k = Math.min(1, maxW / Math.max(1, w), maxH / Math.max(1, h))
  return { width: Math.round(w * k), height: Math.round(h * k) }
}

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

export function SealedPicture({ room, p, alt, max }: { room: number; p: Pic; alt: string; max?: [number, number] }) {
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
  if (failed) return <span className="talk-pic missing" style={size}>Picture not available</span>
  return src ? <img className="talk-pic" src={src} alt={alt} {...size} /> : <span className="talk-pic loading" style={size} aria-label={alt} role="img" />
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

// FileView is a file sealed into the chat: a video plays inline once
// opened; anything else is a card that saves the file, opened on the
// device.
export function FileView({ room, f }: { room: number; f: FileRef }) {
  const [src, setSrc] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState(false)
  const video = f.mime.startsWith('video/')
  const get = async () => {
    setBusy(true)
    try {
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
    <button type="button" className="talk-file" onClick={() => void get()} disabled={busy} aria-label={`${video ? 'Play' : 'Save'} ${f.name}`}>
      <Icon name={video ? 'play' : fileIcon(f.mime, f.name)} size={28} />
      <span className="talk-file-text"><span className="talk-file-name">{f.name}</span><span className="talk-file-sub">{failed ? 'Not available' : size(f.size)}</span></span>
      {!video && <Icon name="download" size={20} />}
    </button>
  )
}

const cardIcons: Record<Card['kind'], IconName> = {
  file: 'file', document: 'doc', sketch: 'sketch', note: 'notes', task: 'checkSquare', event: 'calendar', deck: 'deck', talk: 'chat', link: 'link',
}

// CardView is a link to something in Hearth; a press opens it there (a
// whiteboard opens in its editor here).
export function CardView({ c }: { c: Card }) {
  const [sketch, setSketch] = useState(false)
  const icon = c.kind === 'file' || c.kind === 'document' ? fileIcon(c.mime ?? '', c.title) : cardIcons[c.kind]
  const open = () => {
    if (c.kind === 'sketch' && c.path && c.by === me()) setSketch(true)
    else if (/^\/(?!\/)/.test(c.url)) navigate(c.url)
  }
  return (
    <>
      <button type="button" className="talk-card" onClick={open}>
        <Icon name={icon} size={28} />
        <span className="talk-file-text"><span className="talk-file-name">{c.title}</span>{c.sub && <span className="talk-file-sub">{c.sub}</span>}</span>
        <Icon name="chevron" size={18} />
      </button>
      {sketch && c.path && <Suspense fallback={null}><SketchOpen path={c.path} title={c.title} onClose={() => setSketch(false)} /></Suspense>}
    </>
  )
}

export default memo(function Rich({ room, rich }: { room: number; rich: RichT }) {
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
  return <SealedPicture room={room} p={p} alt={p.name} max={rich.sticker ? [160, 160] : undefined} />
})
