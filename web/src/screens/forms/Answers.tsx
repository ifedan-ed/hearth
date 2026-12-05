// The Answers tab: the summary of every answer, a card per question with
// a small chart (bars for choices, scales and ratings, one set per grid
// row; the spread of numbers; the latest texts), and the way to the
// answers themselves: the form's table in Tables, where they are filtered,
// sorted and exported, or straight to a CSV or Excel file.
import { useData } from '../../lib/data'
import { navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { Empty, ErrorText, Loading } from '../../ui/ui'
import { fapi, kindName, type Form, type QuestionSum } from './fapi'
import { Attention } from './Attention'

const count = new Intl.NumberFormat()
const decimal = new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 })

export function Answers({ form }: { form: Form }) {
  const { data, error } = useData(() => fapi.summary(form.id), [form.id, form.answers])
  const table = `/tables/${form.tableId}`
  const file = (format: 'csv' | 'xlsx') => `/api/v1/tables/${form.tableId}/export?format=${format}&tz=${encodeURIComponent(Intl.DateTimeFormat().resolvedOptions().timeZone)}`
  return (
    <div className="forms-answers">
      <div className="forms-answers-bar">
        <span className="forms-answers-count">{count.format(data?.answers ?? form.answers)} {(data?.answers ?? form.answers) === 1 ? 'answer' : 'answers'}</span>
        <span className="grow" />
        <a className="btn btn-secondary" href={table} onClick={(e) => { e.preventDefault(); navigate(table) }}><Icon name="tables" size={18} /><span>Open in Tables</span></a>
        <a className="btn btn-ghost" href={file('csv')} download><Icon name="download" size={18} /><span>CSV</span></a>
        <a className="btn btn-ghost" href={file('xlsx')} download><Icon name="download" size={18} /><span>Excel</span></a>
      </div>
      <Attention items={form.attention} />
      {error ? <ErrorText error={error} /> : !data ? <Loading /> : data.answers === 0 ? <Empty icon="forms" text="No answers yet" /> : (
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
      {q.latest && q.latest.length > 0 && (
        <ul className="forms-latest" aria-label="Latest answers">
          {q.latest.map((t, i) => <li key={i}>{t}</li>)}
        </ul>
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
            <span className="forms-bar-track" aria-hidden><span className="forms-bar-fill" style={{ width: `${(c.n / most) * 100}%` }} /></span>
            <span className="forms-bar-n">{count.format(c.n)} <span className="muted">({share}%)</span></span>
          </li>
        )
      })}
    </ul>
  )
}
