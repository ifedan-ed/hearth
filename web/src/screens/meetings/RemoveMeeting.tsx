// Delete, for any line of Meetings and any meeting opened: one dialog that
// offers what can be done with this one. An event with a link of its own
// leaves this page only, or its calendar too; a meeting the person holds is
// ended, or deleted with its event; one they were invited to leaves their
// page; a past one of theirs is deleted with who came. A booking is
// cancelled where it is kept, in Appointments. An event is deleted by
// Calendar's own request, so its guests hear of it and a series asks which
// times as they do there.
import { useState } from 'react'
import { api, ApiError } from '../../api/client'
import { useData } from '../../lib/data'
import { forget } from '../../lib/seen'
import { Link } from '../../lib/router'
import { Icon, type IconName } from '../../ui/icons'
import { Button, Dialog, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { capi, type Occ, type Scope } from '../calendar/capi'
import { ScopeChoices } from '../calendar/Scope'
import { bookingPage, has, mapi, type Detail, type Meeting } from './mapi'

type Way = { onClose: () => void; onDone: () => void }

// RemoveMeeting is open while there is an m: a line of the lists, or a
// meeting with all about it.
export function RemoveMeeting({ m, ...way }: { m: Meeting | Detail | null } & Way) {
  return <Dialog open={!!m} title="Delete" onClose={way.onClose}>{m && <Ways key={m.key} m={m} {...way} />}</Dialog>
}

// inCalendar is a meeting's event as Calendar shows it that day: the time
// of a series it is, and the version it has now.
async function inCalendar(m: Detail): Promise<Occ> {
  const start = Date.parse(m.start), [, calendar, uri] = /^(\d+)\/(.*)\/$/.exec(m.event!)!
  const found = (await capi.events(start, Math.max(Date.parse(m.end), start + 60_000))).filter((o) => o.calendarId === Number(calendar) && o.uri === uri)
  const occ = found.find((o) => Date.parse(o.start) === start) ?? found[0]
  if (!occ) throw new ApiError(404, 'not_found', 'This event is not in Calendar any more')
  return occ
}

function Ways({ m, onClose, onDone }: { m: Meeting | Detail } & Way) {
  const { data: d, error, reload } = useData<Detail>(async () => ('past' in m ? m : mapi.get(m.key)), [m.key])
  // The series whose times are asked about.
  const [series, setSeries] = useState<Occ | null>(null)
  const act = useAction(async (run: () => Promise<unknown>, said: string) => {
    await run()
    // Meetings and the calendar's days, whichever request it was.
    forget('meetings:')
    forget('events:')
    toast(said)
    onDone()
  })
  const erase = (o: Occ, scope: Scope) => capi.remove(o.calendarId, o.uri, scope, o.recurrenceId, o.etag)
  const look = useAction(async (d: Detail) => {
    const occ = await inCalendar(d)
    if (occ.recurring && occ.recurrenceId) setSeries(occ)
    else await act.run(() => erase(occ, 'all'), 'Deleted')
  })
  const busy = act.busy || look.busy
  if (error) return <NotNow error={error} retry={reload} />
  if (!d) return <Loading />
  const failed = <ErrorText error={act.error ?? look.error} />
  if (series) return <><ScopeChoices disabled={busy} done={(s) => void act.run(() => erase(series, s), 'Deleted')} />{failed}</>
  if (d.canDelete) {
    return (
      <>
        <p>{`Delete “${d.title}” from everyone’s past meetings, with who came?${d.files.length ? ' Its recordings stay in your files.' : ''}`}</p>
        {failed}
        <div className="actions">
          <Button onClick={onClose} autoFocus>Cancel</Button>
          <Button kind="danger" busy={busy} onClick={() => void act.run(() => mapi.remove(d.key), 'Deleted')}>Delete</Button>
        </div>
      </>
    )
  }
  const booking = bookingPage(d)
  const event = !!d.event && has('calendar')
  const mine = d.organising && !!d.token
  const stays = d.event ? 'It stays in Calendar' : ''
  return (
    <>
      <p>{d.title}</p>
      <div className="scope-choices">
        {booking ? <Link className="btn btn-secondary" href={booking}><Icon name="appointments" size={18} /><span>{d.past ? 'Delete in Appointments' : 'Cancel in Appointments'}</span></Link>
          : mine ? <Choice icon={d.now ? 'hangUp' : 'videoOff'} name={d.now ? 'End meeting' : 'Cancel meeting'} more={[d.repeats && 'All its times', stays].filter(Boolean).join('. ')} disabled={busy}
              run={() => void act.run(() => api('POST', `/talk/meet/${d.token}/end`), d.now ? 'Meeting ended' : 'Meeting cancelled')} />
            : <Choice icon="x" name="Remove from Meetings" more={stays} disabled={busy} run={() => void act.run(() => mapi.hide(d.key), 'Removed from Meetings')} />}
        {/* A meeting they were invited to stays listed while its organiser
            has them on it, whatever they do to their copy of the event. */}
        {!booking && event && (mine || !d.token) && <Choice icon="trash" name="Delete from Calendar too" danger disabled={busy} run={() => void look.run(d)} />}
      </div>
      {failed}
    </>
  )
}

// Choice is one thing that can be done, and under it what stays.
function Choice({ icon, name, more, danger, disabled, run }: { icon: IconName; name: string; more?: string; danger?: boolean; disabled: boolean; run: () => void }) {
  return (
    <Button kind={danger ? 'danger' : 'secondary'} icon={icon} className="mtg-choice" disabled={disabled} onClick={run}>
      {name}{more && <small>{more}</small>}
    </Button>
  )
}
