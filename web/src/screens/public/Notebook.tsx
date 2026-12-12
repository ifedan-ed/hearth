// A notebook's (or a section's) public link: its notes to read, laid out
// as Notes lays them out, never as the folder of .md files it is stored
// as. The sections and their pages on the left (Notes' order, subpages
// indented), the open page beside them, drawn from its Markdown. On a
// phone one of the two shows at a time: the list, or the page with a way
// back to it. View only: a link to a notebook gives no more (the
// server's rule, shares/notebooklinks.go).
//
// The open page is in the address's #fragment, so a page can be linked
// to and the browser's Back returns to the list on a phone.
import { lazy, Suspense, useEffect, useMemo, useState } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { usePhone } from '../../lib/media'
import { Icon } from '../../ui/icons'
import { ErrorText, Loading } from '../../ui/ui'
import { resolveIn } from '../files/markdown/refs'
import { parent } from '../files/paths'
import { base, contentURL } from './links'
import './notebook.css'

const MarkdownDocument = lazy(() => import('../../ui/markdown').then((m) => ({ default: m.MarkdownDocument })))

type Outline = Schemas['LinkOutline']
type LinkPage = Schemas['LinkPage']

// The page open, from the address's fragment ("" for none).
const fromHash = () => {
  try {
    return decodeURIComponent(location.hash.slice(1))
  } catch {
    return ''
  }
}

export default function Notebook({ share }: { share: Schemas['PublicShare'] }) {
  const [outline, setOutline] = useState<Outline | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [open, setOpen] = useState(fromHash)
  const phone = usePhone()
  useEffect(() => {
    api<Outline>('GET', `/public/${encodeURIComponent(share.token)}/notebook`).then(setOutline, setError)
  }, [share.token])
  useEffect(() => {
    const f = () => setOpen(fromHash())
    addEventListener('hashchange', f)
    return () => removeEventListener('hashchange', f)
  }, [])
  const pages = useMemo(() => outline?.sections.flatMap((s) => s.pages) ?? [], [outline])
  // On a computer a page is always open: the one asked for, else the first.
  const shown = pages.find((p) => p.path === open) ?? (phone ? undefined : pages[0])
  // A page picked here is a step in the browser's history: Back (the
  // button or the browser's) returns to the list. One opened by its
  // address leaves the address as it came.
  const [stepped, setStepped] = useState(false)
  const pick = (p: LinkPage) => {
    setStepped(true)
    location.hash = encodeURIComponent(p.path)
  }
  const back = () => {
    if (stepped) {
      history.back()
      return
    }
    history.replaceState(history.state, '', location.pathname + location.search)
    setOpen('')
  }
  const single = share.notebook === 'section'
  const list = (
    <nav className="pub-nb-nav" aria-label={single ? 'Pages' : 'Sections and pages'}>
      {outline?.sections.map((s) => (
        <section key={s.name} className="pub-nb-section" aria-label={s.name}>
          {!single && (
            <h2 className="pub-nb-section-name">
              <span className="pub-nb-tab" style={{ background: s.color || 'var(--accent)' }} />{s.name}
            </h2>
          )}
          {s.pages.length === 0 ? <p className="muted pub-nb-none">No pages</p> : (
            <ul>
              {s.pages.map((p) => (
                <li key={p.path}>
                  <button type="button" className="pub-nb-page-row" style={{ ['--level' as string]: Math.min(p.level, 4) }}
                    aria-current={shown?.path === p.path ? 'page' : undefined} onClick={() => pick(p)}>
                    <Icon name="doc" size={18} /><span>{p.title}</span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </section>
      ))}
    </nav>
  )
  return (
    <section className={`pub-nb${shown ? ' has-page' : ''}`}>
      <div className="pub-head">
        <h1 className="pub-title pub-nb-title"><Icon name="notebook" size={24} /><span>{share.name}</span></h1>
        {!share.hideDownload && (
          <div className="pub-actions">
            <a className="btn" href={`${base(share.token)}/zip?path=%2F`} download><span>Download all</span></a>
          </div>
        )}
      </div>
      {share.note && <p className="pub-note">{share.note}</p>}
      <ErrorText error={error} />
      {outline === null ? (error ? null : <Loading />) : pages.length === 0 ? <p className="muted pub-empty">No pages yet</p> : (
        <div className="pub-nb-body">
          {(!phone || !shown) && list}
          {shown && <PageView token={share.token} page={shown} onBack={phone ? back : undefined} />}
        </div>
      )}
    </section>
  )
}

// stripFront drops a page's front matter (Hearth's id, dates and order:
// docs/notes-syntax/README.md, "Front matter"), which is not its text.
function stripFront(text: string): string {
  const m = /^﻿?---\r?\n[\s\S]*?\r?\n---[ \t]*(\r?\n|$)/.exec(text)
  return m ? text.slice(m[0].length) : text.replace(/^﻿/, '')
}

// PageView is one page: its title and its text drawn from Markdown, its
// pictures (a section's _resources, ink drawings) read through the link.
function PageView({ token, page, onBack }: { token: string; page: LinkPage; onBack?: () => void }) {
  const [text, setText] = useState<string | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    let live = true
    setText(null)
    setError(null)
    fetch(contentURL(token, page.path), { credentials: 'same-origin' })
      .then((r) => (r.ok ? r.text() : Promise.reject(new ApiError(r.status, 'page', 'The page could not be read'))))
      .then((t) => { if (live) setText(stripFront(t)) }, (e) => { if (live) setError(e) })
    return () => { live = false }
  }, [token, page.path])
  useEffect(() => { document.querySelector('.pub-nb-page')?.scrollIntoView({ block: 'nearest' }) }, [page.path])
  const image = useMemo(() => (ref: string) => {
    const p = resolveIn(parent(page.path), ref)
    return p ? contentURL(token, p) : null
  }, [token, page.path])
  const link = useMemo(() => () => null, [])
  return (
    <article className="pub-nb-page" aria-label={page.title}>
      <div className="pub-nb-page-head">
        {onBack && <button type="button" className="icon-btn" aria-label="Back to the pages" onClick={onBack}><Icon name="back" /></button>}
        <h2>{page.title}</h2>
      </div>
      <ErrorText error={error} />
      {text === null ? (error ? null : <Loading />) : (
        <Suspense fallback={<Loading />}>
          <MarkdownDocument className="pub-nb-text" text={text} top={2} image={image} link={link} />
        </Suspense>
      )}
    </article>
  )
}
