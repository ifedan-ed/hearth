// A message's media, drawn: a GIF or sticker from GIPHY, a picture sealed
// into the chat (a sticker from a pack, a comic) and an xkcd card. Its own
// chunk, loaded by the first message that carries any, so a chat of words
// fetches none of it. Every box is sized from the message before its
// picture comes, so nothing in the chat moves when it arrives.
import { memo, useEffect, useState } from 'react'
import { call } from '../crypt'
import type { Gif, Pic, Rich as RichT } from './types'
import './media.css'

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

function openPic(room: number, p: Pic): Promise<string> {
  let u = opened.get(p.id)
  if (!u) {
    u = call('openFile', { room, id: p.id, key: p.key }).then((bytes) => URL.createObjectURL(new Blob([bytes as BlobPart], { type: p.mime })))
    u.catch(() => opened.delete(p.id))
    opened.set(p.id, u)
  }
  return u
}

function SealedPicture({ room, p, alt, max }: { room: number; p: Pic; alt: string; max?: [number, number] }) {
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

export default memo(function Rich({ room, rich }: { room: number; rich: RichT }) {
  if (rich.gif) return <GifView g={rich.gif} />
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
