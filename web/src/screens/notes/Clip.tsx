// The web clipper's tab. The bookmarklet (Settings, Notes) opens
// /notes/clip with the page's address, title and HTML in the address's
// fragment, which never reaches a server; this tab sends it to Hearth
// with the person's own session, into the section they pick. The
// fragment is cleared at once, so a reload does not clip twice.
import { useEffect, useMemo, useState } from 'react'
import { ApiError } from '../../api/client'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Button, ErrorText, Field, Loading } from '../../ui/ui'
import { lastSection, napi, rememberSection, type Notebook } from './napi'

type Clip = { u: string; t: string; h: string; s: boolean }

function readClip(): Clip | null {
  try {
    const raw = decodeURIComponent(location.hash.slice(1))
    if (!raw) return null
    const c = JSON.parse(raw) as Partial<Clip>
    return { u: String(c.u ?? ''), t: String(c.t ?? ''), h: String(c.h ?? ''), s: !!c.s }
  } catch {
    return null
  }
}

// bookmarklet is the clipper's code for a bookmark, for this Hearth.
export function bookmarklet(origin: string): string {
  const js = `(()=>{const s=getSelection(),d=document.createElement('div');let sel=false;` +
    `if(s&&s.rangeCount&&!s.isCollapsed){sel=true;for(let i=0;i<s.rangeCount;i++)d.appendChild(s.getRangeAt(i).cloneContents())}` +
    `else d.appendChild((document.querySelector('article,main,[role=main]')||document.body).cloneNode(true));` +
    `let h=d.innerHTML;if(h.length>1500000)h=h.slice(0,1500000);` +
    `window.open(${JSON.stringify(origin + '/notes/clip')}+'#'+encodeURIComponent(JSON.stringify({u:location.href,t:document.title,h:h,s:sel})),'_blank')})()`
  return 'javascript:' + js
}

export function ClipScreen() {
  const [clip] = useState(readClip)
  const [books, setBooks] = useState<Notebook[] | null>(null)
  const [section, setSection] = useState(0)
  const [title, setTitle] = useState(clip?.t ?? '')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    document.title = 'Clip to Notes - Hearth Suite'
    if (location.hash) history.replaceState(history.state, '', location.pathname)
    napi.notebooks().then((b) => {
      setBooks(b)
      const all = b.filter((x) => x.canEdit).flatMap((x) => x.sections)
      // The section last used, else one's own default folder (made when
      // missing, as for a new page): never someone else's notebook that
      // happens to come first.
      const pick = all.find((s) => s.id === lastSection())?.id ?? all.find((s) => s.default)?.id
      if (pick) setSection(pick)
      else napi.defaultFolder().then((d) => napi.notebooks().then((list) => { setBooks(list); setSection(d.sectionId) }), setError)
    }, setError)
  }, [])
  useUsable(books !== null)
  const words = useMemo(() => {
    if (!clip) return 0
    return clip.h.replace(/<[^>]*>/g, ' ').split(/\s+/).filter(Boolean).length
  }, [clip])

  const save = async () => {
    if (!clip || !section) return
    setBusy(true)
    setError(null)
    try {
      const id = await napi.clip({ sectionId: section, url: clip.u, title: title.trim(), html: clip.h, selection: clip.s })
      rememberSection(section)
      navigate(`/notes/p/${id}`, true)
    } catch (e) {
      setError(e)
      setBusy(false)
    }
  }

  return (
    <div className="note-clip">
      <h1>Clip to Notes</h1>
      {!clip ? (
        <p>Nothing to clip. Use the clipper from your bookmarks on the page to clip.</p>
      ) : books === null ? <Loading /> : (
        <div className="stack">
          <Field label="Title" value={title} onChange={(e) => setTitle(e.target.value)} maxLength={200} />
          <p className="muted note-clip-from">{clip.s ? 'Selection' : 'Page'} from {safeHost(clip.u)} · {words} words</p>
          <label className="field">
            <span>Section</span>
            <select value={section} onChange={(e) => setSection(Number(e.target.value))} aria-label="Section">
              {books.filter((b) => b.canEdit).map((b) => (
                <optgroup key={b.id} label={b.name}>
                  {b.sections.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
                </optgroup>
              ))}
            </select>
          </label>
          <ErrorText error={error instanceof ApiError ? error : error ? new Error('The page could not be clipped') : null} />
          <div className="actions">
            <Button onClick={() => window.close()}>Cancel</Button>
            <Button kind="primary" busy={busy} disabled={!section} onClick={() => void save()}>Save to Notes</Button>
          </div>
        </div>
      )}
    </div>
  )
}

function safeHost(u: string): string {
  try {
    return new URL(u).host
  } catch {
    return 'the page'
  }
}
