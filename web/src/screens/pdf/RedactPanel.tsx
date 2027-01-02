// Redact: remove text, pictures and drawings for good, not just cover
// them. Mark boxes by dragging, add words or phrases and patterns (email
// addresses, phone numbers...), look at what they find, then Redact: the
// server removes everything under the marks into a new file next to this
// one ("name (redacted).pdf"; the original and its versions stay as they
// were), reads the saved file again and shows what each check found.
import { useEffect, useState } from 'react'
import { Icon } from '../../ui/icons'
import { Button, ErrorText, IconButton } from '../../ui/ui'
import { patterns, pdfApi, type Found, type Redacted } from './api'
import type { Shape } from './Overlay'
import type { Box } from './viewer'
import { PanelHead, type PanelProps } from './Workspace'
import '../../ui/shared.css'

type MatchList = { page: number; rects: Box[] }[]

export default function RedactPanel({ info, openNext, saved, setMode, drawn, setShapes, onClose }: PanelProps) {
  const [marks, setMarks] = useState<{ page: number; box: Box }[]>([])
  const [words, setWords] = useState<string[]>([])
  const [word, setWord] = useState('')
  const [pats, setPats] = useState<string[]>([])
  const [sanitize, setSanitize] = useState(false)
  const [found, setFound] = useState<Found[] | null>(null)
  const [done, setDone] = useState<Redacted | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)

  useEffect(() => { setMode('redact') }, [])
  useEffect(() => { if (drawn) setMarks((m) => [...m, drawn]) }, [drawn])
  // A word typed and not added counts as added.
  const typed = word.trim()
  const all = typed && !words.includes(typed) ? [...words, typed] : words
  useEffect(() => setFound(null), [words, pats, typed])
  // The marks, and the words' matches once looked at, drawn on the pages.
  useEffect(() => {
    const s: Shape[] = marks.map((m, i) => ({ key: 'm' + i, page: m.page, box: m.box, kind: 'mark' }))
    found?.forEach((f, i) => ((f.matches ?? []) as MatchList).forEach((m, j) => m.rects.forEach((r, k) =>
      s.push({ key: `w${i}-${j}-${k}`, page: m.page, box: r, kind: 'match', label: f.what }))))
    setShapes(s)
  }, [marks, found])
  useEffect(() => () => setShapes([]), [])

  const body = () => ({ marks: marks.map((m) => ({ page: m.page, rect: m.box })), find: all, patterns: pats, sanitize })
  const any = marks.length + all.length + pats.length > 0
  const run = async (fn: () => Promise<void>) => {
    setBusy(true)
    setError(null)
    try { await fn() } catch (e) { setError(e) } finally { setBusy(false) }
  }

  if (done) {
    return (
      <div className="pdf-panel-body">
        <PanelHead title="Redacted" onClose={onClose} />
        <p><Icon name="check" size={18} /> {done.applied} mark{done.applied === 1 ? '' : 's'} removed into <strong>{done.file.name}</strong>.</p>
        <h3>Checked in the saved file</h3>
        <ul className="pdf-list">
          {done.checks.map((c, i) => <li key={i}><span>{c.what}</span><span className={c.found ? 'bad' : 'ok'}>{c.found ? `${c.found} found` : 'none left'}</span></li>)}
        </ul>
        {done.removed.length > 0 && <p className="muted">Also removed: {done.removed.join(', ')}</p>}
        {done.warnings.map((w, i) => <p key={i} className="pdf-note">{w}</p>)}
        <Button kind="primary" onClick={() => openNext(`/pdf/${done.file.id}`)}>Open the redacted file</Button>
      </div>
    )
  }

  return (
    <div className="pdf-panel-body">
      <PanelHead title="Redact" onClose={onClose} />
      <h3>Boxes ({marks.length})</h3>
      {marks.length > 0 && (
        <ul className="pdf-list">
          {marks.map((m, i) => <li key={i}><span>Box on page {m.page}</span><IconButton icon="x" label="Remove box" onClick={() => setMarks(marks.filter((_, k) => k !== i))} /></li>)}
        </ul>
      )}
      <h3>Words and phrases</h3>
      <form className="pdf-row" onSubmit={(e) => { e.preventDefault(); if (word.trim()) { setWords([...words, word.trim()]); setWord('') } }}>
        <input className="pdf-input" aria-label="Word or phrase to remove" placeholder="Word or phrase" value={word} onChange={(e) => setWord(e.target.value)} />
        <Button type="submit" disabled={!word.trim()}>Add</Button>
      </form>
      {words.length > 0 && (
        <ul className="pdf-chips">
          {words.map((w, i) => <li key={i}>{w}<button type="button" aria-label={`Remove ${w}`} onClick={() => setWords(words.filter((_, k) => k !== i))}><Icon name="x" size={14} /></button></li>)}
        </ul>
      )}
      <h3>Patterns</h3>
      <div className="choice block">
        {patterns.map(([id, label]) => (
          <label key={id}><input type="checkbox" checked={pats.includes(id)} onChange={(e) => setPats(e.target.checked ? [...pats, id] : pats.filter((p) => p !== id))} /> {label}</label>
        ))}
      </div>
      {(all.length > 0 || pats.length > 0) && (
        <Button busy={busy} onClick={() => void run(async () => { if (await saved()) setFound((await pdfApi.preview(info.id, { find: all, patterns: pats })).found) })}>Show matches</Button>
      )}
      {found && (
        <ul className="pdf-list">
          {found.map((f, i) => <li key={i}><span>{f.what}</span><span className="muted">{f.count} match{f.count === 1 ? '' : 'es'}{f.pages?.length ? ` on pages ${f.pages.join(', ')}` : ''}</span></li>)}
        </ul>
      )}
      <label className="check-row"><input type="checkbox" checked={sanitize} onChange={(e) => setSanitize(e.target.checked)} /> Also remove hidden information</label>
      <ErrorText error={error} />
      <Button kind="primary" icon="redact" busy={busy} disabled={!any || !info.canCreate}
        onClick={() => void run(async () => {
          // (The version the boxes stand on: another is refused.)
          const etag = await saved()
          if (etag) setDone(await pdfApi.redact(info.id, { ...body(), etag }))
        })}>Redact into a new file</Button>
      {!info.canCreate && <p className="muted">You cannot make files in this folder.</p>}
    </div>
  )
}
