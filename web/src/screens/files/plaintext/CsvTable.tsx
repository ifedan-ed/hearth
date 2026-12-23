// A .csv file read as a table: the first row its heads, numbers to the
// right. To look at only; Edit opens the text, and a spreadsheet is
// Office's work.
import { useMemo } from 'react'
import { readCsv } from './csv'

const isNumber = (s: string) => /^\s*[-+]?[\d.,\u00a0 ]*\d\s*%?\s*$/.test(s)

export function CsvTable({ text }: { text: string }) {
  const { rows, more } = useMemo(() => readCsv(text), [text])
  const [head = [], ...body] = rows
  return (
    <>
      <div className="csv" tabIndex={0} role="region" aria-label="Table">
        <table>
          <thead><tr>{head.map((c, i) => <th key={i} scope="col">{c}</th>)}</tr></thead>
          <tbody>
            {body.map((r, i) => <tr key={i}>{r.map((c, j) => <td key={j} className={isNumber(c) ? 'num' : undefined}>{c}</td>)}</tr>)}
          </tbody>
        </table>
      </div>
      {more && <p className="text-note" role="note">The first {body.length.toLocaleString()} rows</p>}
    </>
  )
}
