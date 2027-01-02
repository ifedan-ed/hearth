// An infographic the Copilot makes (make_infographic), in the chat: the
// card under the step's line. It lists the poster's sections as the
// outline gives them, a progress line, and, once made, the poster itself
// (an SVG the server draws from it, shown as an image, never inlined; it
// opens full size), Save (into Files, as a PNG: the infographic is the
// chat's until then) and Download; once saved (now or before), Show in
// Files opens its folder with the file selected.
//
// It follows the job on the live event stream (copilot_infographic, the
// whole view each time); a reload reads the view once (GET
// /copilot/infographics/{key}). It shares the presentation card's look
// and is its own chunk, loaded when a chat first shows an infographic.
import { useEffect, useState } from 'react'
import { api, ApiError } from '../../../api/client'
import { on, onCatchUp } from '../../../lib/events'
import type { ToolStep } from '../capi'
import type { StepViewProps } from './registry'
import './presentation.css'

/** InfographicView is the server's view (copilot.InfographicView). */
type InfographicView = {
  key: string
  status: 'building' | 'done' | 'failed'
  title: string
  error?: string
  sections: string[]
  written: number
  trimmed?: number
  width: number
  height: number
  file?: 'png' | 'svg'
  saved?: number
  mine: boolean
}

/** progress is the card's one line of state. */
function progress(v: InfographicView): string {
  if (v.status === 'failed') return v.error || 'Could not be made'
  if (v.status === 'done') {
    const n = v.sections.length
    return [n === 1 ? '1 section' : `${n} sections`, v.trimmed ? `${v.trimmed} left out to fit` : ''].filter(Boolean).join(' · ')
  }
  if (v.sections.length === 0) return 'Planning'
  return v.written < v.sections.length ? `${v.written} of ${v.sections.length} written` : 'Laying out'
}

/** InfographicCard is the step view of make_infographic. */
export default function InfographicCard({ step }: StepViewProps) {
  const key = (step as ToolStep & { view: { infographic: string } }).view.infographic
  const [v, setV] = useState<InfographicView | null>(null)
  const [gone, setGone] = useState(false)
  // lost: it could not be read; asked counts the tries.
  const [lost, setLost] = useState(false)
  const [asked, setAsked] = useState(0)
  const [saving, setSaving] = useState(false)
  const [saved, setSaved] = useState<{ id: number; path: string } | null>(null)
  const [err, setErr] = useState('')

  useEffect(() => {
    let live = true
    const off = on('copilot_infographic', (d: InfographicView) => {
      if (d.key === key) setV((old) => newer(old, d))
    })
    const load = () => api<InfographicView>('GET', `/copilot/infographics/${encodeURIComponent(key)}`)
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

  const base = `/api/v1/copilot/infographics/${encodeURIComponent(key)}`
  const save = async () => {
    setSaving(true)
    setErr('')
    try {
      setSaved(await api<{ id: number; path: string }>('POST', `/copilot/infographics/${encodeURIComponent(key)}/save`, {}))
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Could not save')
    } finally {
      setSaving(false)
    }
  }
  const savedID = saved?.id ?? v.saved

  return (
    <section className="cp-deck" data-surface="card" aria-label={`Infographic: ${v.title}`} data-status={v.status}>
      <header className="cp-deck-head">
        <h3 className="cp-deck-title">{v.title}</h3>
        <p className="cp-deck-line" role="status" data-failed={v.status === 'failed' || undefined}>{progress(v)}</p>
      </header>
      {v.status === 'done' ? (
        <a className="cp-poster" href={`${base}/picture`} target="_blank" rel="noopener" aria-label={`${v.title}, full size`}>
          <img src={`${base}/picture`} width={v.width} height={v.height} alt={v.title} decoding="async" />
        </a>
      ) : (
        v.sections.length > 0 && (
          <ol className="cp-report-sections">
            {v.sections.map((s, i) => (
              <li key={i} className="cp-report-section" data-ready={i < v.written || undefined}>
                <span className="cp-report-heading">{s}</span>
                {i >= v.written && <span className="cp-report-lead cp-report-waiting">Being written</span>}
              </li>
            ))}
          </ol>
        )
      )}
      {v.status === 'done' && v.mine && (
        <div className="cp-deck-actions">
          {savedID ? (
            <a className="btn btn-primary" href={`/files/id/${savedID}`}>Show in Files</a>
          ) : (
            <button type="button" className="btn btn-primary" onClick={save} disabled={saving} aria-busy={saving || undefined}>Save to Files</button>
          )}
          <a className="btn btn-secondary" href={`${base}/file`} download>Download</a>
          {saved && <span className="cp-deck-line">{saved.path}</span>}
          {err && <span className="cp-deck-line" data-failed>{err}</span>}
        </div>
      )}
    </section>
  )
}

/** newer is the later of two views of one infographic. */
function newer(a: InfographicView | null, b: InfographicView): InfographicView {
  if (!a) return b
  const rank = (v: InfographicView) => (v.status === 'building' ? 0 : 1) * 1000 + v.sections.length * 10 + v.written
  return rank(b) >= rank(a) || b.saved !== a.saved ? b : a
}
