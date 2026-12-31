// The Answers tab: the summary of every answer, a card per question with
// a small chart (bars for choices, scales and ratings, one set per grid
// row; a ranking's items by their average place; the spread of numbers;
// the latest texts and the words given beside Other), a quiz's scores,
// and the way to the answers themselves: the form's table in Tables,
// where they are filtered, sorted and exported, straight to a CSV or
// Excel file, or answers brought in from such a file (Tables' import
// into the form's table: each of the file's columns to a question's).
// In the parts' chunk (parts.ts), loaded with the tab.
import { lazy, Suspense, useEffect, useState } from 'react'
import { useData } from '../../lib/data'
import { Link } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { Button, Empty, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { api, type Schemas } from '../../api/client'
import { fapi, kindName, type Form, type QuestionSum, type Summary } from './fapi'
import { Attention } from './Attention'
import type { FormProps } from './Forms'

const TableImport = lazy(() => import('../tables/TableImport'))

const count = new Intl.NumberFormat()
const decimal = new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 })

export default function Answers({ form, onSaved }: FormProps) {
  const { data, error, reload } = useData(() => fapi.summary(form.id), [form.id, form.answers])
  // An answer came in while the form was open: the tab counts it too.
  useEffect(() => {
    if (data && data.answers !== form.answers) onSaved({ ...form, answers: data.answers })
  }, [data])
  // The form's table's columns, for the import: read when it is opened.
  const [importing, setImporting] = useState<Schemas['Column'][] | null>(null)
  const openImport = useAction(async () => setImporting((await api<Schemas['RowsPage']>('GET', `/tables/${form.tableId}/rows?limit=1`)).columns))
  const table = `/tables/${form.tableId}`
  const file = (format: 'csv' | 'xlsx') => `/api/v1/tables/${form.tableId}/export?format=${format}&tz=${encodeURIComponent(Intl.DateTimeFormat().resolvedOptions().timeZone)}`
  return (
    <div className="forms-answers">
      <div className="forms-answers-bar">
        <span className="forms-answers-count">{count.format(data?.answers ?? form.answers)} {(data?.answers ?? form.answers) === 1 ? 'answer' : 'answers'}</span>
        <span className="grow" />
        <Link className="btn btn-secondary" href={table}><Icon name="tables" size={18} /><span>Open in Tables</span></Link>
        <a className="btn btn-ghost" href={file('csv')} download><Icon name="download" size={18} /><span>CSV</span></a>
        <a className="btn btn-ghost" href={file('xlsx')} download><Icon name="download" size={18} /><span>Excel</span></a>
        {form.level !== 'read' && <Button kind="ghost" icon="importIn" busy={openImport.busy} onClick={() => void openImport.run()}>Import answers</Button>}
      </div>
      <ErrorText error={openImport.error} />
      <Attention items={form.attention} />
      {importing && (
        <Suspense fallback={null}>
          <TableImport open title="Import answers" table={{ id: form.tableId, columns: importing }} onClose={() => setImporting(null)}
            onDone={() => { void fapi.get(form.id).then(onSaved, () => reload()); toast('Answers imported') }} />
        </Suspense>
      )}
      {data?.quiz && data.answers > 0 && <Scores form={form} quiz={data.quiz} onSaved={onSaved} />}
      {error ? <NotNow error={error} retry={reload} /> : !data ? <Loading /> : data.answers === 0 ? <Empty icon="forms" text="No answers yet" /> : (
        data.questions.map((q) => <QuestionCard key={q.id} q={q} total={data.answers} />)
      )}
    </div>
  )
}

function QuestionCard({ q, total }: { q: QuestionSum; total: number }) {
  return (
    <section className="card forms-sum" data-surface="card" aria-label={q.title}>
      <h2 className="forms-sum-title">{q.title}</h2>
      <p className="muted forms-sum-meta">{kindName(q.kind as never)} · {count.format(q.answered)} of {count.format(total)} answered</p>
      {q.rows?.map((r) => (
        <div key={r.row} className="forms-sum-row">
          <h3 className="forms-sum-rowname">{r.row}</h3>
          <Bars counts={r.counts} of={r.counts.reduce((a, c) => a + c.n, 0)} label={`${q.title}, ${r.row}`} />
        </div>
      ))}
      {q.counts && <Bars counts={q.counts} of={q.kind === 'multiple' ? q.answered : q.counts.reduce((a, c) => a + c.n, 0)} label={q.title} />}
      {q.mean !== undefined && (
        <dl className="forms-figures">
          <div><dt>Average</dt><dd>{decimal.format(q.mean)}</dd></div>
          <div><dt>Lowest</dt><dd>{decimal.format(q.least ?? 0)}</dd></div>
          <div><dt>Highest</dt><dd>{decimal.format(q.most ?? 0)}</dd></div>
        </dl>
      )}
      {q.ranks && q.ranks.length > 0 && (
        <ol className="forms-ranks" aria-label={`${q.title}, by average place`}>
          {q.ranks.map((r) => <li key={r.value}><span className="forms-rank-name">{r.value}</span><span className="muted">average place {decimal.format(r.mean)}</span></li>)}
        </ol>
      )}
      {q.right !== undefined && <p className="forms-right">{count.format(q.right)} of {count.format(q.answered)} right</p>}
      {q.latest && q.latest.length > 0 && (
        <ul className="forms-latest" aria-label="Latest answers">
          {q.latest.map((t, i) => <li key={i}>{t}</li>)}
        </ul>
      )}
      {q.other && q.other.length > 0 && <h3 className="forms-sum-rowname">Other answers</h3>}
      {q.other && q.other.length > 0 && (
        <ul className="forms-latest" aria-label={`Other answers to ${q.title}`}>
          {q.other.map((t, i) => <li key={i}>{t}</li>)}
        </ul>
      )}
    </section>
  )
}

// Scores is a quiz's scores: the average and spread, how many got each
// score, and, when people see theirs after review, the switch that shows
// them (or hides them again).
function Scores({ form, quiz, onSaved }: { form: Form; quiz: NonNullable<Summary['quiz']>; onSaved: (f: Form) => void }) {
  const release = useAction(async () => {
    const f = await fapi.release(form.id, !form.scoresReleased)
    onSaved(f)
    toast(f.scoresReleased ? 'Scores shown to everyone who answered' : 'Scores hidden')
  })
  return (
    <section className="card forms-sum" data-surface="card" aria-label="Scores">
      <h2 className="forms-sum-title">Scores</h2>
      <p className="muted forms-sum-meta">Out of {count.format(quiz.points)} {quiz.points === 1 ? 'point' : 'points'} · {count.format(quiz.scored)} scored</p>
      <dl className="forms-figures">
        <div><dt>Average</dt><dd>{decimal.format(quiz.mean)}</dd></div>
        <div><dt>Lowest</dt><dd>{count.format(quiz.least)}</dd></div>
        <div><dt>Highest</dt><dd>{count.format(quiz.most)}</dd></div>
      </dl>
      <Bars counts={quiz.counts.map((c) => ({ ...c, value: `${c.value} ${c.value === '1' ? 'point' : 'points'}` }))} of={quiz.scored} label="Answers by score" />
      {form.settings.showScore === 'review' && (
        <div className="actions">
          <Button kind={form.scoresReleased ? 'secondary' : 'primary'} busy={release.busy} onClick={() => void release.run()}>
            {form.scoresReleased ? 'Hide scores' : 'Release scores'}
          </Button>
          <ErrorText error={release.error} />
        </div>
      )}
    </section>
  )
}

// Bars is a horizontal bar per value: its count and share of `of`, read
// as a list by a screen reader. The bars are drawn from the share alone
// (a width), in the accent.
function Bars({ counts, of, label }: { counts: { value: string; n: number }[]; of: number; label: string }) {
  const most = Math.max(1, ...counts.map((c) => c.n))
  return (
    <ul className="forms-bars" aria-label={label}>
      {counts.map((c) => {
        const share = of > 0 ? Math.round((c.n / of) * 100) : 0
        return (
          <li key={c.value} className="forms-bar">
            <span className="forms-bar-label">{c.value}</span>
            <span className="forms-bar-track" aria-hidden>{c.n > 0 && <span className="forms-bar-fill" style={{ width: `${(c.n / most) * 100}%` }} />}</span>
            <span className="forms-bar-n">{count.format(c.n)} <span className="muted">({share}%)</span></span>
          </li>
        )
      })}
    </ul>
  )
}
