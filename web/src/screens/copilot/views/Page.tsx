// An interactive page the Copilot made (make_page, edit_page), in the
// chat: the card under the step's line, with the page working in a
// sandboxed frame (PageFrame, files/Viewer.tsx; the server serves it with
// internal/htmlpage's policy), and Show in Files (it was delivered as a
// file, tools/pages), Open (the page alone, in a tab: framed there too,
// htmlpage.Alone) and Download. A page kept in the chat only (the person
// keeps the Copilot out of Files) has Save to Files instead; a chat
// shared by link shows the page to others, never saves it for them. Its own chunk, loaded when a chat first
// shows a page.
import { useState } from 'react'
import { api } from '../../../api/client'
import { PageFrame } from '../../files/Viewer'
import type { ToolStep } from '../capi'
import type { StepViewProps } from './registry'
import './presentation.css'
import './page.css'

/** PageView is the data the server sends (tools/pages View). */
type PageView = { id: number; key: string; title: string; size: number; file?: number; path?: string }

/** shared: the chat is someone else's, shown by its link. */
function shared(): boolean {
  return location.pathname.startsWith('/copilot/shared/')
}

export default function Page({ step }: StepViewProps) {
  const v = (step as ToolStep & { view: PageView }).view
  const src = `/api/v1/copilot/pages/${encodeURIComponent(v.key)}`
  const [saving, setSaving] = useState(false)
  const [saved, setSaved] = useState<{ id: number; path: string } | null>(v.file ? { id: v.file, path: v.path ?? '' } : null)
  const [err, setErr] = useState('')
  const save = async () => {
    setSaving(true)
    setErr('')
    try {
      setSaved(await api<{ id: number; path: string }>('POST', `/copilot/pages/${encodeURIComponent(v.key)}/save`, {}))
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Could not save')
    } finally {
      setSaving(false)
    }
  }
  return (
    <section className="cp-deck cp-page" data-surface="card" aria-label={`Page: ${v.title}`}>
      <header className="cp-deck-head">
        <h3 className="cp-deck-title">{v.title}</h3>
        {saved?.path && <p className="cp-deck-line">{saved.path}</p>}
      </header>
      <PageFrame src={src} title={v.title} className="cp-page-frame" />
      <div className="cp-deck-actions">
        {!shared() && (saved ? (
          <a className="btn btn-primary" href={`/files/id/${saved.id}`}>Show in Files</a>
        ) : (
          <button type="button" className="btn btn-primary" onClick={save} disabled={saving} aria-busy={saving || undefined}>Save to Files</button>
        ))}
        <a className="btn btn-secondary" href={src + '?alone=true'} target="_blank" rel="noopener noreferrer">Open</a>
        <a className="btn btn-secondary" href={src + '?download=true'} download>Download</a>
        {err && <span className="cp-deck-line" data-failed>{err}</span>}
      </div>
    </section>
  )
}
