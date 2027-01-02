// Search index (admins): the content index of files and notes
// (internal/index). On or off (the word search of contents; names are
// found without it), the embedding model for search by meaning
// (Off, or one LiteLLM offers; the parts still to embed are shown before
// one is chosen, as its cost) with its meaning cutoff (filled in with the
// calibrated value when a model Hearth has measured is chosen), the
// backlog's rates by day and night, text recognition of scans and
// pictures (on or off for files and for mail's attachments, each with what
// is not read yet, its pages a minute by day and night, and why it waits), the counts, and the documents not indexed with the
// reason. "Read every file
// again" sets every storage's place in the change feed back to the start.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { ago, when } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import { useRows } from '../../ui/find'
import { ask, Button, ErrorText, Loading, Switch, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { countRows, recognising, recognitionOff, recognitionOn } from './counts'
import '../settings/settings.css'
import './index.css'

type Status = Schemas['IndexStatus']

const nf = new Intl.NumberFormat()

export function SearchIndex() {
  const { data, error, reload } = useData(() => api<Status>('GET', '/admin/index'))
  useUsable(data !== null || error !== null)
  // The backlog moves by itself: look again while it does.
  const moving = !!data && (data.queued > 0 || data.backfilling > 0 || recognising(data) > 0)
  useEffect(() => {
    if (!moving) return
    const t = setInterval(() => void reload(), 5000)
    return () => clearInterval(t)
  }, [moving, reload])
  if (error && !data) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  return (
    <div className="stack ix">
      <Form data={data} reload={reload} />
      <Counts data={data} />
      <Problems data={data} />
    </div>
  )
}

function Form({ data, reload }: { data: Status; reload: () => Promise<void> }) {
  const s = data.settings
  const [enabled, setEnabled] = useState(s.enabled)
  const [model, setModel] = useState(s.embedModel)
  const [pages, setPages] = useState(String(s.embedPages ?? 200))
  useEffect(() => setPages(String(s.embedPages ?? 200)), [s.embedPages])
  const [cut, setCut] = useState(String(s.minScore))
  const [day, setDay] = useState(String(s.rateDay))
  const [night, setNight] = useState(String(s.rateNight))
  const [ocr, setOcr] = useState(s.ocr)
  const [ocrMail, setOcrMail] = useState(!!s.ocrMail)
  const [ocrDay, setOcrDay] = useState(String(s.ocrRateDay))
  const [ocrNight, setOcrNight] = useState(String(s.ocrRateNight))
  const [signals, setSignals] = useState(s.signals)
  useEffect(() => {
    setEnabled(s.enabled); setModel(s.embedModel); setCut(String(s.minScore)); setDay(String(s.rateDay)); setNight(String(s.rateNight))
    setOcr(s.ocr); setOcrMail(!!s.ocrMail); setOcrDay(String(s.ocrRateDay)); setOcrNight(String(s.ocrRateNight)); setSignals(s.signals)
  }, [s.enabled, s.embedModel, s.minScore, s.rateDay, s.rateNight, s.ocr, s.ocrMail, s.ocrRateDay, s.ocrRateNight, s.signals])
  // A model brings its calibrated cutoff; one not measured keeps what is
  // typed (0 when nothing is).
  const pick = (m: string) => {
    setModel(m)
    const known = data.calibrated?.[m]
    setCut(m === s.embedModel ? String(s.minScore) : known !== undefined ? String(known) : m ? cut : '0')
  }
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    if (model && model !== s.embedModel && !(await ask(`Embed up to ${nf.format(data.parts)} parts with ${model}?`, 'Embed', false))) return
    if (model && model === s.embedModel && Number(pages) !== s.embedPages && !(await ask(`Rebuild search by meaning for affected documents with ${model}?`, 'Rebuild', false))) return
    await api('PUT', '/admin/index', {
      enabled, embedModel: model, embedPages: Number(pages), minScore: model ? Number(cut) : 0, rateDay: Number(day), rateNight: Number(night),
      ocr, ocrMail, ocrRateDay: Number(ocrDay), ocrRateNight: Number(ocrNight), signals,
    })
    await reload()
    toast('Saved')
  })
  const again = useAction(async () => {
    if (!(await ask('Read every file again? Unchanged files keep their text.', 'Read again', false))) return
    await api('POST', '/admin/index/rebuild')
    await reload()
    toast('Reading again')
  })
  const changed = enabled !== s.enabled || model !== s.embedModel || Number(pages) !== (s.embedPages ?? 200) || (!!model && Number(cut) !== s.minScore) || Number(day) !== s.rateDay || Number(night) !== s.rateNight ||
    ocr !== s.ocr || ocrMail !== !!s.ocrMail || Number(ocrDay) !== s.ocrRateDay || Number(ocrNight) !== s.ocrRateNight || signals !== s.signals
  const models = data.models.includes(s.embedModel) || !s.embedModel ? data.models : [s.embedModel, ...data.models]
  return (
    <form className="stack" onSubmit={(e) => void save.run(e)}>
      <div className="setting">
        <span className="setting-label"><strong>Search contents by words</strong></span>
        <Switch checked={enabled} onChange={setEnabled} label="Search contents by words" />
      </div>
      {/* The two finders are named alike, so Off here reads as what it
          is: words go on being found (an admin took it for the whole
          search on 2026-12-06). It rests on the index: not without it. */}
      <label className="setting">
        <span className="setting-label"><strong>Search contents by meaning</strong></span>
        <select value={model} onChange={(e) => pick(e.target.value)} disabled={!data.meaningPossible || !enabled}>
          <option value="">Off</option>
          {models.map((m) => <option key={m} value={m}>{m}</option>)}
        </select>
      </label>
      {data.meaningError && <p className="error-text">{data.meaningError}</p>}
      <label className="setting">
        <span className="setting-label"><strong>Pages per PDF for search by meaning</strong></span>
        <span className="ix-num">
          <input type="number" inputMode="numeric" min={1} max={20000} required value={pages} onChange={(e) => setPages(e.target.value)} />
        </span>
      </label>
      <p className="muted">Choose how many pages to search by meaning, starting at page 1 (maximum 20,000). This applies to Search and Copilot when a model is on. More pages may cost more. Word search covers all indexed pages.</p>
      {model && (
        <label className="setting">
          <span className="setting-label"><strong>Least similarity</strong></span>
          <span className="ix-num">
            <input type="number" inputMode="decimal" min={0} max={0.99} step={0.01} required value={cut} aria-label="Least similarity for search by meaning" onChange={(e) => setCut(e.target.value)} />
          </span>
        </label>
      )}
      <Rate label="Backlog by day" value={day} onChange={setDay} max={100000} unit="documents a minute" />
      <Rate label="Backlog at night" value={night} onChange={setNight} max={100000} unit="documents a minute" />
      <div className="setting">
        <span className="setting-label"><strong>Text recognition in files</strong><span className="muted small">{nf.format(data.waitingFiles)} not read yet</span></span>
        <Switch checked={ocr && data.ocrPossible} onChange={setOcr} label="Text recognition in files" disabled={!data.ocrPossible} />
      </div>
      <div className="setting">
        <span className="setting-label"><strong>Text recognition in mail</strong><span className="muted small">{nf.format(data.waitingMail)} not read yet</span></span>
        <Switch checked={ocrMail && data.ocrPossible} onChange={setOcrMail} label="Text recognition in mail" disabled={!data.ocrPossible} />
      </div>
      {(ocr || ocrMail) && data.ocrPossible && (
        <>
          <Rate label="Recognition by day" value={ocrDay} onChange={setOcrDay} max={10000} unit="pages a minute" />
          <Rate label="Recognition at night" value={ocrNight} onChange={setOcrNight} max={10000} unit="pages a minute" />
        </>
      )}
      <div className="setting">
        <span className="setting-label"><strong>Personal ranking</strong></span>
        <Switch checked={signals} onChange={setSignals} label="Personal ranking" />
      </div>
      <div className="row">
        {changed && <Button kind="primary" type="submit" busy={save.busy}>Save</Button>}
        <Button type="button" onClick={() => void again.run()} busy={again.busy}>Read every file again</Button>
      </div>
      <ErrorText error={save.error ?? again.error} />
    </form>
  )
}

// Rate is one of the backlogs' rates: a whole number a minute.
function Rate({ label, value, onChange, max, unit }: { label: string; value: string; onChange: (v: string) => void; max: number; unit: string }) {
  return (
    <label className="setting">
      <span className="setting-label"><strong>{label}</strong></span>
      <span className="ix-num">
        <input type="number" inputMode="numeric" min={1} max={max} required value={value} aria-label={`${label}, ${unit}`} onChange={(e) => onChange(e.target.value)} />
        <span className="muted">a minute</span>
      </span>
    </label>
  )
}

function Counts({ data }: { data: Status }) {
  return (
    <>
      <dl className="ix-counts" aria-label="Counts">
        {countRows(data).map(([k, v]) => <div key={k}><dt>{k}</dt><dd>{nf.format(v)}</dd></div>)}
      </dl>
      {data.tidiedAt && <p className="muted small">Leftovers cleared <time dateTime={data.tidiedAt} title={when(data.tidiedAt)}>{ago(data.tidiedAt)}</time>: {nf.format(data.tidied)} removed</p>}
      {recognising(data) > 0 && data.ocrHeld && <p className="muted small" role="status">Text recognition paused: {data.ocrHeld}</p>}
    </>
  )
}

const states: Record<string, string> = { failed: 'Failed', skipped: 'Not indexed', waiting: 'Waiting' }

function Problems({ data }: { data: Status }) {
  const pages = useRows(data.problems, (p) => `${p.path} ${p.reason}`, 'Search what is not indexed')
  if (!data.problems?.length) return null
  return (
    <section className="stack" aria-label="Not indexed">
      <h3 className="ix-head">Not indexed</h3>
      {pages.find}
      <ul className="ix-list">
        {pages.rows.map((p) => (
          <li key={p.kind + p.path + p.at}>
            <span className="ix-row"><strong>{p.path}</strong><span className="badge">{p.state === 'waiting' && !recognitionOn(data, p.kind) ? recognitionOff : states[p.state] ?? p.state}</span></span>
            <span className="muted small">{p.reason} · <time dateTime={p.at} title={when(p.at)}>{ago(p.at)}</time></span>
          </li>
        ))}
      </ul>
      {pages.pager}
    </section>
  )
}
