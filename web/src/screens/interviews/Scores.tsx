// The Scores tab of an interview day (docs/interviews-plan.md, "Scores"):
// one line for each applicant with the averages, which opens to each
// interviewer's marks and notes. With the names hidden the server sends
// neither names nor notes, so there is nothing here to leave out.
import { Fragment, useEffect, useState } from 'react'
import { useData } from '../../lib/data'
import { usePhone } from '../../lib/media'
import { ask, Button, Empty, ErrorText, Field, IconButton, Switch, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { Head } from './DayPage'
import { counted } from './Days'
import { Editor } from './editors'
import { iapi, type Criterion, type Day, type ScoreRow, type Scores as Table } from './iapi'
import { sorted, type Sort } from './sorted'
import './scores.css'

// POLL: how often the table is read again while it is on the screen.
const POLL = 20_000

// An average has two digits, a mark none.
const digits = new Intl.NumberFormat(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
const mean = (v: number | undefined) => (v === undefined ? '–' : digits.format(v))
const none = '–'

export default function Scores({ day }: { day: Day }) {
  const phone = usePhone()
  const { data, error, reload, setData } = useData(() => iapi.scores(day.id), [day.id])
  const [sort, setSort] = useState<Sort>({ by: 'name', down: false })
  const [open, setOpen] = useState<Set<string>>(new Set())
  const [setting, setSetting] = useState(false)
  useEffect(() => {
    const poll = setInterval(() => { if (document.visibilityState === 'visible') void reload() }, POLL)
    return () => clearInterval(poll)
  }, [reload])
  const show = useAction(async () => {
    if (await ask('Show the names of the applicants and interviewers?', 'Show names', false)) setData(await iapi.scoring(day.id, { blind: false }))
  })
  if (!data) return <Waiting error={error} retry={reload} />
  const { criteria, blind } = data.scoring
  const rows = sorted(data.rows, sort)
  const press = (name: string) => setOpen((was) => {
    const next = new Set(was)
    if (!next.delete(name)) next.add(name)
    return next
  })
  const by = (key: string) => setSort((s) => (s.by === key ? { by: key, down: !s.down } : { by: key, down: key !== 'name' }))
  const of = (r: ScoreRow) => `${r.sheets.length} of ${r.wanted}`
  const View = phone ? Cards : Lines
  return (
    <section aria-label="Scores">
      <Head name="Scores">
        {blind && <Button icon="eye" busy={show.busy} onClick={() => void show.run()}>Show names</Button>}
        {rows.length > 0 && <a className="btn btn-secondary" href={`/api/v1/interviews/${day.id}/scores.xlsx`} download>Export to Excel</a>}
        <Button icon="settings" onClick={() => setSetting(true)}>Set up scoring</Button>
      </Head>
      <ErrorText error={error ?? show.error} />
      {rows.length ? <View {...{ rows, criteria, sort, by, open, press, of, setSort }} /> : <Empty icon="forms" text="No applicants" />}
      {setting && <Setup day={day} table={data} set={setData} close={() => setSetting(false)} />}
    </section>
  )
}

type ViewProps = {
  rows: ScoreRow[]; criteria: Criterion[]; sort: Sort; by: (key: string) => void; setSort: (s: Sort) => void
  open: Set<string>; press: (name: string) => void; of: (r: ScoreRow) => string
}

const notSent = (r: ScoreRow) => r.missing.length > 0 && `Not sent: ${r.missing.join(', ')}`

// Lines is the table on a computer; a line's sheets open under it, their
// marks under the averages they make.
function Lines({ rows, criteria, sort, by, open, press, of }: ViewProps) {
  const head = (key: string, name: string) => (
    <th key={key} scope="col" aria-sort={sort.by === key ? (sort.down ? 'descending' : 'ascending') : undefined}>
      <button type="button" onClick={() => by(key)}>{name}<span aria-hidden>{sort.by === key ? (sort.down ? ' ↓' : ' ↑') : ''}</span></button>
    </th>
  )
  return (
    <div className="card iv-scores" data-surface="card" tabIndex={0} role="region" aria-label="Scores by applicant">
      <table>
        <thead><tr>{head('name', 'Applicant')}{head('average', 'Average')}{criteria.map((c) => head(String(c.id), c.name))}<th scope="col">Sheets</th></tr></thead>
        <tbody>
          {rows.map((r, i) => (
            <Fragment key={`${r.name} ${i}`}>
              <tr>
                <th scope="row"><button type="button" aria-expanded={open.has(r.name)} onClick={() => press(r.name)}>{r.name}</button></th>
                <td><b>{mean(r.average)}</b></td>
                {criteria.map((c) => <td key={c.id}>{mean(r.each[c.id])}</td>)}
                <td className={r.sheets.length < r.wanted ? 'muted' : undefined}>{of(r)}</td>
              </tr>
              {open.has(r.name) && r.sheets.map((s, n) => (
                <tr key={n} className="iv-given">
                  <th scope="row">{s.name || 'Interviewer'}{s.notes && <p className="iv-note">{s.notes}</p>}</th>
                  <td>{mean(s.average)}</td>
                  {criteria.map((c) => <td key={c.id}>{s.marks[c.id] ?? none}</td>)}
                  <td />
                </tr>
              ))}
              {open.has(r.name) && (notSent(r) || !r.sheets.length) && <tr className="iv-given"><td colSpan={criteria.length + 3}>{notSent(r) || 'No sheets yet'}</td></tr>}
            </Fragment>
          ))}
        </tbody>
      </table>
    </div>
  )
}

// Cards are the same on a phone.
function Cards({ rows, criteria, sort, setSort, open, press, of }: ViewProps) {
  const marks = (v: (key: number) => number | string) => <dl>{criteria.map((c) => <div key={c.id}><dt>{c.name}</dt><dd>{v(c.id)}</dd></div>)}</dl>
  return (
    <>
      <div className="field iv-room">
        <label htmlFor="iv-sort">Sort by</label>
        <select id="iv-sort" value={sort.by} onChange={(e) => setSort({ by: e.target.value, down: e.target.value !== 'name' })}>
          <option value="name">Applicant</option><option value="average">Average</option>
          {criteria.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
        </select>
      </div>
      <ul className="card iv-list" data-surface="card">
        {rows.map((r, i) => (
          <li key={`${r.name} ${i}`} className="iv-card">
            <div className="iv-press">
              <button type="button" className="iv-what" aria-expanded={open.has(r.name)} onClick={() => press(r.name)}><b>{r.name}</b><span>{of(r)} sheets</span></button>
              <b className="iv-average">{mean(r.average)}</b>
            </div>
            {open.has(r.name) && (
              <div className="iv-others">
                <div><p><b>Average</b><span>{mean(r.average)}</span></p>{marks((c) => mean(r.each[c]))}</div>
                {r.sheets.map((s, n) => <div key={n}><p><b>{s.name || 'Interviewer'}</b><span>{mean(s.average)}</span></p>{marks((c) => s.marks[c] ?? none)}{s.notes && <p className="iv-note">{s.notes}</p>}</div>)}
                {notSent(r) && <p className="muted">{notSent(r)}</p>}
              </div>
            )}
          </li>
        ))}
      </ul>
    </>
  )
}

// Setup is how the day is scored: what is marked, the two switches, closed
// or not. Only what was changed is sent, so a tab left open cannot bring
// back the names or anything else that was changed elsewhere.
function Setup({ day, table, set, close }: { day: Day; table: Table; set: (t: Table) => void; close: () => void }) {
  const [was] = useState(table.scoring)
  const [form, setForm] = useState(was)
  const changed = Object.fromEntries((Object.keys(form) as (keyof typeof form)[]).filter((k) => k in was && k !== ('$schema' as never) && JSON.stringify(form[k]) !== JSON.stringify(was[k])).map((k) => [k, form[k]]))
  const name = (i: number, v: string) => setForm({ ...form, criteria: form.criteria.map((c, n) => (n === i ? { ...c, name: v } : c)) })
  const criteria = form.criteria.map((c) => ({ ...c, name: c.name.trim() })).filter((c) => c.name)
  const people = day.rooms.flatMap((r) => r.people)
  return (
    <Editor title="Set up scoring" dirty={Object.keys(changed).length > 0} valid={criteria.length > 0} close={close}
      save={async () => { if (Object.keys(changed).length) set(await iapi.scoring(day.id, { ...changed, ...('criteria' in changed ? { criteria } : {}) })) }}>
      <fieldset className="iv-criteria">
        <legend>Criteria, marked 1 to 5</legend>
        {form.criteria.map((c, i) => (
          <div key={i} className="iv-one-row">
            <Field label={`Criterion ${i + 1}`} value={c.name} maxLength={80} onChange={(e) => name(i, e.target.value)} />
            {form.criteria.length > 1 && <IconButton type="button" icon="x" label={`Remove ${c.name || `criterion ${i + 1}`}`} onClick={() => setForm({ ...form, criteria: form.criteria.filter((_, n) => n !== i) })} />}
          </div>
        ))}
        {form.criteria.length < 12 && <div><Button type="button" kind="ghost" icon="plus" onClick={() => setForm({ ...form, criteria: [...form.criteria, { id: 0, name: '' }] })}>Add criterion</Button></div>}
      </fieldset>
      <div className="iv-switch"><span>Blind scores</span><Switch label="Blind scores" checked={form.blind} onChange={(blind) => setForm({ ...form, blind })} /></div>
      <div className="iv-switch"><span>Interviewers without the application</span><Switch label="Interviewers without the application" checked={form.filesHidden} onChange={(filesHidden) => setForm({ ...form, filesHidden })} /></div>
      {form.filesHidden && people.length > 0 && (
        <fieldset className="iv-apart">
          <legend>{`Except (${counted(form.filesFor.length, 'interviewer')})`}</legend>
          {people.map((p) => (
            <label key={p.id}><input type="checkbox" checked={form.filesFor.includes(p.id)}
              onChange={(e) => setForm({ ...form, filesFor: e.target.checked ? [...form.filesFor, p.id] : form.filesFor.filter((x) => x !== p.id) })} />{p.name}</label>
          ))}
        </fieldset>
      )}
      <div className="iv-switch"><span>Scoring closed</span><Switch label="Scoring closed" checked={form.closed} onChange={(closed) => setForm({ ...form, closed })} /></div>
    </Editor>
  )
}
