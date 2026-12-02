// What a chat opens over itself: a card's file (shared into the chat,
// made in it) or a file just made from the + menu. A whiteboard opens in
// the sketch editor for anyone who may change it, the others in the
// picture viewer; any other file opens with Files' own opener for it,
// told where it was opened from, so Office's Back returns to the chat
// (lib/from.ts) and a viewer drawn over the page closes back to it. A card
// that is not a file (a page, a conversation) goes to its address. Its own
// chunk, fetched when something is first opened.
import { lazy, Suspense, useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { navigate } from '../../lib/router'
import { useRegistry } from '../../shell/registry'
import { toast } from '../../ui/ui'
import { filesApi, type Item } from '../files/fapi'
import '../files/files.css'
import type { Card } from './media/types'

const Sketch = lazy(() => import('../notes/SketchLoader'))

// Opening is what was asked for: a card, a file the person has in hand,
// or a new whiteboard (create stores its first drawing and says where).
export type Opening = { card: Card } | { item: Item } | { title: string; create: (png: Blob) => Promise<string> }

// UPDATE is the share bit for changing a file (internal/files Perm).
const UPDATE = 2

const isSketch = (name: string) => /\.excalidraw\.png$/i.test(name)

export default function Opened({ what, room, onClose }: { what: Opening; room: number; onClose: () => void }) {
  if ('create' in what) return createPortal(<Suspense fallback={null}><Sketch create={what.create} title={what.title} onClose={onClose} /></Suspense>, document.body)
  return <OpenFile what={what} room={room} onClose={onClose} />
}

// OpenFile opens a card's file or a file in hand.
function OpenFile({ what, room, onClose }: { what: { card: Card } | { item: Item }; room: number; onClose: () => void }) {
  const registry = useRegistry()
  const [item, setItem] = useState<Item | null>('item' in what ? what.item : null)
  // A card names the file by id: its place differs for each member (the
  // owner's Talk folder, a share among the others' files), so it is looked
  // up for this person.
  useEffect(() => {
    if ('item' in what) return setItem(what.item)
    const c = what.card
    if (!c.file) {
      onClose()
      if (/^\/(?!\/)/.test(c.url)) navigate(c.url)
      return
    }
    let live = true
    filesApi.byId(c.file).then((it) => live && setItem(it), () => {
      if (!live) return
      toast('Not shared with you')
      onClose()
    })
    return () => {
      live = false
    }
  }, [what, onClose])
  if (!item) return null
  const from = `/talk/r/${room}`
  if (isSketch(item.name) && item.permissions & UPDATE) {
    return createPortal(<Suspense fallback={null}><Sketch path={item.path} title={item.name} onClose={onClose} /></Suspense>, document.body)
  }
  const Opener = registry.openWith(item)?.component
  if (!Opener) return null
  return createPortal(
    <Suspense fallback={null}>
      <Opener item={item} items={[item]} from={from} onOpen={setItem} onClose={onClose} onDetails={(it) => navigate(`/files/id/${it.id}`)} />
    </Suspense>,
    document.body,
  )
}
