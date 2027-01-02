// The viewer: images (next and previous through the folder's images,
// zoom), video and audio (the browser's own players, streamed with Range),
// plain text files, shown and edited (isPlainText: plaintext/PlainText.tsx,
// its own chunk), PDF (pdf.js, loaded only when a PDF is opened), an HTML
// page working in a sandboxed frame (PageFrame, below; its own origin, no
// network), with its source a press away and a file encrypted end to end
// as its text only; an archive's contents (archives/Contents.tsx), with
// Extract; an office document where Office does not open it, as its words
// (OfficeText.tsx); anything else is offered as a download.
import { focusViewerClose } from './viewerFocus'
import { lazy, Suspense, useEffect, useState } from 'react'
import { Icon } from '../../ui/icons'
import { Button, ErrorText, IconButton, Loading } from '../../ui/ui'
import { useBackCloses } from '../../lib/viewport'
import { download, fileText, urls, type Item } from './fapi'
import { ItemAction } from './ItemAction'
import { iconOf, isArchive, kindOf, PLAIN_TEXT_MAX, size, TEXT_MAX } from './paths'
import { isOfficeFile } from '../../modules/office'
import { isPDF } from '../../modules/pdf'
import { isPage, isPlainText, viewable } from './viewerKinds'
import './textEditor.css'

const Contents = lazy(() => import('./archives/Contents').then((m) => ({ default: m.ContentsSection })))
const OfficeText = lazy(() => import('./OfficeText').then((m) => ({ default: m.OfficeText })))
const PdfView = lazy(() => import('./PdfView'))
const PlainTextFile = lazy(() => import('./plaintext/PlainText').then((m) => ({ default: m.PlainTextFile })))

type ViewerProps = { item: Item; items: Item[]; onOpen: (it: Item) => void; onClose: () => void; onDetails: (it: Item) => void }

// Viewer hands a plain text file to its own screen (two components, so
// moving from a picture to a text file never changes one's hooks).
export function Viewer(p: ViewerProps) {
  if (isPlainText(p.item)) return <Suspense fallback={null}><PlainTextFile key={p.item.id} {...p} maxBytes={PLAIN_TEXT_MAX} /></Suspense>
  return <MediaViewer {...p} />
}

const kindOfFile = (i: Item) => (isPDF(i.name, i.mime) ? 'pdf' : kindOf(i.mime))

function MediaViewer({ item, items, onOpen, onClose, onDetails }: ViewerProps) {
  const kind = kindOfFile(item)
  // Next and previous move through the files of its kind around this one: a
  // video to a video, as a picture to a picture.
  const ring = items.filter((i) => !i.isDir && viewable(i) && kindOfFile(i) === kind)
  const at = ring.findIndex((i) => i.id === item.id)
  const prev = at > 0 ? ring[at - 1] : null
  const next = at >= 0 && at < ring.length - 1 ? ring[at + 1] : null
  const [zoom, setZoom] = useState(false)
  // Where the PDF's Print button goes, in the bar.
  const [printAt, setPrintAt] = useState<HTMLElement | null>(null)
  // An HTML page opens working; Source shows its text. A file encrypted
  // end to end is only its text (the server cannot serve it as a page).
  const page = isPage(item)
  const [source, setSource] = useState(false)
  // Text and pages keep their arrows and their middle for themselves (a
  // page's own buttons and keys): no next and previous over them.
  const moves = kind !== 'text' && !page
  useEffect(() => setZoom(false), [item.id])
  // Mounted means open: Back closes it, on a computer too: it covers the
  // folder as a page does, and Back left the folder with it.
  useBackCloses(true, onClose, true)
  useEffect(() => {
    const k = (e: KeyboardEvent) => {
      // A dialog over the viewer (Send to a chat, Print) keeps its keys.
      if (document.querySelector('dialog[open]')) return
      if (e.key === 'Escape') onClose()
      // A player that was pressed winds with the arrows.
      else if (e.target instanceof HTMLMediaElement) return
      else if (e.key === 'ArrowLeft' && prev && moves) onOpen(prev)
      else if (e.key === 'ArrowRight' && next && moves) onOpen(next)
    }
    addEventListener('keydown', k)
    return () => removeEventListener('keydown', k)
  }, [prev, next, moves, onOpen, onClose])
  useEffect(() => {
    document.body.style.overflow = 'hidden'
    return () => { document.body.style.overflow = '' }
  }, [])

  // Nothing to show: what it is, and Download.
  const none = (
    <div className="viewer-none">
      <Icon name={iconOf(item.mime)} size={48} />
      <span>{size(item.size)}</span>
      <Button kind="primary" icon="download" onClick={() => download(urls.content(item.path, true))}>Download</Button>
    </div>
  )

  return (
    // Pictures and films stand on black; a file with nothing to show, or a
    // list, on the app's own ground.
    <div className={`viewer${viewable(item) ? '' : ' writing'}`} role="dialog" aria-modal="true" aria-label={item.name}>
      <div className="viewer-bar">
        <IconButton icon="x" label="Close" ref={focusViewerClose} onClick={onClose} />
        <span className="vname">{item.name}</span>
        {kind === 'image' && <IconButton icon={zoom ? 'zoomOut' : 'zoomIn'} label={zoom ? 'Fit' : 'Actual size'} onClick={() => setZoom(!zoom)} />}
        {page && <IconButton icon={source ? 'eye' : 'code'} label={source ? 'Page' : 'Source'} onClick={() => setSource(!source)} />}
        <ItemAction id="talk-send" item={item} />
        <IconButton icon="info" label="Details" onClick={() => onDetails(item)} />
        {kind === 'pdf' && <span ref={setPrintAt} />}
        <IconButton icon="download" label="Download" onClick={() => download(urls.content(item.path, true))} />
      </div>
      <div className="viewer-stage">
        {kind === 'image' && (
          <img key={item.id} src={urls.content(item.path) + '&v=' + item.etag} alt={item.name} className={zoom ? 'full' : 'fit'} onClick={() => setZoom(!zoom)} />
        )}
        {kind === 'video' && <video key={item.id} src={urls.content(item.path)} controls autoPlay playsInline />}
        {kind === 'audio' && <audio key={item.id} src={urls.content(item.path)} controls autoPlay />}
        {page && !source && <PageFrame key={item.id} src={urls.content(item.path) + '&page=true&v=' + encodeURIComponent(item.etag)} title={item.name} className="viewer-page" />}
        {(!page || source) && (kind === 'text' || kind === 'code' || item.mime === 'text/csv') && item.size <= TEXT_MAX && <TextView item={item} />}
        {kind === 'pdf' && <Suspense fallback={<Loading />}><PdfView key={item.id} url={urls.content(item.path)} print={{ into: printAt, icon: true }} /></Suspense>}
        {!viewable(item) && (isArchive(item.name) && !item.crypt ? (
          <div className="viewer-sheet"><Suspense fallback={<Loading />}><Contents key={item.id} item={item} onChanged={() => {}} /></Suspense></div>
        ) : isOfficeFile(item.name) && !item.crypt ? (
          <Suspense fallback={<Loading />}><OfficeText key={item.id} item={item} none={none} /></Suspense>
        ) : none)}
        {prev && moves && <button className="viewer-nav prev" aria-label="Previous" onClick={() => onOpen(prev)}><Icon name="chevron" /></button>}
        {next && moves && <button className="viewer-nav next" aria-label="Next" onClick={() => onOpen(next)}><Icon name="chevron" /></button>}
      </div>
    </div>
  )
}

function TextView({ item }: { item: Item }) {
  const [text, setText] = useState<string | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    const ctl = new AbortController()
    setError(null)
    fileText(item.path, ctl.signal).then(setText, (e) => { if (!ctl.signal.aborted) setError(e) })
    return () => ctl.abort()
  }, [item.path, item.etag])
  if (error) return <ErrorText error={error} />
  if (text === null) return <Loading />
  return <pre className="viewer-text">{text}</pre>
}

// PageFrame (the Copilot's page card uses it too) shows an HTML page
// that is not Hearth's own (a page the Copilot made, an .html file in
// Files) working: its script runs, but in
// a frame with an origin of its own and no network. The server sends the
// page with htmlpage's policy (internal/htmlpage), whose sandbox makes it
// an opaque origin wherever it opens; the frame's sandbox attribute is
// the same list, a second lock, and never includes allow-same-origin
// (with it, the page could reach the person's session). It lives here,
// not in a module of its own, and its look is each screen's (files.css,
// the Copilot's page.css): a shared chunk and stylesheet would add their
// names to the first page's lists, which have no room for them
// (web/size-budget.json).

/** SANDBOX is the frame's sandbox list: internal/htmlpage Policy's. */
export const SANDBOX = 'allow-scripts allow-forms allow-modals'

export function PageFrame({ src, title, className }: { src: string; title: string; className: string }) {
  return (
    <iframe className={className} src={src} title={title} sandbox={SANDBOX}
      referrerPolicy="no-referrer" loading="lazy" allow="" />
  )
}
