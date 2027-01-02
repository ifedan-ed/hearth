// A report the Copilot makes (make_report), in the chat: the card under
// the step's line. It shows the outline's sections as they arrive, each
// with its first words once written (and how many tables and figures it
// has), a progress line, and, once made, Save (into Files: the report is
// the chat's until then) and Download; after a save, Open in Office
// (Show in Files on a server without it).
//
// It follows the job on the live event stream (copilot_report, the whole
// view each time); a reload or a second tab reads the view once (GET
// /copilot/reports/{key}) and carries on with the events. It shares the
// presentation card's look (presentation.css) and is its own chunk,
// loaded when a chat first shows a report.
import { currentBoot } from '../../../lib/boot'
import { useEffect, useState } from 'react'
import { api, ApiError } from '../../../api/client'
import { on, onCatchUp } from '../../../lib/events'
import type { ToolStep } from '../capi'
import type { StepViewProps } from './registry'
import './presentation.css'

/** ReportSection is one section's place (copilot.ReportSection). */
type ReportSection = {
  heading: string
  ready: boolean
  failed?: boolean
  lead?: string
  tables?: number
  figures?: number
  picture?: 'pending' | 'failed'
}

/** ReportView is the server's view of a report (copilot.ReportView). */
type ReportView = {
  key: string
  status: 'building' | 'done' | 'failed'
  title: string
  subtitle?: string
  error?: string
  note?: string
  sections: ReportSection[]
  saved?: number
  mine: boolean
}

/** progress is the card's one line of state. */
function progress(v: ReportView): string {
  const total = v.sections.length
  const written = v.sections.filter((s) => s.ready).length
  if (v.status === 'failed') return v.error || 'Could not be made'
  if (v.status === 'done') {
    const plain = v.sections.filter((s) => s.failed).length
    const lost = v.sections.filter((s) => s.picture === 'failed').length
    return [
      total === 1 ? '1 section' : `${total} sections`,
      v.note ?? '',
      plain ? `${plain} not written in full` : '',
      lost ? (lost === 1 ? '1 picture could not be made' : `${lost} pictures could not be made`) : '',
    ].filter(Boolean).join(' · ')
  }
  if (total === 0) return 'Planning'
  return `${written} of ${total} written`
}

/** parts says what a written section holds beyond its text. */
function parts(s: ReportSection): string {
  const out: string[] = []
  if (s.tables) out.push(s.tables === 1 ? '1 table' : `${s.tables} tables`)
  if (s.figures) out.push(s.figures === 1 ? '1 figure' : `${s.figures} figures`)
  return out.join(' · ')
}

/** ReportCard is the step view of make_report. */
export default function ReportCard({ step }: StepViewProps) {
  const key = (step as ToolStep & { view: { report: string } }).view.report
  const [v, setV] = useState<ReportView | null>(null)
  const [gone, setGone] = useState(false)
  // lost: it could not be read; asked counts the tries.
  const [lost, setLost] = useState(false)
  const [asked, setAsked] = useState(0)
  const [saving, setSaving] = useState(false)
  const [saved, setSaved] = useState<{ id: number; path: string } | null>(null)
  const [err, setErr] = useState('')

  useEffect(() => {
    let live = true
    const off = on('copilot_report', (d: ReportView) => {
      if (d.key === key) setV((old) => newer(old, d))
    })
    const load = () => api<ReportView>('GET', `/copilot/reports/${encodeURIComponent(key)}`)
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
      setSaved(await api<{ id: number; path: string }>('POST', `/copilot/reports/${encodeURIComponent(key)}/save`, {}))
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Could not save')
    } finally {
      setSaving(false)
    }
  }
  const savedID = saved?.id ?? v.saved

  return (
    <section className="cp-deck" data-surface="card" aria-label={`Report: ${v.title}`} data-status={v.status}>
      <header className="cp-deck-head">
        <h3 className="cp-deck-title">{v.title}</h3>
        <p className="cp-deck-line" role="status" data-failed={v.status === 'failed' || undefined}>{progress(v)}</p>
      </header>
      {v.sections.length > 0 && (
        <ol className="cp-report-sections">
          {v.sections.map((s, i) => (
            <li key={i} className="cp-report-section" data-ready={s.ready || undefined} data-failed={s.failed || undefined}>
              <span className="cp-report-heading">{i + 1}. {s.heading}</span>
              {s.ready ? (
                <>
                  {s.lead && <span className="cp-report-lead">{s.lead}</span>}
                  {parts(s) && <span className="cp-deck-line">{parts(s)}</span>}
                </>
              ) : (
                <span className="cp-report-lead cp-report-waiting">Being written</span>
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
          <a className="btn btn-secondary" href={`/api/v1/copilot/reports/${encodeURIComponent(key)}/file`} download>Download</a>
          {saved && <span className="cp-deck-line">{saved.path}</span>}
          {err && <span className="cp-deck-line" data-failed>{err}</span>}
        </div>
      )}
    </section>
  )
}

/** newer is the later of two views of one report: the one further along. */
function newer(a: ReportView | null, b: ReportView): ReportView {
  if (!a) return b
  const rank = (v: ReportView) => (v.status === 'building' ? 0 : 1) * 1000 + v.sections.length * 10 + v.sections.filter((s) => s.ready).length
  return rank(b) >= rank(a) || b.saved !== a.saved ? b : a
}
