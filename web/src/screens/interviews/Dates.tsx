// An applicant's own page to choose their interview date
// (/interview/dates/<token>; docs/interviews-plan.md, "A season"): the days
// they can have, the one they have, and the full one they wait for. Their link
// is who they are. Of others the page knows only that a day is full.
import { useCallback, useEffect, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { useUsable } from '../../lib/usable'
import { ask, Asker, Badge, Button, ErrorText, Loading, useAction } from '../../ui/ui'
import { format, formatDay } from '../calendar/tz'
import { Frame, Shut } from './Frame'
import { zoneName } from './iapi'

type Page = Schemas['InterviewDates']
type Option = Schemas['InterviewDateOption']

// A day is written in its own zone, as in the mail and in the calendar.
const dayOf = (d: Option) => format(Date.parse(d.start), d.zone, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' })
const timeOf = (d: Option) => `From ${format(Date.parse(d.start), d.zone, { hour: 'numeric', minute: '2-digit' })}, ${zoneName(d.zone)} time`
const until = (d: Option) => formatDay(d.until, { day: 'numeric', month: 'long' })

export default function Dates({ token }: { token: string }) {
  const base = `/interview-dates/${encodeURIComponent(token)}`
  const [page, setPage] = useState<Page | null>(null)
  const [error, setError] = useState<unknown>(null)
  useUsable(!!page || !!error)
  const load = useCallback(() => api<Page>('GET', base).then((p) => { setPage(p); setError(null) }, setError), [base])
  useEffect(() => {
    void load()
    const seen = () => { if (document.visibilityState === 'visible') void load() }
    document.addEventListener('visibilitychange', seen)
    return () => document.removeEventListener('visibilitychange', seen)
  }, [load])
  useEffect(() => { document.title = page ? `${page.title} - Hearth Suite` : 'Hearth Suite' }, [page?.title])
  const act = useAction(async (f: () => Promise<Page>) => {
    try {
      setPage(await f())
    } catch (e) {
      // Full or closed since: the page shows it as it is now.
      await load()
      throw e
    }
  })
  if (error && !page) return <Shut error={error} />
  if (!page) return <Frame><Loading /></Frame>

  const own = page.days.find((d) => d.id === page.day)
  const others = page.days.filter((d) => d !== own)
  const choose = (d: Option) => act.run(() => api<Page>('PUT', base, { day: d.id }))
  const wait = async (d: Option) => {
    if (own && !(await ask(`Wait for ${dayOf(d)}? When a place becomes free you move there from ${dayOf(own)}.`, 'Wait', false))) return
    await act.run(() => api<Page>('PUT', base, { day: d.id, wait: true }))
  }
  const cancel = async () => {
    if (!(await ask(own ? `Cancel your interviews on ${dayOf(own)}?` : 'You’re not coming to the interviews?', own ? 'Cancel interviews' : 'I’m not coming'))) return
    await act.run(() => api<Page>('DELETE', base))
  }
  return (
    <Frame>
      <div className="iv-hello">
        <h1>{page.name}</h1>
        <p>{page.title}, organised by {page.organiser}</p>
      </div>
      <div className="iv-dates">
        <ErrorText error={act.error} />
        <section className="card iv-next" data-surface="card" aria-label="Your date">
          {own ? (
            <>
              <span className="muted">Your interview date</span>
              <h2 className="iv-over">{dayOf(own)}</h2>
              <p>{timeOf(own)}</p>
              <p className="muted">{own.open ? `Can be changed until ${until(own)}` : 'Can no longer be changed'}</p>
            </>
          ) : <h2 className="iv-over">{page.out ? 'You’re not coming to the interviews' : page.wait ? 'You are on a waiting list' : others.length ? 'Choose your interview date' : 'No date can be chosen now'}</h2>}
          {!page.out && (!own || own.open) && <div className="iv-link"><Button kind="ghost" busy={act.busy} onClick={() => void cancel()}>{own ? 'Cancel interviews' : 'I’m not coming'}</Button></div>}
        </section>
        {others.length > 0 && (
          <section aria-label="Days">
            <div className="iv-head"><h2>{own ? 'Other days' : 'Days'}</h2></div>
            <ul className="card iv-list" data-surface="card">
              {others.map((d) => (
                <li key={d.id}>
                  <span className="iv-what"><b>{dayOf(d)}</b><span>{timeOf(d)}</span>{d.open && <span>Until {until(d)}</span>}</span>
                  {d.id === page.wait ? <><Badge tone="accent">Waiting</Badge><Button busy={act.busy} aria-label={`Stop waiting for ${dayOf(d)}`} onClick={() => void act.run(() => api<Page>('DELETE', `${base}/wait`))}>Stop</Button></>
                    : d.full ? <><Badge>Full</Badge><Button busy={act.busy} aria-label={`Wait for ${dayOf(d)}`} onClick={() => void wait(d)}>Wait</Button></>
                      : <Button kind={own ? 'secondary' : 'primary'} busy={act.busy} aria-label={`Choose ${dayOf(d)}`} onClick={() => void choose(d)}>Choose</Button>}
                </li>
              ))}
            </ul>
          </section>
        )}
      </div>
      <Asker />
    </Frame>
  )
}
