// A file of an end-to-end folder, opened in place. Its sealed bytes are
// fetched and opened on this device (crypt/), then shown by the viewers
// Files has: PDFs, text and Markdown (which can be edited and are sealed
// again on Save), pictures, sound and video. Nothing decrypted is sent
// anywhere: no preview, no conversion, no address with a real name in it.
//
// As with ordinary files, nothing in a file runs: HTML is shown as its
// text, SVG only as a picture (crypt/picture.ts).
import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from 'react'
import { ApiError } from '../../api/client'
import { decrypt, sealedAt, type Folder } from '../../crypt/e2ee'
import { pictureURL } from '../../crypt/picture'
import { playInFrame } from '../../crypt/stream'
import { Icon } from '../../ui/icons'
import { Button, ErrorText, IconButton, Loading } from '../../ui/ui'
import { DocumentView } from './DocumentView'
import type { Item } from './fapi'
import { PLAIN_TEXT_MAX, size } from './paths'
import { drawsMarkdown, sealedKind, sealedLimit, type SealedKind } from './sealedKinds'
import { FramedPlayer, Player } from './SealedPlayer'
import { asItem, sealedText } from './sealedText'
import { ViewerFrame } from './ViewerFrame'

const PlainTextFile = lazy(() => import('./plaintext/PlainText').then((m) => ({ default: m.PlainTextFile })))
const MarkdownFile = lazy(() => import('./markdown/MarkdownFile').then((m) => ({ default: m.MarkdownFile })))

type Props = {
  // folder as it was when the file was opened: a later change to it must
  // not start the reading again.
  folder: Folder
  // items: the folder's rows, their names still the server's.
  items: Item[]
  item: Item
  onOpen: (it: Item) => void
  onClose: () => void
  onDownload: (it: Item) => void
  // onChanged: a file was saved or made.
  onChanged: () => void
}

const kindIn = (f: Folder, it: Item): SealedKind | null => {
  const e = f.entries[serverName(it)]
  return e && !e.dir ? sealedKind(e.name, e.mime) : null
}
// A row's name on the server, also when the row already has its real one.
const serverName = (it: Item) => it.path.slice(it.path.lastIndexOf('/') + 1)

export default function SealedViewer(p: Props) {
  const { folder, item, items, onDownload, onChanged } = p
  const name = serverName(item)
  const entry = folder.entries[name]
  const kind = sealedKind(entry.name, entry.mime)!
  // The size the server has stored cannot be less than what is inside.
  const large = Math.max(entry.size, item.size - 1024 * 1024) > sealedLimit(kind)
  const shown = useMemo(() => asItem(item, entry), [item, entry])
  const beside = useMemo(() => items.flatMap((i) => (folder.entries[serverName(i)] ? [asItem(i, folder.entries[serverName(i)])] : [])), [items, folder])
  const source = useMemo(() => sealedText(folder, name, item, { download: () => onDownload(item), changed: onChanged }),
    // The callbacks are read when used; the file is what the source is of.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [folder, name, item])
  if ((kind === 'text' || kind === 'markdown') && !large) {
    const text = { item: shown, items: beside, onOpen: p.onOpen, onClose: p.onClose, onDetails: () => {}, source }
    return (
      <Suspense fallback={null}>
        {drawsMarkdown(kind, entry.size) ? <MarkdownFile {...text} /> : <PlainTextFile {...text} maxBytes={PLAIN_TEXT_MAX} />}
      </Suspense>
    )
  }
  return <Sealed {...p} name={name} kind={kind} large={large} />
}

type State = { url: string } | { frame: string } | { data: Uint8Array } | { error: unknown }

function Sealed({ folder, items, item, name, kind, large, onOpen, onClose, onDownload }: Props & { name: string; kind: SealedKind; large: boolean }) {
  const entry = folder.entries[name]
  const media = kind === 'video' || kind === 'audio' ? kind : null
  const [state, setState] = useState<State | null>(null)
  const [zoom, setZoom] = useState(false)
  // whole: the relay did not work out, so sound and video open whole too.
  const [whole, setWhole] = useState(!media)
  const failed = useCallback((message: string) => setState({ error: new ApiError(0, 'crypt', message) }), [])

  useEffect(() => {
    let gone = false
    let done = () => {}
    const run = async (): Promise<State | null> => {
      if (media && !whole) {
        const m = await playInFrame({ ...sealedAt(folder, name, item.etag), mime: entry.mime, onFault: (msg) => { if (!gone) failed(msg) } })
        if (m) {
          done = m.stop
          return { frame: m.src }
        }
        setWhole(true)
        return null
      }
      if (large) return null
      const blob = await decrypt(folder, name)
      if (kind === 'pdf') return { data: new Uint8Array(await blob.arrayBuffer()) }
      const url = kind === 'image' ? await pictureURL(blob) : URL.createObjectURL(blob)
      done = () => URL.revokeObjectURL(url)
      return { url }
    }
    run().then((s) => {
      if (gone) done()
      else if (s) setState(s)
    }, (error) => { if (!gone) setState({ error }) })
    return () => {
      gone = true
      done()
    }
  }, [folder, name, item.etag, entry.mime, kind, media, whole, large, failed])

  // Next and previous through the folder's pictures.
  const ring = kind === 'image' ? items.filter((i) => kindIn(folder, i) === 'image') : []
  const at = ring.findIndex((i) => i.id === item.id)
  const prev = ring[at - 1]
  const next = ring[at + 1]
  useEffect(() => {
    document.body.style.overflow = 'hidden'
    return () => { document.body.style.overflow = '' }
  }, [])

  const tooLarge = large && whole
  // What the relay said of the file stays: a player only learns that it failed.
  const cannot = () => setState((now) => (now && 'error' in now ? now
    : { error: new ApiError(0, 'crypt', media ? 'This browser cannot play it' : 'This browser cannot show it') }))
  if (state && 'data' in state) return <DocumentView name={entry.name} data={state.data} onClose={onClose} />
  return (
    <ViewerFrame name={entry.name} ground={tooLarge || (state !== null && 'error' in state)} onClose={onClose} prev={prev && (() => onOpen(prev))} next={next && (() => onOpen(next))} actions={<>
      {kind === 'image' && state && 'url' in state && <IconButton icon={zoom ? 'zoomOut' : 'zoomIn'} label={zoom ? 'Fit' : 'Actual size'} onClick={() => setZoom(!zoom)} />}
      <IconButton icon="download" label="Download" onClick={() => onDownload(item)} />
    </>}>
        {tooLarge || (state && 'error' in state) ? (
          <div className="viewer-none">
            <Icon name="file" size={48} />
            {tooLarge ? <span role="status">{`${size(Math.max(entry.size, item.size))}: over the ${size(sealedLimit(kind))} that can be opened here`}</span>
              : <ErrorText error={(state as { error: unknown }).error} />}
            <Button kind="primary" icon="download" onClick={() => onDownload(item)}>Download</Button>
          </div>
        ) : !state ? <Loading />
          : 'frame' in state ? <FramedPlayer kind={media!} src={state.frame} name={entry.name} onError={cannot}
            onMissing={() => { setState(null); setWhole(true) }} />
          : 'url' in state && media ? <Player kind={media} src={state.url} name={entry.name} onError={cannot} />
          : 'url' in state && <img src={state.url} alt={entry.name} className={zoom ? 'full' : 'fit'} onClick={() => setZoom(!zoom)} onError={cannot} />}
    </ViewerFrame>
  )
}
