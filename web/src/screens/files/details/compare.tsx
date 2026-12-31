// A version compared with the current file, as the server reads both
// (internal/versiondiff; the bytes never come to the browser):
//
// - text and code: the changed lines, numbered, three unchanged ones
//   around each, the words that changed inside an edited line marked;
// - documents: a redline, each changed paragraph with the words removed
//   struck through and the words added underlined, under the slide it is
//   on;
// - spreadsheets: the cells that changed, by sheet, before and after.
import { Fragment, type ReactNode } from 'react'
import { useData } from '../../../lib/data'
import { when } from '../../../lib/format'
import { Loading } from '../../../ui/ui'
import { NotNow } from '../../../ui/waiting'
import { filesApi, type Item } from '../fapi'
import { type Schemas } from '../../../api/client'

type Version = Schemas['VersionsOutputBody']['versions'][number]
type Comparison = Schemas['Comparison']
type Line = Schemas['DiffLine']
type Cell = Schemas['CellChange']

export function Compare({ item, version }: { item: Item; version: Version }) {
  const { data, error, reload } = useData(() => filesApi.compareVersion(item.path, version.id), [item.path, item.etag, version.id])
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  const none = data.added + data.removed + data.changed === 0
  return (
    <div className="dp-compare" data-kind={data.kind}>
      <p className="dp-compare-head">
        <span>{when(version.mtime)}</span>
        <span className="dp-compare-arrow" aria-hidden>→</span>
        <span>Current</span>
        {!none && <Counts c={data} />}
      </p>
      {none ? <p className="muted">No changes</p>
        : data.kind === 'cells' ? <Cells cells={data.cells} />
        : data.kind === 'document' ? <Redline c={data} />
        : <Lines c={data} />}
      {data.cut && <p className="muted small">More changes than shown</p>}
    </div>
  )
}

// Counts: a text file's as lines added and removed (an edited line is
// one of each, as any diff counts it); a document's and a sheet's in
// words.
function Counts({ c }: { c: Comparison }) {
  if (c.kind === 'lines') {
    return <span className="dp-compare-counts"><span className="added">+{c.added + c.changed}</span> <span className="removed">−{c.removed + c.changed}</span></span>
  }
  const parts = [[c.changed, 'changed'], [c.added, 'added'], [c.removed, 'removed']] as const
  return <span className="dp-compare-counts">{parts.filter(([n]) => n > 0).map(([n, w]) => `${n} ${w}`).join(' · ')}</span>
}

// unchanged is the count of what is left out between changes.
function unchanged(n: number, what: string) {
  return `${n} unchanged ${n === 1 ? what : what + 's'}`
}

// Lines is a text file's comparison: one row a line, an edited line as
// its old row and its new one, each with the changed words marked.
function Lines({ c }: { c: Comparison }) {
  const row = (key: string, kind: 'same' | 'added' | 'removed', a: number | undefined, b: number | undefined, text: ReactNode) => (
    <div key={key} className={`dp-diff-line ${kind}`} role="row">
      <span className="n" role="cell">{a ?? ''}</span>
      <span className="n" role="cell">{b ?? ''}</span>
      <span className="sign" role="cell" aria-label={kind === 'same' ? undefined : kind}>{kind === 'added' ? '+' : kind === 'removed' ? '−' : ''}</span>
      <code role="cell">{text}</code>
    </div>
  )
  const skip = (n: number) => <div className="dp-diff-skip" role="row"><span role="cell">{unchanged(n, 'line')}</span></div>
  return (
    <div className="dp-diff" role="table" aria-label="Changed lines">
      {c.hunks.map((h, i) => (
        <div key={i} role="rowgroup">
          {h.skipped > 0 && skip(h.skipped)}
          {h.lines.map((l, j) => l.kind === 'changed' ? (
            <Fragment key={j}>
              {row('r', 'removed', l.a, undefined, words(l, 'removed'))}
              {row('a', 'added', undefined, l.b, words(l, 'added'))}
            </Fragment>
          ) : row(String(j), l.kind as 'same' | 'added' | 'removed', l.a, l.b, l.text))}
        </div>
      ))}
      {c.tail > 0 && <div role="rowgroup">{skip(c.tail)}</div>}
    </div>
  )
}

// words is one side of an edited line: the words both share, and that
// side's own marked.
function words(l: Line, side: 'added' | 'removed'): ReactNode {
  return (l.parts ?? []).filter((p) => p.kind === 'same' || p.kind === side).map((p, i) =>
    p.kind === 'same' ? p.text : side === 'added' ? <ins key={i}>{p.text}</ins> : <del key={i}>{p.text}</del>)
}

// Redline is a document's comparison: paragraphs as they read, the
// removed struck through, the added underlined, a heading where the slide
// or page changes.
function Redline({ c }: { c: Comparison }) {
  let section = ''
  return (
    <div className="dp-redline" role="group" aria-label="Changes">
      {c.hunks.map((h, i) => (
        <Fragment key={i}>
          {h.skipped > 0 && <p className="dp-diff-skip">{unchanged(h.skipped, 'paragraph')}</p>}
          {h.lines.map((l, j) => {
            const head = l.section && l.section !== section ? l.section : ''
            if (l.section) section = l.section
            return (
              <Fragment key={j}>
                {head && <h4 className="dp-redline-section">{head}</h4>}
                <p className={`dp-redline-p ${l.kind}`}>{paragraph(l)}</p>
              </Fragment>
            )
          })}
        </Fragment>
      ))}
      {c.tail > 0 && <p className="dp-diff-skip">{unchanged(c.tail, 'paragraph')}</p>}
    </div>
  )
}

function paragraph(l: Line): ReactNode {
  switch (l.kind) {
    case 'added': return <ins>{l.text}</ins>
    case 'removed': return <del>{l.text}</del>
    case 'changed': return (l.parts ?? []).map((p, i) => p.kind === 'added' ? <ins key={i}>{p.text}</ins> : p.kind === 'removed' ? <del key={i}>{p.text}</del> : p.text)
  }
  return l.text
}

// Cells is a spreadsheet's comparison: a table per sheet, a row a
// changed cell, its formula under its value where it has one.
function Cells({ cells }: { cells: Cell[] }) {
  const sheets: { name: string; cells: Cell[] }[] = []
  for (const c of cells) {
    if (sheets.at(-1)?.name !== c.sheet) sheets.push({ name: c.sheet, cells: [] })
    sheets.at(-1)!.cells.push(c)
  }
  const value = (v?: string, f?: string) => <>{v}{f && <span className="dp-cell-formula">={f}</span>}</>
  return (
    <div className="dp-cells">
      {sheets.map((s, i) => (
        <table key={i} className="dp-cells-table">
          <caption>{s.name}</caption>
          <thead><tr><th scope="col">Cell</th><th scope="col">Before</th><th scope="col">After</th></tr></thead>
          <tbody>
            {s.cells.map((c) => (
              <tr key={c.ref} className={c.kind}>
                <th scope="row">{c.ref}</th>
                <td>{c.kind !== 'added' && <del>{value(c.before, c.beforeFormula)}</del>}</td>
                <td>{c.kind !== 'removed' && <ins>{value(c.after, c.afterFormula)}</ins>}</td>
              </tr>
            ))}
          </tbody>
        </table>
      ))}
    </div>
  )
}
