// Interview days in Meetings (docs/interviews-plan.md): the list, under
// Meetings' third tab, with the seasons above it, and beginning either. The
// days of a season are on its own page (SeasonPage.tsx).
import { useState } from 'react'
import { useData } from '../../lib/data'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Button, Dialog, Empty, ErrorText, Field, Loading, useAction } from '../../ui/ui'
import { addDays, browserZone, formatDay, today } from '../calendar/tz'
import { iapi, type Brief } from './iapi'

export type Adding = 'day' | 'season' | null

export default function Days({ adding, onAdded }: { adding: Adding; onAdded: () => void }) {
  const { data, error } = useData(() => Promise.all([iapi.days(), iapi.seasons()]), [], 'interviews:all')
  useUsable(!!data || !!error)
  const now = today(browserZone())
  const [all, seasons] = data ?? [[], []]
  const days = all.filter((d) => !d.season)
  const groups = [
    { name: 'Coming up', days: days.filter((d) => d.day >= now).reverse() },
    { name: 'Past', days: days.filter((d) => d.day < now) },
  ].filter((g) => g.days.length)
  return (
    <>
      {error ? <ErrorText error={error} /> : !data ? <Loading /> : !days.length && !seasons.length && <Empty icon="people" text="No interview days" />}
      {seasons.length > 0 && (
        <section className="mtg-group" aria-label="Seasons">
          <h2>Seasons</h2>
          <ul className="card" data-surface="card">
            {seasons.map((s) => (
              <li key={s.id} className="mtg-row">
                <span className="mtg-what">
                  <Link className="mtg-title" href={`/meetings/interviews/season/${s.id}`}>{s.title}</Link>
                  <span className="mtg-line">{counted(all.filter((d) => d.season === s.id).length, 'day')} · {counted(s.applicants, 'applicant')}</span>
                </span>
              </li>
            ))}
          </ul>
        </section>
      )}
      {groups.map((g) => (
        <section key={g.name} className="mtg-group" aria-label={g.name}>
          <h2>{g.name}</h2>
          <DayRows days={g.days} />
        </section>
      ))}
      {adding === 'day' && <NewDay onClose={onAdded} />}
      {adding === 'season' && <NameSeason title="New season" word="Create" close={onAdded} save={async (name) => navigate(`/meetings/interviews/season/${(await iapi.newSeason(name)).id}`)} />}
    </>
  )
}

// DayRows are days, each a way to its page.
export function DayRows({ days }: { days: Brief[] }) {
  const year = today(browserZone()).slice(0, 4)
  return (
    <ul className="card" data-surface="card">
      {days.map((d) => (
        <li key={d.id} className="mtg-row">
          <span className="mtg-when">
            <b>{formatDay(d.day, { day: 'numeric', month: 'short' })}</b>
            <span>{formatDay(d.day, { weekday: 'short' })}{d.day.slice(0, 4) !== year && ` ${d.day.slice(0, 4)}`}</span>
          </span>
          <span className="mtg-what">
            <Link className="mtg-title" href={`/meetings/interviews/${d.id}`}>{d.title}</Link>
            <span className="mtg-line">{counted(d.applicants, 'applicant')} · {counted(d.interviewers, 'interviewer')}</span>
          </span>
        </li>
      ))}
    </ul>
  )
}

export const counted = (n: number, what: string) => `${n} ${what}${n === 1 ? '' : 's'}`

// NameSeason is a season's one word: its name.
export function NameSeason({ title, was = '', word, save, close }: { title: string; was?: string; word: string; save: (name: string) => Promise<unknown>; close: () => void }) {
  const [name, setName] = useState(was)
  const act = useAction(async () => {
    await save(name.trim())
    close()
  })
  return (
    <Dialog open title={title} onClose={close}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void act.run() }}>
        <Field label="Name" value={name} required maxLength={200} autoFocus onChange={(e) => setName(e.target.value)} />
        <ErrorText error={act.error} />
        <div className="actions">
          <Button type="button" onClick={close}>Cancel</Button>
          <Button type="submit" kind="primary" busy={act.busy} disabled={!name.trim()}>{word}</Button>
        </div>
      </form>
    </Dialog>
  )
}

// season: the one the new day belongs to.
export function NewDay({ season, onClose }: { season?: number; onClose: () => void }) {
  const zone = browserZone()
  const [title, setTitle] = useState('')
  const [day, setDay] = useState(() => addDays(today(zone), 7))
  const make = useAction(async () => {
    const d = await iapi.create({ title: title.trim(), day, zone, season })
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
