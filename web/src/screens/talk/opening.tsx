// What a chat opens over itself: a card's file (shared into the chat,
// made in it) or a file just made from the + menu. A whiteboard opens in
// the sketch editor for anyone who may change it, the others in the
// picture viewer; any other file opens with Files' own opener for it,
// whose Back returns to the chat, and a viewer drawn over the page closes
// back to it. A card
// that is not a file (a page, a conversation) goes to its address. Its own
// chunk, fetched when something is first opened.
import { lazy, Suspense, useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { api, ApiError, type Schemas } from '../../api/client'
import { navigate } from '../../lib/router'
import { useTitle } from '../../lib/title'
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

export default function Opened({ what, onClose }: { what: Opening; onClose: () => void }) {
  if ('create' in what) return createPortal(<Suspense fallback={null}><Sketch create={what.create} title={what.title} onClose={onClose} /></Suspense>, document.body)
  return <OpenFile what={what} onClose={onClose} />
}

// shared finds a file of another server where the person has it: among the
// shares they were given.
async function shared(c: Card): Promise<Item> {
  const { shares } = await api<{ shares: Schemas['RemoteShare'][] }>('GET', '/shares/remote')
  const mine = Object.values(c.shares ?? {})
  const s = shares.find((x) => x.accepted && x.path && x.owner.toLowerCase() === c.home?.by.toLowerCase() && mine.includes(x.remoteId))
  if (!s) throw new ApiError(404, 'not_found', '')
  return filesApi.stat(s.path!)
}

// OpenFile opens a card's file or a file in hand.
function OpenFile({ what, onClose }: { what: { card: Card } | { item: Item }; onClose: () => void }) {
  const registry = useRegistry()
  const [item, setItem] = useState<Item | null>('item' in what ? what.item : null)
  // A card names the file by id: its place differs for each member (the
  // owner's Talk folder, a share among the others' files), so it is looked
  // up for this person.
  useEffect(() => {
    if ('item' in what) return setItem(what.item)
    const c = what.card
    if (!c.file && !c.home) {
      onClose()
      if (/^\/(?!\/)/.test(c.url)) navigate(c.url)
      return
    }
    let live = true
    ;(c.file ? filesApi.byId(c.file) : shared(c)).then((it) => live && setItem(it), (e) => {
      if (!live) return
      toast(e instanceof ApiError && [403, 404].includes(e.status) ? 'Not shared with you' : 'Not opened')
      onClose()
    })
    return () => {
      live = false
    }
  }, [what, onClose])
  useTitle(item?.name)
  if (!item) return null
  if (isSketch(item.name) && item.permissions & UPDATE) {
    return createPortal(<Suspense fallback={null}><Sketch path={item.path} title={item.name} onClose={onClose} /></Suspense>, document.body)
  }
  const Opener = registry.openWith(item)?.component
  if (!Opener) return null
  return createPortal(
    <Suspense fallback={null}>
      <Opener item={item} items={[item]} onOpen={setItem} onClose={onClose} onDetails={(it) => navigate(`/files/id/${it.id}`)} />
    </Suspense>,
    document.body,
  )
}
