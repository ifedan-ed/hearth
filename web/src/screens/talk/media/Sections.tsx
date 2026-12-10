// The chat details' Media, Files and Voice messages (docs/plans/talk.md,
// section 4b): sections that open in place and load nothing until opened.
// Each pages through the messages its sender's device marked for it
// (GET /talk/rooms/{room}/media), opened on this device: the server lists
// sealed messages and never knows what is in them. Media shows the first
// pictures and videos as a grid, Show all media all of them in a dialog.
import { useCallback, useEffect, useState } from 'react'
import { api, type Schemas } from '../../../api/client'
import { Icon } from '../../../ui/icons'
import { Button, Dialog, Empty, Loading } from '../../../ui/ui'
import { call } from '../crypt'
import { richOf } from '../store'
import { CardView, FileView, SealedPicture } from './Rich'
import type { Rich } from './types'
import VoicePlayer from './Voice'

type Kind = 'media' | 'file' | 'voice'
type Entry = { seq: number; at: string; sender: number; rich: Rich }

// usePages loads a section's messages, newest first, a page at a time.
function usePages(room: number, kind: Kind, size: number) {
  const [items, setItems] = useState<Entry[] | null>(null)
  const [more, setMore] = useState(false)
  const [before, setBefore] = useState(0)
  const load = useCallback(async (from: number) => {
    const page = await api<Schemas['TalkPage']>('GET', `/talk/rooms/${room}/media?kind=${kind}&before=${from}&limit=${size}`)
    if (page.signers.length) await call('signers', { signers: page.signers })
    const opened = page.messages.length ? await call('open', { messages: page.messages }) : []
    const got = page.messages.map((m, i): Entry | null => {
      const p = opened[i]?.ok ? opened[i].payload : undefined
      return p ? { seq: m.seq, at: m.at, sender: m.sender, rich: richOf(p) } : null
    }).filter((x): x is Entry => !!x)
    setItems((prev) => [...(from ? prev ?? [] : []), ...got])
    setMore(page.more)
    setBefore(page.messages.length ? page.messages[page.messages.length - 1].seq : from)
  }, [room, kind, size])
  useEffect(() => {
    void load(0).catch(() => setItems([]))
  }, [load])
  return { items, more, next: () => void load(before) }
}

// Tile is one picture or video in a grid.
function Tile({ room, e }: { room: number; e: Entry }) {
  if (e.rich.pic) return <SealedPicture room={room} p={e.rich.pic} alt={e.rich.pic.name} max={[120, 120]} />
  if (e.rich.file) return <FileView room={room} f={e.rich.file} />
  return null
}

function MediaGrid({ room, size, all }: { room: number; size: number; all?: boolean }) {
  const { items, more, next } = usePages(room, 'media', size)
  const [showAll, setShowAll] = useState(false)
  if (items === null) return <Loading />
  if (!items.length) return <Empty icon="image" text="No media" />
  return (
    <>
      <div className={`talk-media-tiles${all ? ' all' : ''}`} role="list" aria-label="Media">
        {items.map((e) => <div key={e.seq} role="listitem" className="talk-media-tile"><Tile room={room} e={e} /></div>)}
      </div>
      {all ? more && <Button onClick={next}>More</Button> : (items.length >= size || more) && <Button icon="image" onClick={() => setShowAll(true)}>Show all media</Button>}
      {showAll && (
        <Dialog open wide title="Media" onClose={() => setShowAll(false)}>
          <MediaGrid room={room} size={60} all />
        </Dialog>
      )}
    </>
  )
}

function FileList({ room }: { room: number }) {
  const { items, more, next } = usePages(room, 'file', 30)
  if (items === null) return <Loading />
  if (!items.length) return <Empty icon="file" text="No files" />
  return (
    <>
      <ul className="talk-details-list" aria-label="Files">
        {items.map((e) => <li key={e.seq}>{e.rich.card ? <CardView c={e.rich.card} /> : e.rich.file ? <FileView room={room} f={e.rich.file} /> : null}</li>)}
      </ul>
      {more && <Button onClick={next}>More</Button>}
    </>
  )
}

function VoiceList({ room }: { room: number }) {
  const { items, more, next } = usePages(room, 'voice', 30)
  if (items === null) return <Loading />
  if (!items.length) return <Empty icon="mic" text="No voice messages" />
  const when = (iso: string) => new Date(iso).toLocaleString([], { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })
  return (
    <>
      <ul className="talk-details-list" aria-label="Voice messages">
        {items.map((e) => e.rich.voice && <li key={e.seq}><span className="talk-details-when">{when(e.at)}</span><VoicePlayer room={room} v={e.rich.voice} /></li>)}
      </ul>
      {more && <Button onClick={next}>More</Button>}
    </>
  )
}

// Section is one heading that opens in place.
export function Section({ title, children }: { title: string; children: () => React.ReactNode }) {
  const [open, setOpen] = useState(false)
  return (
    <section className="talk-details-section">
      <button type="button" className="talk-details-toggle" aria-expanded={open} onClick={() => setOpen(!open)}>
        <span>{title}</span><Icon name={open ? 'chevronUp' : 'chevronDown'} size={18} />
      </button>
      {open && <div className="talk-details-body">{children()}</div>}
    </section>
  )
}

export default function MediaSections({ room }: { room: number }) {
  return (
    <>
      <Section title="Media">{() => <MediaGrid room={room} size={9} />}</Section>
      <Section title="Files">{() => <FileList room={room} />}</Section>
      <Section title="Voice messages">{() => <VoiceList room={room} />}</Section>
    </>
  )
}
