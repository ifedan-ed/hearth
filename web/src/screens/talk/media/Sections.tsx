// The chat details' Media, Files and Voice messages (docs/plans/talk.md,
// section 4b): sections that open in place and load nothing until opened.
// Each pages through the messages its sender's device marked for it
// (GET /talk/rooms/{room}/media), opened on this device: the server lists
// sealed messages and never knows what is in them. Media shows the first
// pictures and videos as a grid, Show all media all of them in a dialog.
import { useCallback, useEffect, useRef, useState } from 'react'
import { Icon } from '../../../ui/icons'
import { Pager } from '../../../ui/pager'
import { Button, Dialog, Empty, ErrorText, Loading } from '../../../ui/ui'
import { mediaPage, type Entry, type Kind } from './pages'
import { CardView, FileView, SealedPicture } from './Rich'
import VoicePlayer from './Voice'

// useMedia loads a section's messages, newest first, a page at a time.
// What was opened here is not remembered past the section (no useSteps).
function useMedia(room: number, kind: Kind, size: number) {
  const [shown, setShown] = useState<{ page: number; items: Entry[]; more: boolean } | null>(null)
  const [error, setError] = useState<unknown>(null)
  // Where each page met so far begins.
  const starts = useRef([0])
  const load = useCallback(async (page: number) => {
    const got = await mediaPage(room, kind, starts.current[page - 1], size)
    starts.current[page] = got.before
    setShown({ page, items: got.items, more: got.more })
    setError(null)
  }, [room, kind, size])
  useEffect(() => {
    starts.current = [0]
    void load(1).catch(setError)
  }, [load])
  return {
    items: shown?.items ?? null, more: shown?.more,
    wait: error ? <ErrorText error={error} /> : <Loading />,
    pager: shown && <><ErrorText error={error} /><Pager uneven page={shown.page} more={shown.more} onPage={(p) => void load(p).catch(setError)} /></>,
  }
}

// Tile is one picture or video in a grid.
function Tile({ room, e }: { room: number; e: Entry }) {
  if (e.rich.pic) return <SealedPicture room={room} p={e.rich.pic} alt={e.rich.pic.name} max={[120, 120]} opens />
  if (e.rich.file) return <FileView room={room} f={e.rich.file} />
  return null
}

function MediaGrid({ room, size, all }: { room: number; size: number; all?: boolean }) {
  const { items, more, pager, wait } = useMedia(room, 'media', size)
  const [showAll, setShowAll] = useState(false)
  if (items === null) return wait
  if (!items.length) return <Empty icon="image" text="No media" />
  return (
    <>
      <div className={`talk-media-tiles${all ? ' all' : ''}`} role="list" aria-label="Media">
        {items.map((e) => <div key={e.seq} role="listitem" className="talk-media-tile"><Tile room={room} e={e} /></div>)}
      </div>
      {all ? pager : (items.length >= size || more) && <Button icon="image" onClick={() => setShowAll(true)}>Show all media</Button>}
      {showAll && (
        <Dialog open wide title="Media" onClose={() => setShowAll(false)}>
          <MediaGrid room={room} size={60} all />
        </Dialog>
      )}
    </>
  )
}

function FileList({ room }: { room: number }) {
  const { items, pager, wait } = useMedia(room, 'file', 30)
  if (items === null) return wait
  if (!items.length) return <Empty icon="file" text="No files" />
  return (
    <>
      <ul className="talk-details-list" aria-label="Files">
        {items.map((e) => <li key={e.seq}>{e.rich.card ? <CardView c={e.rich.card} /> : e.rich.file ? <FileView room={room} f={e.rich.file} /> : null}</li>)}
      </ul>
      {pager}
    </>
  )
}

function VoiceList({ room }: { room: number }) {
  const { items, pager, wait } = useMedia(room, 'voice', 30)
  if (items === null) return wait
  if (!items.length) return <Empty icon="mic" text="No voice messages" />
  const when = (iso: string) => new Date(iso).toLocaleString([], { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })
  return (
    <>
      <ul className="talk-details-list" aria-label="Voice messages">
        {items.map((e) => e.rich.voice && <li key={e.seq}><span className="talk-details-when">{when(e.at)}</span><VoicePlayer room={room} v={e.rich.voice} /></li>)}
      </ul>
      {pager}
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
