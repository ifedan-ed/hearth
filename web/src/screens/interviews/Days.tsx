// Interview days in Meetings (docs/interviews-plan.md): the list, under
// Meetings' third tab, and beginning a day.
import { useState } from 'react'
import { useData } from '../../lib/data'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Button, Dialog, Empty, ErrorText, Field, Loading, useAction } from '../../ui/ui'
import { addDays, browserZone, formatDay, today } from '../calendar/tz'
import { iapi } from './iapi'

export default function Days({ adding, onAdded }: { adding: boolean; onAdded: () => void }) {
  const { data, error } = useData(iapi.list, [], 'interviews:all')
  useUsable(!!data || !!error)
  const now = today(browserZone())
  const groups = data ? [
    { name: 'Coming up', days: data.filter((d) => d.day >= now).reverse() },
    { name: 'Past', days: data.filter((d) => d.day < now) },
  ].filter((g) => g.days.length) : []
  return (
    <>
      {error ? <ErrorText error={error} /> : !data ? <Loading /> : !data.length ? <Empty icon="people" text="No interview days" /> : groups.map((g) => (
        <section key={g.name} className="mtg-group" aria-label={g.name}>
          <h2>{g.name}</h2>
          <ul className="card" data-surface="card">
            {g.days.map((d) => (
              <li key={d.id} className="mtg-row">
                <span className="mtg-when">
                  <b>{formatDay(d.day, { day: 'numeric', month: 'short' })}</b>
                  <span>{formatDay(d.day, { weekday: 'short' })}{d.day.slice(0, 4) !== now.slice(0, 4) && ` ${d.day.slice(0, 4)}`}</span>
                </span>
                <span className="mtg-what">
                  <Link className="mtg-title" href={`/meetings/interviews/${d.id}`}>{d.title}</Link>
                  <span className="mtg-line">{counted(d.applicants, 'applicant')} · {counted(d.interviewers, 'interviewer')}</span>
                </span>
              </li>
            ))}
          </ul>
        </section>
      ))}
      {adding && <NewDay onClose={onAdded} />}
    </>
  )
}

export const counted = (n: number, what: string) => `${n} ${what}${n === 1 ? '' : 's'}`

function NewDay({ onClose }: { onClose: () => void }) {
  const zone = browserZone()
  const [title, setTitle] = useState('')
  const [day, setDay] = useState(() => addDays(today(zone), 7))
  const make = useAction(async () => {
    const d = await iapi.create({ title: title.trim(), day, zone })
    onClose()
    navigate(`/meetings/interviews/${d.id}`)
  })
  return (
    <Dialog open title="New interview day" onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void make.run() }}>
        <Field label="Name" value={title} required maxLength={200} autoFocus onChange={(e) => setTitle(e.target.value)} />
        <Field label="Date" type="date" value={day} required onChange={(e) => setDay(e.target.value)} />
        <ErrorText error={make.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button type="submit" kind="primary" busy={make.busy} disabled={!title.trim() || !day}>Create</Button>
        </div>
      </form>
    </Dialog>
  )
}
