// A chat's picture or file opened over the window: a picture large, with
// Previous and Next through the chat's, and a PDF, text, code, Markdown
// or anything whose bytes turn out to be one of these, in Files' viewers.
// All of it is opened on this device; nothing in a file runs. HTML is its
// text: Files' page frame rests on headers of the server's own answer
// (internal/htmlpage), which a sealed file never has (docs/decisions.md,
// "A chat's files open over the chat").
//
// It is a tree of its own beside the page, in a modal dialog: a message is
// a container for layout that moves with the finger (openctx.ts), and the
// details' own dialog of all media would lie over anything beneath it.
// The chat behind stays where it is. Its own chunk, fetched when something
// is first opened.
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { createRoot } from 'react-dom/client'
import { ApiError } from '../../../api/client'
import { currentBoot } from '../../../lib/boot'
import { usePath } from '../../../lib/router'
import { Icon } from '../../../ui/icons'
import { Button, ErrorText, IconButton, Loading, toast } from '../../../ui/ui'
import { DocumentView } from '../../files/DocumentView'
import '../../files/files.css'
import type { Item } from '../../files/fapi'
import type { SealedKind } from '../../files/sealedKinds'
import { drawsMarkdown } from '../../files/sealedKinds'
import type { TextSource } from '../../files/textRead'
import { ViewerFrame } from '../../files/ViewerFrame'
import { PLAIN_TEXT_MAX } from '../../files/paths'
import { call } from '../crypt'
import { mediaPage } from './pages'
import { HEAD, kindOfFile, openSealed, saveSealed, typeOf } from './Rich'
import type { Rich } from './types'

const PlainTextFile = lazy(() => import('../../files/plaintext/PlainText').then((m) => ({ default: m.PlainTextFile })))
const MarkdownFile = lazy(() => import('../../files/markdown/MarkdownFile').then((m) => ({ default: m.MarkdownFile })))
const FolderPicker = lazy(() => import('../../files/PickFolder').then((m) => ({ default: m.PickFolder })))

// Sent is what a message says of an attachment (types.ts, Pic and FileRef).
export type Sent = { id: number; key: string; mime: string; name: string; size?: number }

let host: HTMLDivElement | null = null

function show(draw: (close: () => void) => ReactNode) {
  host ??= document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  const back = document.activeElement as HTMLElement | null
  let open = true
  const close = () => {
    if (!open) return
    open = false
    root.unmount()
    // Without scrolling the chat to it: the chat stays where it was.
    back?.focus({ preventScroll: true })
  }
  root.render(<Over onClose={close}>{draw(close)}</Over>)
}

export const openPicture = (room: number, p: Sent) => show((close) => <Pictures room={room} first={p} onClose={close} />)
export const openFile = (room: number, f: Sent) => show((close) => <ChatFile room={room} f={f} onClose={close} />)

// Over is the modal the viewers stand in; leaving the chat ends it.
function Over({ onClose, children }: { onClose: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null)
  const path = usePath()
  const at = useRef(path)
  useEffect(() => {
    if (at.current !== path) onClose()
  }, [path, onClose])
  useEffect(() => {
    const d = ref.current!
    d.showModal()
    return () => d.close()
  }, [])
  return (
    <dialog ref={ref} className="talk-over" onCancel={(e) => { if (e.target === e.currentTarget) { e.preventDefault(); onClose() } }}>
      <Suspense fallback={null}>{children}</Suspense>
    </dialog>
  )
}

// SaveToFiles puts a readable copy into the person's own Files, in the
// folder they pick, under a free name.
function SaveToFiles({ room, f }: { room: number; f: Sent }) {
  const [picking, setPicking] = useState(false)
  const [busy, setBusy] = useState(false)
  if (currentBoot()?.user?.kind === 'guest') return null
  const save = async (folder: string) => {
    setPicking(false)
    setBusy(true)
    try {
      const bytes = await call('openFile', { room, id: f.id, key: f.key })
      const { putNew } = await import('../attach')
      const it = await putNew(folder, new File([bytes as BlobPart], f.name || 'Picture', { type: typeOf(f.name, f.mime, bytes.subarray(0, HEAD)) }))
      toast(`Saved to ${it.path}`)
    } catch (e) {
      toast(e instanceof Error && e.message ? e.message : 'Not saved')
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      <IconButton icon="folderPlus" label="Save to Files" disabled={busy} onClick={() => setPicking(true)} />
      {picking && <Suspense fallback={null}><FolderPicker title="Save to Files" action="Save here" onClose={() => setPicking(false)} onPick={(d) => void save(d)} /></Suspense>}
    </>
  )
}

// save downloads a file, saying so when it cannot.
const save = (room: number, f: Sent) => void saveSealed(room, f).catch(() => toast('Not available'))

function Cannot({ children, room, f }: { children: ReactNode; room: number; f: Sent }) {
  return (
    <div className="viewer-none">
      <Icon name="file" size={48} />
      {children}
      <Button kind="primary" icon="download" onClick={() => save(room, f)}>Download</Button>
    </div>
  )
}

type Shot = Sent & { seq: number }
const PAGE = 60
// How far back the chat's pictures are read to find the opened one's place.
const PAGES = 20

// pictureOf is a message's picture, sent as one or as a file that is one.
function pictureOf(seq: number, r: Rich): Shot | null {
  const p = r.pic && !r.sticker && !r.xkcd ? r.pic : r.file
  return p && kindOfFile(p.name, p.mime) === 'image' ? { ...p, seq } : null
}

// useRing is the chat's pictures around the opened one, oldest first. It
// starts as that one alone; the others are read behind it.
function useRing(room: number, first: Sent) {
  const [ring, setRing] = useState<Shot[]>([{ ...first, seq: 0 }])
  const older = useRef({ before: 0, more: true, busy: false })
  const read = useCallback(async () => {
    const o = older.current
    if (o.busy || !o.more) return []
    o.busy = true
    try {
      const page = await mediaPage(room, 'media', o.before, PAGE)
      o.before = page.before
      o.more = page.more
      return page.items.map((e) => pictureOf(e.seq, e.rich)).filter((x): x is Shot => !!x).reverse()
    } finally {
      o.busy = false
    }
  }, [room])
  useEffect(() => {
    let live = true
    void (async () => {
      let all: Shot[] = []
      for (let n = 0; live && n < PAGES && older.current.more; n++) {
        all = [...await read(), ...all]
        // A picture sent as an unnamed file is in no list: it stays alone.
        if (all.some((p) => p.id === first.id)) {
          if (live) setRing(all)
          return
        }
      }
    })().catch(() => {})
    return () => { live = false }
  }, [first, read])
  const more = useCallback(() => {
    void (async () => {
      // A page of videos alone has no picture: on to the one before it.
      let got: Shot[]
      do {
        got = await read()
      } while (!got.length && older.current.more && !older.current.busy)
      if (got.length) setRing((r) => [...got, ...r])
    })().catch(() => {})
  }, [read])
  return { ring, more }
}

function Pictures({ room, first, onClose }: { room: number; first: Sent; onClose: () => void }) {
  const { ring, more } = useRing(room, first)
  const [id, setId] = useState(first.id)
  const at = Math.max(0, ring.findIndex((p) => p.id === id))
  const p = ring[at]
  // Near the oldest one read, the ones before it are fetched.
  useEffect(() => {
    if (ring.length > 1 && at < 2) more()
  }, [at, ring.length, more])
  const prev = ring[at - 1]
  const next = ring[at + 1]
  return <Picture key={p.id} room={room} p={p} prev={prev && (() => setId(prev.id))} next={next && (() => setId(next.id))} onClose={onClose} />
}

function Picture({ room, p, prev, next, onClose }: { room: number; p: Sent; prev?: () => void; next?: () => void; onClose: () => void }) {
  const [src, setSrc] = useState<string | null>(null)
  const [failed, setFailed] = useState<string | null>(null)
  const [zoom, setZoom] = useState(false)
  const name = p.name || 'Picture'
  const type = typeOf(p.name, p.mime)
  const heic = /hei[cf]/.test(type)
  const cannot = heic ? 'This browser cannot show HEIC pictures' : 'This browser cannot show it'
  useEffect(() => {
    let live = true
    void (async () => {
      // Where the browser can say beforehand that it has no HEIC, it is not
      // given one to fail on.
      const knows = (globalThis as { ImageDecoder?: { isTypeSupported: (t: string) => Promise<boolean> } }).ImageDecoder
      if (heic && knows && !(await knows.isTypeSupported(type).catch(() => false))) return live && setFailed(cannot)
      await openSealed(room, p).then((u) => live && setSrc(u), () => live && setFailed('Picture not available'))
    })()
    return () => { live = false }
  }, [room, p, heic, type, cannot])
  return (
    <ViewerFrame name={name} ground={failed !== null} prev={prev} next={next} onClose={onClose} actions={<>
      {src && !failed && <IconButton icon={zoom ? 'zoomOut' : 'zoomIn'} label={zoom ? 'Fit' : 'Actual size'} onClick={() => setZoom(!zoom)} />}
      <SaveToFiles room={room} f={p} />
      <IconButton icon="download" label="Download" onClick={() => save(room, p)} />
    </>}>
      {failed ? <Cannot room={room} f={p}><span role="status">{failed}</span></Cannot>
        : !src ? <Loading />
        : <img src={src} alt={name} className={zoom ? 'full' : 'fit'} onClick={() => setZoom(!zoom)}
          onError={() => setFailed(cannot)} />}
    </ViewerFrame>
  )
}

// ChatFile opens a file sent in the chat. Its name and type usually say
// how; when they do not, its first bytes do.
function ChatFile({ room, f, onClose }: { room: number; f: Sent; onClose: () => void }) {
  const bytes = useMemo(() => call('openFile', { room, id: f.id, key: f.key }), [room, f])
  const said = kindOfFile(f.name, f.mime)
  const [kind, setKind] = useState<SealedKind | null>(said === 'unknown' ? null : said)
  const [data, setData] = useState<Uint8Array | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    let live = true
    bytes.then((b) => {
      if (!live) return
      const k = kindOfFile(f.name, f.mime, b.subarray(0, HEAD))
      if (k === null || k === 'unknown') {
        save(room, f)
        return onClose()
      }
      setKind(k)
      setData(b)
    }, () => live && setError(new ApiError(0, 'talk_file', 'Not available')))
    return () => { live = false }
  }, [bytes, room, f, onClose])
  const source = useMemo((): TextSource => {
    const no = () => Promise.reject(new Error('A chat\'s file is not changed'))
    return { read: async () => ({ bytes: await bytes, etag: 'sent' }), save: no, create: no, download: () => save(room, f) }
  }, [bytes, room, f])
  // The text viewers read a row of Files; this one has no place there and
  // no right to change it, and with a source they ask the server nothing.
  const item = useMemo(() => ({ id: 0, path: '/', name: f.name, mime: f.mime, size: f.size ?? 0, etag: '', isDir: false, permissions: 0 }) as unknown as Item, [f])
  if (!error && (kind === 'text' || kind === 'markdown')) {
    const text = { item, items: [], onOpen: () => {}, onClose, onDetails: () => {}, source }
    return drawsMarkdown(kind, f.size ?? 0) ? <MarkdownFile {...text} /> : <PlainTextFile {...text} maxBytes={PLAIN_TEXT_MAX} />
  }
  if (kind === 'pdf' && data) return <DocumentView name={f.name} data={data} onClose={onClose} />
  if (kind === 'image' && data) return <Picture room={room} p={f} onClose={onClose} />
  return (
    <ViewerFrame name={f.name} ground={!!error} onClose={onClose} actions={<IconButton icon="download" label="Download" onClick={() => save(room, f)} />}>
      {error ? <Cannot room={room} f={f}><ErrorText error={error} /></Cannot>
        : data && (kind === 'video' || kind === 'audio') ? <Played room={room} f={f} kind={kind} /> : <Loading />}
    </ViewerFrame>
  )
}

function Played({ room, f, kind }: { room: number; f: Sent; kind: 'video' | 'audio' }) {
  const [src, setSrc] = useState<string>()
  useEffect(() => {
    let live = true
    openSealed(room, f).then((u) => live && setSrc(u), () => {})
    return () => { live = false }
  }, [room, f])
  return kind === 'video' ? <video src={src} controls playsInline aria-label={f.name} /> : <audio src={src} controls aria-label={f.name} />
}
