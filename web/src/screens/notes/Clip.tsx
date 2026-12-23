// The web clipper's tab. The bookmarklet (Settings, Notes) opens
// /notes/clip with the page's address, title and HTML in the address's
// fragment, which never reaches a server; this tab sends it to Hearth
// with the person's own session, into the section they pick. The
// fragment is cleared at once, so a reload does not clip twice.
import { lazy, Suspense, useEffect, useMemo, useState } from 'react'
import { api, ApiError } from '../../api/client'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Button, ErrorText, Field, Loading } from '../../ui/ui'
import { rememberSection } from './napi'
import { SectionSelect, useSections } from './SectionSelect'

// Save to archive (Saved pages), for a person with an archive connected.
const ToArchive = lazy(() => import('../saved/ToArchive'))

// x: the page was too long, and its end is left out (bookmarklet.ts).
type Clip = { u: string; t: string; h: string; s: boolean; x: boolean }

function readClip(): Clip | null {
  try {
    const raw = decodeURIComponent(location.hash.slice(1))
    if (!raw) return null
    const c = JSON.parse(raw) as Partial<Clip>
    return { u: String(c.u ?? ''), t: String(c.t ?? ''), h: String(c.h ?? ''), s: !!c.s, x: !!c.x }
  } catch {
    return null
  }
}

export function ClipScreen() {
  const [clip] = useState(readClip)
  const [title, setTitle] = useState(clip?.t ?? '')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const { books, section, setSection } = useSections(setError)
  useEffect(() => {
    document.title = 'Clip to Notes - Hearth Suite'
    if (location.hash) history.replaceState(history.state, '', location.pathname)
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
      const { id } = await api<{ id: string }>('POST', '/notes/clip', { sectionId: section, url: clip.u, title: title.trim(), html: clip.h, selection: clip.s, shortened: clip.x })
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
          {clip.x && <p role="status">The page is too long for the clipper: its end is left out. Save a web page, in Notes, takes it whole.</p>}
          <SectionSelect books={books} section={section} setSection={setSection} />
          <ErrorText error={error instanceof ApiError ? error : error ? new Error('The page could not be clipped') : null} />
          <div className="actions">
            <Button onClick={() => window.close()}>Cancel</Button>
            {clip.u && <Suspense fallback={null}><ToArchive url={clip.u} /></Suspense>}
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
