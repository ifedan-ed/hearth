// One meeting: when and with whom, the way in while there is one, its
// recordings, and who came where Hearth knows it. Only its organiser sees
// who came, may give a recording to the people invited (an ordinary share
// of the file) and may delete the meeting from the list.
import { useState, type ReactNode } from 'react'
import { currentBoot } from '../../lib/boot'
import { useData } from '../../lib/data'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { NoAccess } from '../../shell/noaccess'
import { Icon } from '../../ui/icons'
import { ask, Avatar, Button, Copy, ErrorText, Loading, Page, toast, useAction } from '../../ui/ui'
import { dayOf, format, wallAt } from '../calendar/tz'
import { timeSpan } from '../appointments/time'
import { JoinButton } from './JoinButton'
import { address, lengthText, mapi, serviceName, zoneOf, type Detail, type Person, type Recording } from './mapi'

// Where it is shown: a page of its own, or the pane beside the list of past
// meetings, whose headings are a step lower.
type Place = { pane?: boolean; onDeleted?: () => void }

export function MeetingDetail({ id, ...place }: { id: string } & Place) {
  const { data: m, error, setData } = useData(() => mapi.get(id), [id])
  useUsable(!!m || !!error)
  if (error) return <NoAccess what="meeting" error={error} />
  if (!m) return place.pane ? <div className="mtg-pane"><Loading /></div> : <Page title="Meeting" back={<Back />}><Loading /></Page>
  return <Shown m={m} setData={setData} {...place} />
}

const Back = ({ past }: { past?: boolean }) => (
  <Link className="icon-btn" href={past ? '/meetings/past' : '/meetings'} aria-label="Back to meetings"><Icon name="back" /></Link>
)

// has: the person has this app. One that is switched off is no place to go.
const has = (id: string) => !!currentBoot()?.apps?.some((a) => a.id === id)

// Part is one section of a meeting under its heading.
function Part({ name, pane, children }: { name: string; pane?: boolean; children: ReactNode }) {
  const Heading = pane ? 'h3' : 'h2'
  return <section className="mtg-group" aria-label={name}><Heading>{name}</Heading>{children}</section>
}

function Shown({ m, setData, pane, onDeleted }: { m: Detail; setData: (d: Detail) => void } & Place) {
  const zone = zoneOf(m.zone)
  const start = Date.parse(m.start)
  // Of another service's meeting Hearth knows only who went there from its page.
  const camePart = m.service === 'talk' ? 'Who came' : 'Joined from Hearth'
  const remove = useAction(async () => {
    const kept = m.files.length ? ' Its recordings stay in your files.' : ''
    if (!(await ask(`Delete “${m.title}” from your past meetings, with who came?${kept}`, 'Delete'))) return
    await mapi.remove(m.key)
    toast('Deleted')
    if (onDeleted) onDeleted()
    else navigate('/meetings/past', true)
  })
  const body = (
    <>
      <div className="mtg-head">
        <p className="mtg-date">{format(start, zone, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' })}</p>
        <p className="muted">{[timeSpan(m.start, m.end, zone, false), lengthText(m)].filter(Boolean).join(' · ')}{m.repeats && ' · Repeats'}</p>
        <p className="muted">{serviceName(m)}{m.organiser && ` · ${m.organising ? 'You organise' : `Organised by ${m.organiser}`}`}</p>
        <div className="mtg-acts">
          {!m.past && <JoinButton m={m} primary />}
          {m.event && has('calendar') && <Link className="btn btn-secondary" href={`/calendar/day/${dayOf(wallAt(start, zone))}?event=${encodeURIComponent(m.event)}`}><Icon name="calendar" size={18} /><span>Open in Calendar</span></Link>}
          {!!m.booking && has('appointments') && <Link className="btn btn-secondary" href={`/appointments/bookings${m.past ? '/past' : ''}?booking=${m.booking}`}><Icon name="appointments" size={18} /><span>Open booking</span></Link>}
        </div>
        {!m.past && address(m) && <Copy value={address(m)} label="Meeting link" />}
      </div>
      {(m.files.length > 0 || m.recordingComing || m.recordingLikely) && <Part name="Recordings" pane={pane}><Recordings m={m} zone={zone} setData={setData} /></Part>}
      {m.counted && (!!m.came?.length || m.past) && (
        <Part name={camePart} pane={pane}>
          {m.came?.length ? <People list={m.came} /> : <p className="muted mtg-none">Nobody</p>}
        </Part>
      )}
      {m.invited.length > 0 && (
        <Part name="Invited" pane={pane}><People list={m.invited} /></Part>
      )}
      {m.canDelete && (
        <div className="mtg-foot">
          <ErrorText error={remove.error} />
          <Button kind="ghost" icon="trash" busy={remove.busy} onClick={() => void remove.run()}>Delete</Button>
        </div>
      )}
    </>
  )
  if (pane) return <section className="mtg-pane" aria-label={m.title}><h2>{m.title}</h2>{body}</section>
  return <Page title={m.title} back={<Back past={m.past} />}>{body}</Page>
}

// People: names with their picture's initials, a guest marked as one.
function People({ list }: { list: Person[] }) {
  return (
    <ul className="card mtg-people" data-surface="card">
      {list.map((p, i) => (
        <li key={i}><Avatar name={p.name} size={28} /><span>{p.name}</span>{p.guest && <span className="muted">Guest</span>}</li>
      ))}
    </ul>
  )
}

function Recordings({ m, zone, setData }: { m: Detail; zone: string; setData: (d: Detail) => void }) {
  const [target, setTarget] = useState(0)
  const share = useAction(async (file: number) => {
    setTarget(file)
    const names = m.invited.map((p) => p.name)
    const who = names.length > 3 ? `the ${names.length} people invited` : new Intl.ListFormat(undefined, { type: 'conjunction' }).format(names)
    if (!(await ask(`Let ${who} watch this recording? It is shared from your files.`, 'Share', false))) return
    setData(await mapi.shareRecording(m.key, file))
    toast('Shared')
  })
  return (
      <ul className="card" data-surface="card">
        {m.files.map((r) => (
          <li key={r.file} className="mtg-rec">
            <span className="mtg-film" aria-hidden><Icon name="film" size={24} /></span>
            <span className="mtg-what">
              <Link className="mtg-title" href={`/files/id/${r.file}`}>{r.name}</Link>
              <span className="mtg-line">{[format(Date.parse(r.recordedAt), zone, { hour: '2-digit', minute: '2-digit' }), seen(m, r)].filter(Boolean).join(' · ')}</span>
              {target === r.file && <ErrorText error={share.error} />}
            </span>
            {m.organising && r.waiting > 0 && <Button icon="share" busy={share.busy && target === r.file} aria-label={`Share ${r.name} with the people invited`} onClick={() => void share.run(r.file)}>Share</Button>}
          </li>
        ))}
        {m.recordingComing && <li className="mtg-rec"><span className="mtg-film" aria-hidden><Icon name="clock" size={24} /></span><span className="mtg-what">On its way to your files</span></li>}
        {/* The service says nothing until its video is ready, not even whether
            anyone pressed record. */}
        {!m.recordingComing && m.recordingLikely && <li className="mtg-rec"><span className="mtg-film" aria-hidden><Icon name="clock" size={24} /></span><span className="mtg-what">If it was recorded, the video is being made</span></li>}
      </ul>
  )
}

// seen says who of the people invited can watch a recording.
function seen(m: Detail, r: Recording) {
  if (!m.organising) return ''
  if (!r.shared) return 'Only you'
  return r.waiting ? `Shared with ${r.shared} of ${r.shared + r.waiting} invited` : 'Shared with everyone invited'
}
