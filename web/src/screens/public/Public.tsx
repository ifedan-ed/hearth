// A public link's pages (/s/<token>): the password prompt, a shared file,
// a shared folder (browse, view, download, upload where allowed) and an
// upload-only drop folder. The first screen comes with the page
// (Boot.public); everything someone wrote shows as text, never HTML.
import { lazy, Suspense, useEffect, useMemo, useRef, useState, type DragEvent, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useUsable } from '../../lib/usable'
import { useBackCloses } from '../../lib/viewport'
import { Icon } from '../../ui/icons'
import { iconOf, isMarkdown, kindOf, parent } from '../files/paths'
import { isPDF } from '../../modules/pdf'
import { sortItems } from '../files/sorting'
import { sendChunks } from '../files/upload'
import { useRows } from '../../ui/find'
import { Button, ErrorText, Loading } from '../../ui/ui'
import { Brand } from '../Brand'
import { Btn, Notice, Secret, SignedOutPage } from '../signin'
import { resolveIn } from '../files/markdown/refs'
import { base, contentURL } from './links'
import '../../ui/kinds.css'
import './public.css'

const PdfView = lazy(() => import('../files/PdfView'))

// Glyphs the shared icon set lacks, drawn here (stroked, 24px grid).
const glyphs = {
  download: 'M12 3v12M7 10l5 5 5-5M5 21h14',
  folder: 'M3 6a1 1 0 0 1 1-1h5l2 2h9a1 1 0 0 1 1 1v10a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1z',
  file: 'M14 3H6a1 1 0 0 0-1 1v16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V8zM14 3v5h5',
  upload: 'M12 21V9M7 14l5-5 5 5M5 3h14',
}
function Glyph({ name, size = 20 }: { name: keyof typeof glyphs; size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
      <path d={glyphs[name]} />
    </svg>
  )
}

// A Talk meeting's page (/meet/<token> or /join/<token>, Boot.public.meeting): its own
// chunk, loaded only for that address.
const Meeting = lazy(() => import('../meet/Meeting'))

// Somebody's own page on an interview day (/interview/<token>,
// Boot.public.interview), likewise.
const MyDay = lazy(() => import('../interviews/MyDay'))
// An applicant's choice of a date (/interview/dates/<token>).
const Dates = lazy(() => import('../interviews/Dates'))

// The page LiveKit's recorder records a call from (/recorder,
// Boot.public.recorder): nobody else opens it.
const Recorder = lazy(() => import('../talk/call/Recorder'))

// The editor loads only when a document is opened in Office.
const LinkEditor = lazy(() => import('../office/LinkEditor'))
// A Typst document's preview, only when a .typ file is shown: the
// visitor's browser compiles it (bounded there: screens/files/typst/
// preview.ts); the server only serves the files, as for any link.
const TypstReadOnly = lazy(() => import('../files/typst/ReadOnly').then((m) => ({ default: m.TypstReadOnly })))
// A notebook's or a section's link shows its notes read-only: its own
// chunk, loaded only for such a link.
const Notebook = lazy(() => import('./Notebook'))
// The Markdown renderer, only when a Markdown file is shown.
const MarkdownDocument = lazy(() => import('../../ui/markdown').then((m) => ({ default: m.MarkdownDocument })))

// inOffice says whether a link's file opens in Office (the server lists
// the extensions for this link).
function inOffice(share: { office: string[] }, name: string): boolean {
  const dot = name.lastIndexOf('.')
  return dot > 0 && share.office.includes(name.slice(dot + 1).toLowerCase())
}

type PublicBoot = Schemas['PublicBoot']
type PublicShare = Schemas['PublicShare']
type PublicItem = Schemas['PublicItem']

export default function Public({ boot }: { boot: PublicBoot }) {
  if (boot.interview && boot.token.startsWith('dates/')) return <Suspense fallback={null}><Dates token={boot.token.slice(6)} /></Suspense>
  if (boot.interview) return <Suspense fallback={null}><MyDay token={boot.token} /></Suspense>
  if (boot.recorder) return <Suspense fallback={null}><Recorder /></Suspense>
  if (boot.meeting) return <Suspense fallback={null}><Meeting token={boot.token} meetings={!!boot.meetings} /></Suspense>
  // A notebook shared with this signed-in visitor directly opens in their
  // own Notes, with that share's rights (the server says where).
  if (boot.notes) return <GoTo href={boot.notes} />
  return <Share boot={boot} />
}

// GoTo leaves the link's page for an address of the app.
function GoTo({ href }: { href: string }) {
  useEffect(() => location.replace(href), [href])
  return null
}

// Share is a shared file's or folder's link.
function Share({ boot }: { boot: PublicBoot }) {
  const [share, setShare] = useState<PublicShare | null>(boot.share ?? null)
  const [needsPassword, setNeedsPassword] = useState(!!boot.needsPassword)
  useUsable()
  useEffect(() => {
    document.title = share ? `${share.name} - Hearth Suite` : 'Hearth Suite'
  }, [share])
  if (boot.error) return <Gone code={boot.error} />
  if (needsPassword || !share) {
    return <Password token={boot.token} onOpen={(s) => { setShare(s); setNeedsPassword(false) }} />
  }
  return (
    <div className="pub">
      <header className="pub-bar">
        <Brand small />
        <span className="pub-owner muted">{share.owner}</span>
      </header>
      <main className="pub-frame">
        <div className={`pub-main${share.notebook ? ' pub-main-wide' : ''}`}>
          {share.dropOnly ? <Drop share={share} />
            : share.notebook ? <Suspense fallback={<Loading />}><Notebook share={share} /></Suspense>
            : share.isDir ? <Folder share={share} /> : <File share={share} />}
        </div>
      </main>
    </div>
  )
}


function Gone({ code }: { code: string }) {
  return (
    <SignedOutPage title={code === 'link_used_up' ? 'No more downloads' : 'Link not found'} />
  )
}

function Password({ token, onOpen }: { token: string; onOpen: (s: PublicShare) => void }) {
  const [pw, setPw] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      onOpen(await api<PublicShare>('POST', `/public/${encodeURIComponent(token)}/unlock`, { password: pw }))
    } catch (err) {
      setError(err)
      setPw('')
    } finally {
      setBusy(false)
    }
  }
  return (
    <SignedOutPage title="Password">
      <form className="sx-form" onSubmit={submit}>
        <Secret label="Password" name="password" autoComplete="off" required autoFocus aria-invalid={error ? true : undefined} value={pw} onChange={(e) => setPw(e.target.value)} />
        <Notice error={error} />
        <Btn kind="primary" type="submit" busy={busy}>Open</Btn>
      </form>
    </SignedOutPage>
  )
}

function size(n: number) {
  if (n < 1024) return `${n} B`
  const u = ['KB', 'MB', 'GB', 'TB']
  let v = n / 1024
  let i = 0
  while (v >= 1024 && i < u.length - 1) { v /= 1024; i++ }
  return `${v.toFixed(v < 10 ? 1 : 0)} ${u[i]}`
}

// Show draws a file inline when the browser can: pictures, video, audio,
// PDF thumbnails, plain text, Markdown formatted (read-only).
// printAt: where a PDF's Print button goes (null: none, the link hides
// downloads).
function Show({ token, item, name, printAt }: { token: string; item: { path: string; mime: string; preview: boolean; size: number }; name: string; printAt: HTMLElement | null }) {
  const src = contentURL(token, item.path)
  const [text, setText] = useState<string | null>(null)
  const [failed, setFailed] = useState(false)
  const markdown = isMarkdown(name)
  const typst = /\.typ$/i.test(name)
  const isText = (item.mime.startsWith('text/') || markdown || typst) && item.size < 512 * 1024
  useEffect(() => {
    setText(null)
    setFailed(false)
    if (!isText) return
    fetch(src, { credentials: 'same-origin' }).then((r) => {
      // A refusal's body is not the file (the link ended meanwhile).
      if (!r.ok) throw new Error(r.statusText)
      return r.text()
    }).then(setText).catch(() => setFailed(true))
  }, [src, isText])
  if (isPDF(name, item.mime)) return <div className="public-pdf"><Suspense fallback={<Loading />}><PdfView key={src} url={src} print={{ into: printAt }} /></Suspense></div>
  if (item.mime.startsWith('image/') && item.mime !== 'image/heic') return <img className="pub-media" src={src} alt={name} />
  if (item.mime.startsWith('video/')) return <video className="pub-media" src={src} controls preload="metadata" />
  if (item.mime.startsWith('audio/')) return <audio src={src} controls preload="metadata" />
  if (isText && failed) return <p className="error-text" role="alert">This file could not be read</p>
  if (isText && markdown && text !== null) return <PublicMarkdown token={token} path={item.path} text={text} />
  if (isText && typst && text !== null) {
    // A file shared on its own reaches nothing beside it.
    const source = { prefix: `${base(token)}/content?path=`, folder: item.path === '/' ? null : parent(item.path) }
    return <Suspense fallback={<Loading />}><TypstReadOnly name={name} text={text} source={source} /></Suspense>
  }
  if (isText) return text === null ? <Loading /> : <pre className="pub-text">{text}</pre>
  if (item.preview) {
    return <img className="pub-media pub-thumb" src={`${base(token)}/preview?path=${encodeURIComponent(item.path)}&w=1024&h=1024`} alt={name} />
  }
  return <div className="pub-icon"><Glyph name="file" size={48} /></div>
}

// PublicMarkdown draws a shared Markdown file. In a shared folder its
// pictures are read from the folder through the link; a file shared alone
// reaches nothing beside it. Links to other files stay text (a visitor
// has no Files to open them in).
function PublicMarkdown({ token, path, text }: { token: string; path: string; text: string }) {
  const image = useMemo(() => (ref: string) => {
    if (path === '/') return null
    const p = resolveIn(parent(path), ref)
    return p ? contentURL(token, p) : null
  }, [token, path])
  const link = useMemo(() => () => null, [])
  return (
    <Suspense fallback={<Loading />}>
      <div className="pub-md"><MarkdownDocument text={text} top={1} image={image} link={link} /></div>
    </Suspense>
  )
}

function File({ share }: { share: PublicShare }) {
  const [editing, setEditing] = useState(false)
  const [printAt, setPrintAt] = useState<HTMLElement | null>(null)
  const office = inOffice(share, share.name)
  return (
    <section className="pub-file">
      {editing && <Suspense fallback={null}><LinkEditor token={share.token} path="/" name={share.name} editable={share.officeEdit} onClose={() => setEditing(false)} /></Suspense>}
      <h1 className="pub-title">{share.name}</h1>
      <p className="muted">{size(share.size)}</p>
      {share.note && <p className="pub-note">{share.note}</p>}
      <div className="pub-stage"><Show token={share.token} item={{ path: '/', mime: share.mime, preview: share.preview, size: share.size }} name={share.name} printAt={printAt} /></div>
      {office && <Button kind="primary" className="pub-download" onClick={() => setEditing(true)}>{share.officeEdit ? 'Open to edit' : 'Open'}</Button>}
      {!share.hideDownload && (
        <a className={`btn ${office ? '' : 'btn-primary '}pub-download`} href={contentURL(share.token, '/', true)} download>
          <Glyph name="download" size={18} /><span>Download</span>
        </a>
      )}
      {!share.hideDownload && <span ref={setPrintAt} />}
    </section>
  )
}

// inOrder: as Files lists a folder, folders first and note 2 before note 10.
const inOrder = (items: PublicItem[]) => sortItems(items, 'name', true)

function Folder({ share }: { share: PublicShare }) {
  const [path, setPath] = useState('/')
  const [items, setItems] = useState<PublicItem[]>(() => inOrder(share.items))
  const [open, setOpen] = useState<PublicItem | null>(null)
  const [editing, setEditing] = useState<PublicItem | null>(null)
  const [printAt, setPrintAt] = useState<HTMLElement | null>(null)
  const [error, setError] = useState<unknown>(null)
  const load = async (p: string) => {
    try {
      const r = await api<Schemas['PublicListOutputBody']>('GET', `/public/${encodeURIComponent(share.token)}/list?path=${encodeURIComponent(p)}`)
      setItems(inOrder(r.items))
      setPath(p)
      pages.go(1)
      photos.go(1)
      setError(null)
    } catch (e) {
      setError(e)
    }
  }
  // Back closes the open file, then goes up a folder, before it leaves.
  useBackCloses(path !== '/', () => { void load(parent(path)); return parent(path) === '/' }, true)
  useBackCloses(!!open, () => setOpen(null), true)
  const crumbs = path.split('/').filter(Boolean)
  // A folder that is mostly pictures shows them as pictures, under what
  // else it holds.
  const pictures = items.filter((it) => it.preview && kindOf(it.mime) === 'image')
  const gallery = pictures.length > 1 && pictures.length * 2 >= items.filter((it) => !it.isDir).length
  const rows = gallery ? items.filter((it) => !pictures.includes(it)) : items
  const pages = useRows(rows, (it) => it.name, 'Search this folder', { own: true, of: path })
  const photos = useRows(pictures, () => '', '', { own: true, of: path })
  // The folder on screen: an upload that ends reads it again only when it
  // is still the one it went to.
  const shown = useRef(path)
  shown.current = path
  const at = open ? pictures.findIndex((it) => it.path === open.path) : -1
  useEffect(() => {
    if (!open) return
    const key = (e: KeyboardEvent) => {
      const to = e.key === 'ArrowLeft' ? -1 : e.key === 'ArrowRight' ? 1 : 0
      if (e.key === 'Escape') setOpen(null)
      else if (to && at >= 0 && pictures[at + to]) setOpen(pictures[at + to])
    }
    addEventListener('keydown', key)
    return () => removeEventListener('keydown', key)
  })
  return (
    <section className="pub-folder">
      <div className="pub-head">
        <nav className="pub-crumbs" aria-label="Folder">
          <button onClick={() => void load('/')}>{share.name}</button>
          {crumbs.map((c, i) => (
            <span key={i}><span className="muted">/</span><button onClick={() => void load('/' + crumbs.slice(0, i + 1).join('/'))}>{c}</button></span>
          ))}
        </nav>
        <div className="pub-actions">
          {share.canUpload && <Uploader share={share} dir={path} onDone={() => { if (shown.current === path) void load(path) }} compact />}
          {!share.hideDownload && (
            <a className="btn" href={`${base(share.token)}/zip?path=${encodeURIComponent(path)}`} download><span>Download all</span></a>
          )}
        </div>
      </div>
      {share.note && path === '/' && <p className="pub-note">{share.note}</p>}
      <ErrorText error={error} />
      {items.length === 0 ? <p className="muted pub-empty">Empty</p> : rows.length > 0 && (
        <>{pages.find}<ul className="list pub-list">
          {pages.rows.map((it) => (
            <li key={it.path}>
              <button className="list-main" onClick={() => (it.isDir ? void load(it.path) : inOffice(share, it.name) ? setEditing(it) : setOpen(it))}>
                <span className={`list-icon ${kindOf(it.mime, it.isDir)}`}>
                  <ListIcon token={share.token} item={it} />
                </span>
                <span className="list-text">
                  <span className="list-title">{it.name}</span>
                  <span className="muted">{it.isDir ? 'Folder' : size(it.size)}</span>
                </span>
              </button>
              {!it.isDir && !share.hideDownload && (
                <a className="icon-btn" href={contentURL(share.token, it.path, true)} download aria-label={`Download ${it.name}`} title="Download">
                  <Glyph name="download" />
                </a>
              )}
            </li>
          ))}
        </ul>{pages.pager}</>
      )}
      {gallery && (<>
        <ul className="pub-gallery" aria-label="Pictures">
          {photos.rows.map((it) => (
            <li key={it.path}><button onClick={() => setOpen(it)} aria-label={it.name} title={it.name}>
              <img src={`${base(share.token)}/preview?path=${encodeURIComponent(it.path)}&w=512&h=512`} alt="" loading="lazy" decoding="async" />
            </button></li>
          ))}
        </ul>
        {photos.pager}
      </>)}
      {editing && <Suspense fallback={null}><LinkEditor token={share.token} path={editing.path} name={editing.name} editable={share.officeEdit} onClose={() => setEditing(null)} /></Suspense>}
      {open && (
        <div className="pub-viewer" role="dialog" aria-label={open.name}>
          <div className="pub-viewer-bar">
            <span className="pub-viewer-name">{open.name}</span>
            {at >= 0 && pictures.length > 1 && <>
              <button className="icon-btn" aria-label="Previous" disabled={at === 0} onClick={() => setOpen(pictures[at - 1])}><Icon name="chevronLeft" /></button>
              <button className="icon-btn" aria-label="Next" disabled={at === pictures.length - 1} onClick={() => setOpen(pictures[at + 1])}><Icon name="chevron" /></button>
            </>}
            {!share.hideDownload && <span ref={setPrintAt} />}
            {!share.hideDownload && <a className="btn" href={contentURL(share.token, open.path, true)} download>Download</a>}
            <button className="icon-btn" aria-label="Close" onClick={() => setOpen(null)}><Icon name="x" /></button>
          </div>
          <div className="pub-viewer-body"><Show token={share.token} item={open} name={open.name} printAt={printAt} /></div>
        </div>
      )}
    </section>
  )
}

function Drop({ share }: { share: PublicShare }) {
  return (
    <section className="pub-drop">
      <h1 className="pub-title">{share.name}</h1>
      {share.note && <p className="pub-note">{share.note}</p>}
      <Uploader share={share} dir="/" onDone={() => {}} />
    </section>
  )
}

type Job = { id: number; name: string; done: number; total: number; state: 'sending' | 'done' | 'failed' }

// AT_ONCE files of one drop go up together.
const AT_ONCE = 4

// sendFile uploads one file through the link, in chunks as the signed-in
// uploader sends them (files/upload.ts: a few at a time, sized by the
// line's speed, each saying where it goes, a failed one sent again). The
// server names the upload, so it lasts as long as this page.
async function sendFile(token: string, dir: string, file: File, progress: (n: number) => void) {
  const t = encodeURIComponent(token)
  const up = await api<{ id: string; path: string }>('POST', `/public/${t}/uploads?inPlace=true`, { name: file.name, dir, size: file.size })
  if (file.size > 0) {
    await sendChunks(file, { cuts: [], have: [], url: (c) => `/api/v1/public/${t}/uploads/${up.id}/${c.n}?offset=${c.start}` },
      { signal: new AbortController().signal, onProgress: progress })
  }
  await api('POST', `/public/${t}/uploads/${up.id}/finish`, { size: file.size })
}

function Uploader({ share, dir, onDone, compact }: { share: PublicShare; dir: string; onDone: () => void; compact?: boolean }) {
  const [jobs, setJobs] = useState<Job[]>([])
  const [over, setOver] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const counter = useRef(0)
  const failed = jobs.filter((j) => j.state === 'failed').length
  const send = async (files: FileList | File[]) => {
    const list = Array.from(files)
    const added = list.map((f) => ({ id: ++counter.current, name: f.name, done: 0, total: f.size, state: 'sending' as const }))
    setJobs((js) => [...added, ...js])
    // AT_ONCE senders take the files in turn.
    let next = 0
    const sender = async () => {
      while (next < list.length) {
        const i = next++
        const id = added[i].id
        const patch = (p: Partial<Job>) => setJobs((js) => js.map((j) => (j.id === id ? { ...j, ...p } : j)))
        try {
          await sendFile(share.token, dir, list[i], (n) => patch({ done: n }))
          patch({ state: 'done', done: list[i].size })
        } catch {
          patch({ state: 'failed' })
        }
      }
    }
    await Promise.all(Array.from({ length: Math.min(AT_ONCE, list.length) }, sender))
    onDone()
  }
  const drop = (e: DragEvent) => {
    e.preventDefault()
    setOver(false)
    if (e.dataTransfer.files.length) void send(e.dataTransfer.files)
  }
  const picker = <input ref={input} type="file" multiple hidden onChange={(e) => { if (e.target.files) void send(e.target.files); e.target.value = '' }} />
  if (compact) {
    return (
      <>
        {picker}
        <button className="btn" onClick={() => input.current?.click()}><Glyph name="upload" size={18} /><span>Upload</span></button>
        {jobs.length > 0 && <span className="muted pub-progress">{jobs.filter((j) => j.state === 'done').length}/{jobs.length}{failed > 0 && `, ${failed} failed`}</span>}
      </>
    )
  }
  return (
    <div className="pub-uploader">
      {picker}
      <div className={`pub-dropzone${over ? ' over' : ''}`} onDragOver={(e) => { e.preventDefault(); setOver(true) }}
        onDragLeave={() => setOver(false)} onDrop={drop} onClick={() => input.current?.click()} role="button" tabIndex={0}
        aria-label="Choose files" onKeyDown={(e) => { if (e.key === 'Enter' || e.key === ' ') input.current?.click() }}>
        <Glyph name="upload" size={32} />
        <span>Choose files</span>
      </div>
      {jobs.length > 0 && (
        <ul className="list compact pub-jobs" aria-label="Uploads">
          {jobs.map((j) => (
            <li key={j.id}>
              <span className="list-main"><span className="list-text">
                <span className="list-title">{j.name}</span>
                {j.state === 'sending' && <progress max={j.total || 1} value={j.done} aria-label={`${j.name} uploaded`} />}
              </span></span>
              <span className={`badge ${j.state === 'done' ? 'badge-ok' : j.state === 'failed' ? 'badge-warn' : ''}`}>
                {j.state === 'done' ? 'Done' : j.state === 'failed' ? 'Failed' : `${Math.round((j.done / (j.total || 1)) * 100)}%`}
              </span>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

// ListIcon is a row's thumbnail, or its type's icon when there is none or
// the thumbnail fails to load. Page previews keep the top of the page.
function ListIcon({ token, item }: { token: string; item: { path: string; mime: string; preview: boolean; isDir: boolean } }) {
  const [failed, setFailed] = useState(false)
  if (item.preview && !failed) {
    return <img className={`k-${kindOf(item.mime)}`} src={`${base(token)}/preview?path=${encodeURIComponent(item.path)}&w=64&h=64`}
      alt="" width={36} height={36} onError={() => setFailed(true)} />
  }
  return <Icon name={iconOf(item.mime, item.isDir)} />
}
