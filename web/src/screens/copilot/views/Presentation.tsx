// A presentation the Copilot makes (make_presentation), in the chat: the
// card under the step's line (Step.tsx). It shows the outline as its lines
// arrive, each slide's picture in its place as the slide is written, a
// progress line, and, once made, Save (into Files: the presentation is the
// chat's until then), Download and the theme; after a save, Open in Office
// (Show in Files on a server without it)
// (a change after it, in the chat or another theme, offers Save again).
//
// The card follows the job on the live event stream (copilot_presentation,
// the whole view each time); a reload or a second tab reads the view once
// (GET /copilot/presentations/{key}) and carries on with the events. Slide
// pictures are SVGs drawn by the server from the slides as written, shown
// as images (never inlined), addressed by their version so a redrawn slide
// is fetched again.
//
// Its own chunk with the viewer (PresentationViewer.tsx), loaded when a
// chat first shows a presentation.
import { currentBoot } from '../../../lib/boot'
import { lazy, Suspense, useEffect, useState } from 'react'
import { api, ApiError } from '../../../api/client'
import { on, onCatchUp } from '../../../lib/events'
import type { ToolStep } from '../capi'
import type { StepViewProps } from './registry'
import './presentation.css'

const Viewer = lazy(() => import('./PresentationViewer'))

/** SlideState is one slide's place (copilot.SlideState). */
export type SlideState = {
  ready: boolean
  trimmed?: boolean
  failed?: boolean
  sources?: boolean
  version?: string
  notes?: string
  /** How a picture slide's picture stands, while it is not in. */
  picture?: 'pending' | 'failed'
}

/** PresentationView is the server's view of a presentation (copilot.PresentationView). */
export type PresentationView = {
  key: string
  status: 'building' | 'done' | 'failed'
  title: string
  subtitle?: string
  theme: string
  error?: string
  note?: string
  outline: { kind: string; title: string }[]
  slides: SlideState[]
  saved?: number
  mine: boolean
  themes: { id: string; name: string }[]
}

/** slideSrc is where slide n (from 1) is drawn, by its version. */
export function slideSrc(key: string, n: number, s: SlideState): string {
  return `/api/v1/copilot/presentations/${encodeURIComponent(key)}/slides/${n}?v=${encodeURIComponent(s.version ?? '')}`
}

/** progress is the card's one line of state. */
function progress(v: PresentationView): string {
  const total = v.outline.length
  const written = v.slides.filter((s) => s.ready && !s.sources).length
  const count = (n: number, one: string, many: string) => (n === 1 ? one : many.replace('#', String(n)))
  const making = v.slides.filter((s) => s.picture === 'pending').length
  const lost = v.slides.filter((s) => s.picture === 'failed').length
  if (v.status === 'failed') return v.error || 'Could not be made'
  if (v.status === 'done') {
    const cut = v.slides.filter((s) => s.trimmed).length
    const plain = v.slides.filter((s) => s.failed).length
    const notes = [
      v.note ?? '',
      cut ? `${cut} shortened to fit` : '',
      plain ? `${plain} not written` : '',
      lost ? count(lost, '1 picture could not be made', '# pictures could not be made') : '',
    ].filter(Boolean)
    return [`${v.slides.length} slides`, ...notes].join(' · ')
  }
  if (total === 0) return 'Planning'
  const line = `${written} of ${total} written`
  return making ? `${line} · ${count(making, '1 picture being made', '# pictures being made')}` : line
}

/** PresentationCard is the step view of make_presentation. */
export default function PresentationCard({ step }: StepViewProps) {
  const key = (step as ToolStep & { view: { presentation: string } }).view.presentation
  const [v, setV] = useState<PresentationView | null>(null)
  const [gone, setGone] = useState(false)
  // lost: it could not be read; asked counts the tries.
  const [lost, setLost] = useState(false)
  const [asked, setAsked] = useState(0)
  const [open, setOpen] = useState<number | null>(null)
  const [saving, setSaving] = useState(false)
  const [saved, setSaved] = useState<{ id: number; path: string } | null>(null)
  const [err, setErr] = useState('')
  const [theming, setTheming] = useState(false)

  useEffect(() => {
    let live = true
    // Events first, then the view: a step that arrives between the two is
    // not lost (the later of the two wins by its counts).
    const off = on('copilot_presentation', (d: PresentationView) => {
      if (d.key !== key) return
      setV((old) => newer(old, d))
      // Changed since it was saved: Save is offered again.
      if (!d.saved) setSaved(null)
    })
    const load = () => api<PresentationView>('GET', `/copilot/presentations/${encodeURIComponent(key)}`)
      .then((d) => live && setV((old) => newer(old, d)))
      .catch((e) => live && (e instanceof ApiError && e.status === 404 ? setGone(true) : setLost(true)))
    void load()
    const back = onCatchUp(() => void load())
    return () => {
      live = false
      off()
      back()
    }
  }, [key, asked])

  if (gone) return <div className="cp-deck" data-surface="card"><p className="cp-deck-line">No longer available</p></div>
  if (!v && lost) {
    return (
      <div className="cp-deck" data-surface="card">
        <p className="cp-deck-line" role="status" data-failed>Could not load</p>
        <button type="button" className="btn btn-secondary" onClick={() => { setLost(false); setAsked((n) => n + 1) }}>Try again</button>
      </div>
    )
  }
  if (!v) return <div className="cp-deck" data-surface="card" aria-busy="true"><p className="cp-deck-line">Planning</p></div>

  const save = async () => {
    setSaving(true)
    setErr('')
    try {
      setSaved(await api<{ id: number; path: string }>('POST', `/copilot/presentations/${encodeURIComponent(key)}/save`, {}))
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Could not save')
    } finally {
      setSaving(false)
    }
  }
  // Another theme is a redraw on the server (no model call); the slides'
  // versions change with it, so their pictures are fetched again.
  const retheme = async (theme: string) => {
    setTheming(true)
    setErr('')
    try {
      const next = await api<PresentationView>('POST', `/copilot/presentations/${encodeURIComponent(key)}/theme`, { theme })
      setSaved(null)
      setV(next)
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Could not change the theme')
    } finally {
      setTheming(false)
    }
  }
  const savedID = saved?.id ?? v.saved
  const cells: { title: string; state: SlideState }[] = v.outline.map((l, i) => ({ title: l.title, state: v.slides[i] ?? { ready: false } }))
  if (v.slides.length > v.outline.length) cells.push({ title: 'Sources', state: v.slides[v.slides.length - 1] })

  return (
    <section className="cp-deck" data-surface="card" aria-label={`Presentation: ${v.title}`} data-status={v.status}>
      <header className="cp-deck-head">
        <h3 className="cp-deck-title">{v.title}</h3>
        <p className="cp-deck-line" role="status" data-failed={v.status === 'failed' || undefined}>{progress(v)}</p>
      </header>
      {cells.length > 0 && (
        <ol className="cp-deck-slides">
          {cells.map((c, i) => (
            <li key={i} className="cp-deck-slide" data-ready={c.state.ready || undefined} data-trimmed={c.state.trimmed || undefined}>
              {c.state.ready ? (
                <button type="button" className="cp-deck-thumb" onClick={() => setOpen(i)} aria-label={`Slide ${i + 1}: ${c.title}`}>
                  <img src={slideSrc(key, i + 1, c.state)} width={320} height={180} alt="" loading="lazy" decoding="async" />
                </button>
              ) : (
                <div className="cp-deck-thumb cp-deck-waiting" aria-label={`Slide ${i + 1}: ${c.title}, being written`}>
                  <span>{c.title}</span>
                </div>
              )}
            </li>
          ))}
        </ol>
      )}
      {v.status === 'done' && v.mine && (
        <div className="cp-deck-actions">
          {savedID ? (
            currentBoot()?.office?.enabled ? <a className="btn btn-primary" href={`/office/${savedID}`}>Open in Office</a> : <a className="btn btn-primary" href={`/files/id/${savedID}`}>Show in Files</a>
          ) : (
            <button type="button" className="btn btn-primary" onClick={save} disabled={saving} aria-busy={saving || undefined}>Save to Files</button>
          )}
          <a className="btn btn-secondary" href={`/api/v1/copilot/presentations/${encodeURIComponent(key)}/file`} download>Download</a>
          <label className="cp-deck-theme">
            <span>Theme</span>
            <select value={v.theme} onChange={(e) => retheme(e.target.value)} disabled={theming} aria-busy={theming || undefined}>
              {v.themes.map((t) => <option key={t.id} value={t.id}>{t.name}</option>)}
            </select>
          </label>
          {saved && <span className="cp-deck-line">{saved.path}</span>}
          {err && <span className="cp-deck-line" data-failed>{err}</span>}
        </div>
      )}
      {open !== null && (
        <Suspense fallback={null}>
          <Viewer view={v} cells={cells} at={open} onAt={setOpen} onClose={() => setOpen(null)} />
        </Suspense>
      )}
    </section>
  )
}

/** newer is the later of two views of one presentation: the one further along. */
function newer(a: PresentationView | null, b: PresentationView): PresentationView {
  if (!a) return b
  const rank = (v: PresentationView) => (v.status === 'building' ? 0 : 1) * 1000 + v.outline.length * 10 + v.slides.filter((s) => s.ready).length
  return rank(b) >= rank(a) || b.saved !== a.saved ? b : a
}
