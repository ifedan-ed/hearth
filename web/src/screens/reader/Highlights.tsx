// The highlights hub (/files/library/highlights): one's highlights in
// every book and PDF, newest first, found by their words or notes and
// narrowed to a colour; each opens its file at that highlight. Exported
// whole as a file or to Notes (Export.tsx). A page at a time from the
// server (internal/reader marks.go Hub), more as one scrolls to the end.
import { useEffect, useRef, useState } from 'react'
import { ago } from '../../lib/format'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useKept } from '../../lib/kept'
import { Button, Empty, ErrorText, Loading, Page } from '../../ui/ui'
import { COLORS, readerApi, type Color, type HubMark } from './api'
import { Export } from './Export'
import { warmReader } from './warm'

export default function Highlights() {
  const [q, setQ] = useKept('words', '')
  const [color, setColor] = useKept<Color | ''>('colour', '')
  const [marks, setMarks] = useState<HubMark[] | null>(null)
  const [more, setMore] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const asked = useRef(0)
  useUsable(marks !== null || error !== null)

  // load fetches the first page (or the next one, after): only the
  // latest question's answer is kept.
  const load = (after?: HubMark) => {
    const n = ++asked.current
    setBusy(true)
    readerApi.hub({ q: q.trim(), color, beforeAt: after?.created, beforeId: after?.id }).then((r) => {
      if (n !== asked.current) return
      setMarks((was) => (after && was ? [...was, ...r.marks] : r.marks))
      setMore(r.more)
      setError(null)
    }, (e) => n === asked.current && setError(e)).finally(() => n === asked.current && setBusy(false))
  }
  useEffect(() => {
    const t = window.setTimeout(() => load(), q ? 250 : 0)
    return () => clearTimeout(t)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [q, color])

  // The reader readied for the kinds listed, so a tap opens at once.
  const kinds = [...new Set((marks ?? []).map((m) => m.kind))].sort().join(',')
  useEffect(() => (kinds ? warmReader(kinds.split(',')) : undefined), [kinds])

  const filters = (
    <div className="reader-hub-filters">
      <input type="search" aria-label="Find in highlights" placeholder="Find" value={q} onChange={(e) => setQ(e.target.value)} maxLength={200} />
      <div className="reader-colors" role="radiogroup" aria-label="Colour">
        <button role="radio" aria-checked={color === ''} className={`reader-hub-all${color === '' ? ' on' : ''}`} onClick={() => setColor('')}>All</button>
        {COLORS.map((c) => <button key={c} role="radio" aria-checked={color === c} className={`reader-dot c-${c}${color === c ? ' on' : ''}`} aria-label={c} onClick={() => setColor(color === c ? '' : c)} />)}
      </div>
    </div>
  )
  return (
    <Page title="Highlights">
      {filters}
      <ErrorText error={error} />
      {!marks && !error && <Loading />}
      {marks && marks.length === 0 && <Empty icon="highlighter" text={q || color ? 'No highlights found' : 'No highlights yet'} />}
      {marks && marks.length > 0 && (
        <>
          <ul className="reader-hub">
            {marks.map((m) => (
              <li key={m.id} className={`c-${m.color} s-${m.style}`}>
                <button onClick={() => navigate(`/reader/${m.fileId}?mark=${m.id}`)}>
                  <span className="reader-hub-file">{m.title || 'Untitled'}<span className="muted"> · {m.where} · {ago(m.created)}</span></span>
                  <q>{m.quote}</q>
                  {m.note && <span className="reader-mark-note">{m.note}</span>}
                </button>
              </li>
            ))}
          </ul>
          {more && <Button busy={busy} onClick={() => load(marks[marks.length - 1])}>More</Button>}
          {!q && !color && <Export file={0} />}
        </>
      )}
    </Page>
  )
}
