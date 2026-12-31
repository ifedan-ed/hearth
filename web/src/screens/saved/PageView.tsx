// One saved page: its text in Hearth's own type (the clean text, or all
// of it), the page as it was saved, and its videos. The words come from a
// stranger's page: the server rebuilds them from a short list of plain
// elements (internal/savedpages/clean.go) and DOMPurify cleans them once
// more here, handing back DOM nodes. The page as it was saved is a frame
// with an origin of its own, no scripts and no network (the server's
// policy and the frame's empty sandbox, two locks). Words selected in the
// text go to Notes (ToNotes.tsx).
import DOMPurify from 'dompurify'
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { useData } from '../../lib/data'
import { goBack } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Button, Empty, IconButton, Loading, Page } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { Icon } from '../../ui/icons'
import { copyURL, day, mediaURL, savedApi, type OpenPage, type PageText } from './api'
import '../../ui/shared.css'
import './saved.css'

const PdfView = lazy(() => import('../files/PdfView'))
const ToNotes = lazy(() => import('./ToNotes'))

const CLEAN = {
  RETURN_DOM_FRAGMENT: true as const,
  ALLOWED_URI_REGEXP: /^(?:https?|mailto):/i,
  ADD_ATTR: ['target'],
  FORBID_TAGS: ['style', 'form', 'input', 'button', 'textarea', 'select', 'iframe', 'object', 'embed', 'svg', 'math', 'img', 'video', 'audio', 'picture', 'source'],
  FORBID_ATTR: ['style', 'class', 'id'],
}

type View = 'clean' | 'all' | 'saved' | 'media'

// back is the list as it was left (SavedPages keeps it).
export function PageView({ id, back: list }: { id: string; back: string }) {
  const { data: page, error, reload } = useData(() => savedApi.open(id), [id])
  const [picked, setPicked] = useState<View | null>(null)
  useUsable(page !== null || error !== null)
  useEffect(() => {
    if (!page?.pending) return
    const t = setInterval(() => { if (!document.hidden) void reload() }, 8_000)
    return () => clearInterval(t)
  }, [page?.pending, reload])

  const back = <IconButton icon="back" label="Saved pages" onClick={() => goBack(list)} />
  if (!page) return <Page title="Saved page" back={back}>{error ? <NotNow error={error} retry={reload} /> : <Loading />}</Page>

  const views: [View, string][] = []
  if (page.clean) views.push(['clean', 'Text'])
  if (page.all) views.push(['all', page.clean ? 'All text' : 'Text'])
  if (page.saved.length) views.push(['saved', 'As saved'])
  if (page.media.length) views.push(['media', page.media.every((m) => m.kind === 'audio') ? 'Sound' : 'Video'])
  const view = picked ?? ((page.text || views[0]?.[0]) as View | undefined)
  return (
    <Page title={page.title} back={back} action={(
      <span className="saved-links">
        <a className="btn btn-secondary" href={page.url} target="_blank" rel="noopener noreferrer"><Icon name="openInNew" size={18} /><span>Original</span></a>
        <a className="btn btn-secondary" href={page.archive} target="_blank" rel="noopener noreferrer"><Icon name="archive" size={18} /><span>Archive</span></a>
      </span>
    )}>
      <p className="muted saved-from">{[page.host, day(page.savedAt), ...page.tags].join(' · ')}</p>
      {views.length > 1 && (
        <div className="segmented saved-views" role="tablist" aria-label="Show">
          {views.map(([v, name]) => <button key={v} role="tab" aria-selected={view === v} onClick={() => setPicked(v)}>{name}</button>)}
        </div>
      )}
      {!view && <Empty icon="archive" text={page.pending ? 'Still being saved' : 'Nothing was kept of this page'} />}
      {view === 'all' && page.short && <p className="muted saved-short">Showing all the text: the clean version leaves out most of this page.</p>}
      {(view === 'clean' || view === 'all') && <Text key={view} page={page} all={view === 'all'} />}
      {view === 'saved' && <Saved page={page} />}
      {view === 'media' && <Media page={page} />}
    </Page>
  )
}

function Text({ page, all }: { page: OpenPage; all: boolean }) {
  const { data, error, reload } = useData(() => savedApi.text(page.id, all), [page.id, all])
  const box = useRef<HTMLElement>(null)
  // The words selected, as HTML, and whether the dialog is open on them.
  const [words, setWords] = useState('')
  const [saving, setSaving] = useState('')
  useEffect(() => {
    if (box.current && data) box.current.replaceChildren(draw(data))
  }, [data])
  useEffect(() => {
    const changed = () => setWords(selected(box.current))
    document.addEventListener('selectionchange', changed)
    return () => document.removeEventListener('selectionchange', changed)
  }, [])
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  return (
    <>
      <article className="saved-text" ref={box} aria-label={page.title} />
      {data.cut && <p className="muted saved-cut">The rest is in As saved</p>}
      {words && !saving && (
        // Pressing it must not take the selection away first.
        <div className="saved-pick" data-surface="popover" onPointerDown={(e) => e.preventDefault()} onMouseDown={(e) => e.preventDefault()}>
          <Button kind="primary" icon="notes" onClick={() => setSaving(words)}>Save to Notes</Button>
        </div>
      )}
      {saving && <Suspense fallback={null}><ToNotes page={page} html={saving} onClose={() => setSaving('')} /></Suspense>}
    </>
  )
}

// draw makes a page's text into nodes: cleaned HTML, or plain text a line
// a paragraph.
function draw(t: PageText): DocumentFragment {
  if (t.html) return DOMPurify.sanitize(t.html, CLEAN) ?? document.createDocumentFragment()
  const f = document.createDocumentFragment()
  for (const line of (t.text ?? '').split('\n')) {
    if (!line.trim()) continue
    const p = document.createElement('p')
    p.textContent = line.trim()
    f.append(p)
  }
  return f
}

// selected is the HTML of what is selected inside the text, '' for none
// or for a selection that reaches outside it.
function selected(box: HTMLElement | null): string {
  const s = getSelection()
  if (!box || !s || s.rangeCount === 0 || s.isCollapsed || !s.toString().trim()) return ''
  const r = s.getRangeAt(0)
  if (!box.contains(r.commonAncestorContainer)) return ''
  const d = document.createElement('div')
  d.append(r.cloneContents())
  return d.innerHTML
}

const LOOKS: Record<string, string> = { page: 'Page', picture: 'Picture', pdf: 'PDF' }

function Saved({ page }: { page: OpenPage }) {
  const [as, setAs] = useState(page.saved[0])
  const [failed, setFailed] = useState(false)
  const src = copyURL(page.id, as)
  return (
    <>
      {page.saved.length > 1 && (
        <div className="segmented saved-views" role="tablist" aria-label="Saved as">
          {page.saved.map((s) => <button key={s} role="tab" aria-selected={as === s} onClick={() => { setAs(s); setFailed(false) }}>{LOOKS[s]}</button>)}
        </div>
      )}
      {failed ? <p role="status">Cannot show this copy</p>
        : as === 'page' ? <iframe className="saved-frame" src={src} title={page.title} sandbox="" referrerPolicy="no-referrer" />
          : as === 'picture' ? <img className="saved-picture" src={src} alt={page.title} onError={() => setFailed(true)} />
            : <div className="saved-frame saved-pdf"><Suspense fallback={<Loading />}><PdfView key={src} url={src} /></Suspense></div>}
    </>
  )
}

function Media({ page }: { page: OpenPage }) {
  return <div className="saved-media">{page.media.map((m, i) => <Player key={i} src={mediaURL(page.id, i)} file={mediaURL(page.id, i, true)} name={m.name} audio={m.kind === 'audio'} />)}</div>
}

// Player plays one file; a kind this browser does not play is offered as
// the file itself.
function Player({ src, file, name, audio }: { src: string; file: string; name: string; audio: boolean }) {
  const [failed, setFailed] = useState(false)
  const props = { src, controls: true, preload: 'metadata' as const, 'aria-label': name, onError: () => setFailed(true) }
  return (
    <figure>
      {failed ? <p role="status">This browser cannot play it. <a href={file} download={name}>Download</a></p>
        : audio ? <audio {...props} /> : <video {...props} playsInline />}
      <figcaption className="muted">{name}</figcaption>
    </figure>
  )
}
