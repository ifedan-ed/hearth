// A season of interview days (docs/interviews-plan.md, "A season"): the one
// list of applicants with where each stands, and the days they come on. Every
// change answers with the whole season, which is then what is shown. A day
// with a number of places is open: applicants choose it by a link of their own
// (Dates.tsx).
import { Suspense, useState } from 'react'
import { useData } from '../../lib/data'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { lazyScreen } from '../../shell/modules'
import { NoAccess } from '../../shell/noaccess'
import { BackButton } from '../../ui/BackButton'
import { useRows } from '../../ui/find'
import { ask, Avatar, Badge, Button, Dialog, Empty, ErrorText, Field, Loading, Page, Switch, toast, useAction } from '../../ui/ui'
import { browserZone, formatDay, today } from '../calendar/tz'
import { counted, DayRow, NewDay } from './Days'
import { sentText } from './DayPage'
import { AddApplicants, Editor, TheirLink } from './editors'
import { iapi, type Listed, type Season } from './iapi'
import './interviews.css'

export default function SeasonPage({ id, tab }: { id: number; tab: string }) {
  const { data, error, setData } = useData(() => iapi.season(id), [id])
  useUsable(!!data || !!error)
  if (error) return <NoAccess what="season" error={error} />
  if (!data) return <Page title="Season" back={<Back />}><Loading /></Page>
  return <Shown season={data} set={setData} tab={tab} />
}

const Ranking = lazyScreen(() => import('./Ranking'))

const Back = () => <BackButton parent="/meetings/interviews" />

const TABS = [['', 'Applicants'], ['days', 'Days'], ['scores', 'Scores']] as const

type Edit = { season: Season; set: (s: Season) => void }

function Shown({ season, set, tab }: Edit & { tab: string }) {
  const [editing, setEditing] = useState(false)
  const remove = useAction(async () => {
    if (!(await ask(`Delete “${season.title}” with its list of applicants? Its interview days stay.`, 'Delete'))) return
    await iapi.removeSeason(season.id)
    toast('Deleted')
    navigate('/meetings/interviews', true)
  })
  const invite = useAction(async () => {
    const r = await iapi.invite(season.id)
    set(r.season)
    toast(sentText(r))
  })
  const now = today(browserZone())
  const open = season.days.some((d) => d.places > 0 && d.until >= now)
  return (
    <Page title={season.title} back={<Back />}
      action={!tab && season.mail && open && season.toInvite > 0 && <Button kind="primary" icon="send" busy={invite.busy} onClick={() => void invite.run()}>{`Invite ${season.toInvite}`}</Button>}>
      <nav className="tabs" aria-label="Season">
        {TABS.map(([to, name]) => <Link key={to} href={`/meetings/interviews/season/${season.id}${to && `/${to}`}`} className={tab === to ? 'active' : undefined} aria-current={tab === to ? 'page' : undefined}>{name}</Link>)}
      </nav>
      <ErrorText error={invite.error} />
      {tab === 'scores' ? <Suspense fallback={<Loading />}><Ranking season={season.id} /></Suspense> : tab === 'days' ? <Days season={season} set={set} /> : <Applicants season={season} set={set} />}
      <div className="iv-foot">
        <Button kind="ghost" icon="pencil" onClick={() => setEditing(true)}>Name and last day to change</Button>
        <Button kind="ghost" icon="trash" onClick={() => void remove.run()}>Delete season</Button>
        <ErrorText error={remove.error} />
      </div>
      {editing && <SeasonEditor season={season} set={set} close={() => setEditing(false)} />}
    </Page>
  )
}

// SeasonEditor is a season's name, and until when applicants change a date.
function SeasonEditor({ season, set, close }: Edit & { close: () => void }) {
  const [was] = useState(() => ({ title: season.title, notice: String(season.notice) }))
  const [form, setForm] = useState(was)
  const notice = Number(form.notice)
  return (
    <Editor title="Season" dirty={JSON.stringify(form) !== JSON.stringify(was)} valid={!!form.title.trim() && Number.isInteger(notice) && notice >= 1 && notice <= 90} close={close}
      save={async () => set(await iapi.saveSeason(season.id, form.title.trim(), notice))}>
      <Field label="Name" value={form.title} required maxLength={200} onChange={(e) => setForm({ ...form, title: e.target.value })} />
      <Field label="Last change (days before the interview day)" type="number" inputMode="numeric" min={1} max={90} required value={form.notice} onChange={(e) => setForm({ ...form, notice: e.target.value })} />
    </Editor>
  )
}

export const STATES: Record<Listed['state'], [string, 'neutral' | 'accent' | 'ok']> = {
  added: ['No date', 'neutral'], invited: ['Invited', 'neutral'], waiting: ['Waiting', 'neutral'], chosen: ['Has a date', 'accent'], interviewed: ['Interviewed', 'ok'], out: ['Does not come', 'neutral'],
}

const dateOf = (day: string) => formatDay(day, { weekday: 'short', day: 'numeric', month: 'short', year: day.slice(0, 4) === today(browserZone()).slice(0, 4) ? undefined : 'numeric' })

function Applicants({ season, set }: Edit) {
  const [open, setOpen] = useState<number | 'add' | null>(null)
  const dayOf = (id: number) => season.days.find((d) => d.id === id)
  const line = (a: Listed) => [a.day && dateOf(dayOf(a.day)!.day), a.wait && `waits for ${dateOf(dayOf(a.wait)!.day)}`, a.email || 'No address'].filter(Boolean).join(' · ')
  const { rows, find, pager } = useRows(season.applicants, (a) => `${a.name} ${line(a)} ${STATES[a.state][0]}`, 'Search applicants')
  const one = season.applicants.find((a) => a.id === open)
  return (
    <section aria-label="Applicants">
      <div className="iv-head"><h2>{counted(season.applicants.length, 'applicant')}</h2><Button icon="plus" onClick={() => setOpen('add')}>Add applicants</Button></div>
      {find}
      {season.applicants.length ? (
        <ul className="card iv-list" data-surface="card">
          {rows.map((a) => (
            <li key={a.id} className="iv-press">
              <Avatar name={a.name} size={32} />
              <button type="button" className="iv-what" onClick={() => setOpen(a.id)}><b>{a.name}</b><span>{line(a)}</span></button>
              {a.undelivered && <Badge tone="warn">Not delivered</Badge>}
              <Badge tone={STATES[a.state][1]}>{STATES[a.state][0]}</Badge>
            </li>
          ))}
        </ul>
      ) : <Empty icon="people" text="No applicants" />}
      {pager}
      {open === 'add' && <AddApplicants most={500} add={async (people) => set(await iapi.list(season.id, people))} close={() => setOpen(null)} />}
      {one && <ListedEditor key={one.id} season={season} set={set} one={one} close={() => setOpen(null)} />}
    </section>
  )
}

function ListedEditor({ season, set, one, close }: Edit & { one: Listed; close: () => void }) {
  const [was] = useState(() => ({ name: one.name, email: one.email, out: one.state === 'out', day: one.day ?? 0 }))
  const [form, setForm] = useState(was)
  const now = today(browserZone())
  const over = one.state === 'interviewed'
  const remove = useAction(async () => {
    if (!(await ask(`Delete ${one.name} from the season and from its days, with the scores?`, 'Delete'))) return
    set(await iapi.removeListed(season.id, one.id))
    close()
  })
  return (
    <Editor title={one.name} dirty={JSON.stringify(form) !== JSON.stringify(was)} valid={!!form.name.trim()} close={close}
      // Only what was changed here: the applicant may have changed the rest.
      save={async () => set(await iapi.saveListed(season.id, one.id, { name: form.name.trim(), email: form.email.trim(),
        out: form.out === was.out ? undefined : form.out, day: form.day === was.day || form.out ? undefined : form.day }))}
      more={<Button type="button" kind="ghost" icon="trash" busy={remove.busy} onClick={() => void remove.run()}>Delete</Button>}>
      <Field label="Name" value={form.name} required maxLength={100} onChange={(e) => setForm({ ...form, name: e.target.value })} />
      <Field label="Email" type="email" value={form.email} maxLength={254} onChange={(e) => setForm({ ...form, email: e.target.value })} />
      <TheirLink p={one} sent={!!one.invitedAt} renew={async () => set(await iapi.newDatesLink(season.id, one.id))}
        mail={season.mail && one.email && !over && one.state !== 'out' && season.days.some((d) => d.places > 0 && d.until >= now) ? async () => {
          const r = await iapi.invite(season.id, one.id)
          set(r.season)
          toast(sentText(r))
        } : undefined} />
      {!form.out && (
        <div className="field"><label htmlFor="iv-day">Interview day</label>
          <select id="iv-day" value={form.day} onChange={(e) => setForm({ ...form, day: Number(e.target.value) })}>
            {!over && <option value={0}>None</option>}
            {season.days.filter((d) => d.day >= now || d.id === one.day).map((d) => <option key={d.id} value={d.id}>{`${dateOf(d.day)}, ${d.title}`}</option>)}
          </select>
        </div>
      )}
      <div className="iv-switch"><span>Does not come</span><Switch label="Does not come" checked={form.out} onChange={(out) => setForm({ ...form, out })} /></div>
      {one.day && <div className="iv-link"><Link className="btn btn-secondary" href={`/meetings/interviews/${one.day}`}>Open the interview day</Link></div>}
      <ErrorText error={remove.error} />
    </Editor>
  )
}

function Days({ season, set }: Edit) {
  const [adding, setAdding] = useState<'new' | 'there' | number | null>(null)
  const one = season.days.find((d) => d.id === adding)
  return (
    <section className="mtg-group" aria-label="Days">
      <div className="iv-head">
        <h2>{counted(season.days.length, 'day')}</h2>
        <Button kind="ghost" onClick={() => setAdding('there')}>Add an existing day</Button>
        <Button icon="plus" onClick={() => setAdding('new')}>New interview day</Button>
      </div>
      {season.days.length ? (
        <ul className="card" data-surface="card">
          {season.days.map((d) => (
            <DayRow key={d.id} d={d} more={d.places > 0 && [`${counted(d.places, 'place')} until ${dateOf(d.until)}`, d.waiting > 0 && `${d.waiting} waiting`].filter(Boolean).join(' · ')}>
              {d.changes > 0 && <Badge tone="accent">{counted(d.changes, 'change')}</Badge>}
              <Button aria-label={`Places on ${dateOf(d.day)}`} onClick={() => setAdding(d.id)}>Places</Button>
            </DayRow>
          ))}
        </ul>
      ) : <Empty icon="calendar" text="No interview days" />}
      {one && <Places key={one.id} season={season} set={set} day={one} close={() => setAdding(null)} />}
      {adding === 'new' && <NewDay season={season.id} onClose={() => setAdding(null)} />}
      {adding === 'there' && <Existing season={season} set={set} close={() => setAdding(null)} />}
    </section>
  )
}

// Places opens a day to applicants, or closes it.
function Places({ season, set, day, close }: Edit & { day: Season['days'][number]; close: () => void }) {
  const [was] = useState(() => (day.places ? String(day.places) : ''))
  const [places, setPlaces] = useState(was)
  const n = Number(places)
  return (
    <Editor title={dateOf(day.day)} dirty={places !== was} valid={Number.isInteger(n) && n >= 0 && n <= 100} close={close} save={async () => set(await iapi.places(season.id, day.id, n))}>
      <Field label="Places for applicants to choose" type="number" inputMode="numeric" min={0} max={100} placeholder="Not open" autoFocus value={places} onChange={(e) => setPlaces(e.target.value)} />
    </Editor>
  )
}

// Existing are the days that are in no season yet; a press puts one in.
function Existing({ season, set, close }: Edit & { close: () => void }) {
  const { data, error } = useData(() => iapi.days().then((all) => all.filter((d) => !d.season)), [])
  const { rows, find, pager } = useRows(data, (d) => `${d.title} ${dateOf(d.day)}`, 'Search days', { own: true })
  const put = useAction(async (day: number) => {
    await iapi.putInSeason(day, season.id)
    set(await iapi.season(season.id))
    close()
  })
  return (
    <Dialog open title="Add an existing day" page="back" onClose={close}>
      <div className="stack">
        <ErrorText error={error ?? put.error} />
        {!data ? !error && <Loading /> : !data.length ? <Empty icon="calendar" text="Every interview day is in a season" /> : (
          <>
            {find}
            <ul className="iv-list">
              {rows.map((d) => <li key={d.id} className="iv-press"><button type="button" className="iv-what" disabled={put.busy} onClick={() => void put.run(d.id)}><b>{d.title}</b><span>{dateOf(d.day)} · {counted(d.applicants, 'applicant')}</span></button></li>)}
            </ul>
            {pager}
          </>
        )}
      </div>
    </Dialog>
  )
}
