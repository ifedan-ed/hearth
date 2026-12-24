// The card of a link being written (docs/talk-format.md, "A link's
// preview"): over the field, with a close; it goes with the message. Only
// in Standard chats: a browser cannot read another site's page, so Hearth
// reads it (internal/talk preview.go), and what is written in an Encrypted
// chat is never told to it. Writing never waits for the card, and one that
// is not there when the message goes is not added.
//
// Its own chunk, fetched by composing.ts when a link is first written in
// such a chat. The card stands in an element of its own in the composer's
// form, so nothing of it is in Talk's first load.
import { createRoot } from 'react-dom/client'
import { api, csrfToken, type Schemas } from '../../api/client'
import { fromB64 } from '../../lib/base64'
import { Icon } from '../../ui/icons'
import { IconButton } from '../../ui/ui'
import { call } from './crypt'
import type { LinkPreview } from './media/types'
import { firstLink, previewsOn } from './links'
import { hooks } from './store'
import './media/media.css'
import './previews.css'

// WAIT is how long the words rest before a page is asked for; WIDE is the
// largest side of the picture sent, for a card of 380 pixels.
const WAIT = 600
const WIDE = 760

type Small = { blob: Blob; url: string; w: number; h: number }
type Card = { link: string; page: Omit<LinkPreview, 'url' | 'pic'>; small?: Small }

// small makes the page's picture small, drawn anew: what is sent is a
// picture of this browser's own making, never the site's bytes.
async function small(mime: string, b64: string): Promise<Small | undefined> {
  try {
    const bmp = await createImageBitmap(new Blob([fromB64(b64) as BlobPart], { type: mime }))
    const k = Math.min(1, WIDE / Math.max(bmp.width, bmp.height))
    const c = document.createElement('canvas')
    c.width = Math.max(1, Math.round(bmp.width * k))
    c.height = Math.max(1, Math.round(bmp.height * k))
    c.getContext('2d')!.drawImage(bmp, 0, 0, c.width, c.height)
    bmp.close()
    const clear = mime !== 'image/jpeg'
    const blob = await new Promise<Blob | null>((r) => c.toBlob(r, clear ? 'image/png' : 'image/jpeg', 0.85))
    return blob ? { blob, url: URL.createObjectURL(blob), w: c.width, h: c.height } : undefined
  } catch {
    return undefined
  }
}

type Field = { take: (text: string) => Card | undefined }
const fields = new Map<string, Field>()
const at = (room: number, thread: number) => `${room}/${thread}`

// watch gives the composer's field its cards, for as long as it is there.
export function watch(el: HTMLTextAreaElement, room: number, thread: number) {
  const form = el.closest('form')!
  const host = document.createElement('div')
  const root = createRoot(host)
  let card: Card | undefined
  // link: the one shown or being read; shut: one whose card was closed.
  let link = ''
  let shut = ''
  let timer = 0
  let reading: AbortController | undefined
  const drop = () => {
    if (card?.small) URL.revokeObjectURL(card.small.url)
    card = undefined
  }
  const draw = () => {
    root.render(card && <Shown card={card} onClose={() => { shut = link; clear(); el.focus() }} />)
    if (card) form.insertBefore(host, form.querySelector('.talk-compose-row'))
    else host.remove()
  }
  const clear = () => {
    clearTimeout(timer)
    reading?.abort()
    link = ''
    drop()
    draw()
  }
  const read = async (l: string) => {
    const stop = (reading = new AbortController())
    try {
      const p = await api<Schemas['TalkLinkPreview']>('POST', `/talk/rooms/${room}/link-preview`, { url: l }, { signal: stop.signal })
      if (!p.title && !p.text) return
      const pic = p.picture && p.mime ? await small(p.mime, p.picture) : undefined
      if (stop.signal.aborted) return pic && URL.revokeObjectURL(pic.url)
      card = { link: l, page: { title: p.title, text: p.text, site: p.site }, small: pic }
      draw()
    } catch {
      /* no card */
    }
  }
  const look = () => {
    if (!el.isConnected) return
    const l = previewsOn() ? firstLink(el.value) : ''
    if (!l) shut = ''
    if (l === link || l === shut) return l === link ? undefined : clear()
    clear()
    if (!l) return
    link = l
    timer = window.setTimeout(() => void read(l), WAIT)
  }
  el.addEventListener('input', look)
  // Sent, or a command taken: the field is emptied by script, without an
  // input event.
  const after = () => setTimeout(look)
  form.addEventListener('submit', after)
  el.addEventListener('keydown', (e) => { if (e.key === 'Enter') after() })
  fields.set(at(room, thread), {
    take: (text) => {
      const c = card && card.link === firstLink(text) ? card : undefined
      // Its picture is still to be sealed: not let go with the element.
      if (c) card = undefined
      clear()
      return c
    },
  })
  look()
}

// What a send takes with it (store.ts, send): the card at once, its
// picture sealed into the room when the message's turn comes.
hooks.card = (room, thread, text, extra) => {
  const c = fields.get(at(room, thread))?.take(text)
  if (!c) return undefined
  const preview: LinkPreview = (extra.preview = { url: c.link, ...c.page })
  const s = c.small
  return async (shown) => {
    if (!s) return
    URL.revokeObjectURL(s.url)
    try {
      const { id, key } = await call('sealFile', { room, bytes: new Uint8Array(await s.blob.arrayBuffer()), csrf: csrfToken() })
      // A new object, so that the message already shown draws it.
      extra.preview = { ...preview, pic: { id, key, mime: s.blob.type, name: '', size: s.blob.size, w: s.w, h: s.h } }
      shown.rich = { preview: extra.preview }
    } catch {
      /* the words and the card go all the same */
    }
  }
}

function Shown({ card, onClose }: { card: Card; onClose: () => void }) {
  const { page, small: pic } = card
  return (
    <div className="talk-preview-bar" role="group" aria-label="Link preview">
      {pic ? <img src={pic.url} alt="" /> : <span className="talk-preview-none"><Icon name="link" size={20} /></span>}
      <span className="talk-preview-text">
        {page.site && <span className="talk-linkcard-site">{page.site}</span>}
        {page.title && <span className="talk-linkcard-title">{page.title}</span>}
        {page.text && <span className="talk-linkcard-text">{page.text}</span>}
      </span>
      <IconButton icon="x" label="Close link preview" type="button" onMouseDown={(e) => e.preventDefault()} onClick={onClose} />
    </div>
  )
}
