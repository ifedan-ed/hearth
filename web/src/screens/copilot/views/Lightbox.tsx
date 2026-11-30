// The Copilot's picture viewer: a picture in a chat (a figure, a made or
// changed picture, an attached picture, a drawing) opened over the whole
// screen, fitted to it, with its full size a press away (pinch on a
// phone), Download, Open in a new tab (the picture at its own address,
// served by Hearth with its own type and, for SVG, the sandboxing every
// file gets), Save to Files for a picture of the person's own chat, and
// Close (Escape, or the back gesture's Escape on a phone keyboard).
//
// Its own chunk: showPicture is imported when a picture is first
// pressed, so a chat's first-use code does not carry it.
import { useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { api, ApiError } from '../../../api/client'
import { Icon } from '../../../ui/icons'
import { IconButton, toast } from '../../../ui/ui'
import { capi, type ChatAttachment } from '../capi'
import './lightbox.css'

/** Shown is a picture to open. */
export type Shown = {
  // src draws it; open is its own address for a new tab ("" when it has
  // none, as a drawing kept only in the chat); download saves it to the
  // device ("" none).
  src: string
  open: string
  download: string
  title: string
  // saveKey is a picture of the person's own chat that Save to Files
  // writes into their files (POST /copilot/pictures/{key}/save).
  saveKey?: string
}

let host: HTMLDivElement | null = null

/** showAttached opens an attached picture, at the largest preview
 * Hearth makes (the file itself is in Files, where it is downloaded). */
export function showAttached(f: ChatAttachment) {
  const big = capi.preview(f.id, 2048)
  showPicture({ src: big, open: big, download: '', title: f.name })
}

/** showPicture opens the viewer over the page. */
export function showPicture(s: Shown) {
  host ??= document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  // Focus goes back where it was on close, without scrolling the chat
  // there (that would stop it following a new answer at its end).
  const back = document.activeElement as HTMLElement | null
  root.render(<Lightbox s={s} onClose={() => { root.unmount(); back?.focus({ preventScroll: true }) }} />)
}

function Lightbox({ s, onClose }: { s: Shown; onClose: () => void }) {
  const [full, setFull] = useState(false)
  const [saving, setSaving] = useState(false)
  useEffect(() => {
    // Escape is the viewer's alone while it is open: caught before the
    // chat's own keys see it (which would leave the chat).
    const k = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.preventDefault()
      e.stopPropagation()
      onClose()
    }
    // The page behind is not locked from scrolling: the viewer covers it,
    // and changing the body's overflow moved the chat off its end (a
    // scroll bar going and coming), so it stopped following new answers.
    addEventListener('keydown', k, true)
    return () => removeEventListener('keydown', k, true)
  }, [onClose])
  const save = async () => {
    setSaving(true)
    try {
      const n = await api<{ path: string }>('POST', `/copilot/pictures/${encodeURIComponent(s.saveKey!)}/save`)
      toast('Saved as ' + n.path)
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Not saved')
    } finally {
      setSaving(false)
    }
  }
  return (
    <div className="cp-lightbox" role="dialog" aria-modal="true" aria-label={s.title}>
      <div className="cp-lightbox-bar">
        <IconButton icon="x" label="Close" onClick={onClose} autoFocus />
        <span className="cp-lightbox-name">{s.title}</span>
        <IconButton icon={full ? 'zoomOut' : 'zoomIn'} label={full ? 'Fit' : 'Full size'} onClick={() => setFull(!full)} />
        {s.saveKey && <IconButton icon="save" label="Save to Files" disabled={saving} onClick={() => void save()} />}
        {s.download && <a className="icon-btn" href={s.download} download aria-label="Download" title="Download"><Icon name="download" /></a>}
        {s.open && <a className="icon-btn" href={s.open} target="_blank" rel="noopener noreferrer" aria-label="Open in new tab" title="Open in new tab"><Icon name="openInNew" /></a>}
      </div>
      <div className={`cp-lightbox-stage${full ? ' cp-lightbox-full' : ''}`} onClick={(e) => { if (e.target === e.currentTarget) onClose() }}>
        <img src={s.src} alt={s.title} onClick={() => setFull(!full)} />
      </div>
    </div>
  )
}
