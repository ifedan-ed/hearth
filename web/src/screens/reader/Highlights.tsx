// The highlights hub (/files/library/highlights): one's highlights in
// every book and PDF, newest first, found by their words or notes and
// narrowed to a colour; each opens its file at that highlight. Exported
// whole as a file or to Notes (Export.tsx). A page at a time from the
// server (internal/reader marks.go Hub).
import { useEffect } from 'react'
import { ago } from '../../lib/format'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useKept } from '../../lib/kept'
import { useWords } from '../../ui/find'
import { useSteps } from '../../ui/pager'
import { Empty, Loading, Page } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { COLORS, readerApi, type Color, type HubMark } from './api'
import { Export } from './Export'
import { warmReader } from './warm'

export default function Highlights() {
  const { words: q, find } = useWords('Find in highlights')
  const [color, setColor] = useKept<Color | ''>('colour', '')
  const { rows: marks, page, go, error, pager, reload } = useSteps<HubMark>(`highlights:${color}:${q}`, async (after) => {
    const [beforeAt, beforeId] = after.split(' ')
    const r = await readerApi.hub({ q, color, beforeAt: beforeAt || undefined, beforeId: Number(beforeId) || undefined })
    const last = r.marks.at(-1)
    return { rows: r.marks, next: r.more && last ? `${last.created} ${last.id}` : '' }
  })
  const pick = (c: Color | '') => { setColor(c); go(1, true) }
  useUsable(marks !== null || !!error)

  // The reader readied for the kinds listed, so a tap opens at once.
  const kinds = [...new Set((marks ?? []).map((m) => m.kind))].sort().join(',')
  useEffect(() => (kinds ? warmReader(kinds.split(',')) : undefined), [kinds])

  const filters = (
    <div className="reader-hub-filters">
      {find}
      <div className="reader-colors" role="radiogroup" aria-label="Colour">
        <button role="radio" aria-checked={color === ''} className={`reader-hub-all${color === '' ? ' on' : ''}`} onClick={() => pick('')}>All</button>
        {COLORS.map((c) => <button key={c} role="radio" aria-checked={color === c} className={`reader-dot c-${c}${color === c ? ' on' : ''}`} aria-label={c} onClick={() => pick(color === c ? '' : c)} />)}
      </div>
    </div>
  )
  return (
    <Page title="Highlights">
      {filters}
      {error ? <NotNow error={error} retry={reload} /> : !marks && <Loading />}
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
          {pager}
          {!q && !color && page === 1 && <Export file={0} />}
        </>
      )}
    </Page>
  )
}
