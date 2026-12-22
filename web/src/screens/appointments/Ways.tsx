// How to meet, in a booking page's editor: every way there is with a tick
// box, what a ticked one needs under it (a place, a number, a link, the
// account it uses), and arrows to set the order visitors see them in. A
// visitor picks one when several are ticked.
import { Icon, type IconName } from '../../ui/icons'
import { Button, Field, IconButton, Switch } from '../../ui/ui'
import { ConferenceStatus, type useConferences } from '../shared/ConferenceChoices'
import { providerName } from '../shared/providers'
import { move, rowKey, wayName, type Row, type Way } from './ways'

const icons: Record<Way['kind'], IconName> = {
  place: 'place', call: 'phone', callMe: 'phone', talk: 'video', plugnmeet: 'video', conference: 'video', link: 'link',
}

type Props = {
  rows: Row[]
  onChange: (rows: Row[]) => void
  services: ReturnType<typeof useConferences>
  // What stops a ticked way from being saved, by its key ("" fine).
  problem: (r: Row) => string
  offered: (r: Row) => boolean
  // The server can record plugNmeet meetings.
  recorder: boolean
  // The page had it when the editor opened: it stays in the list, off,
  // when it can no longer be ticked, never gone from under the pointer.
  had: (r: Row) => boolean
}

export function Ways({ rows, onChange, services, problem, offered, recorder, had }: Props) {
  const shown = rows.filter((r) => r.on || offered(r) || had(r))
  const ticked = rows.filter((r) => r.on)
  return (
    <>
      <ul className="appt-ways">
        {shown.map((r) => {
          const key = rowKey(r.way), name = wayName(r.way), wrong = problem(r)
          const set = (way: Partial<Way>) => onChange(rows.map((x) => (x === r ? { ...r, way: { ...r.way, ...way } } : x)))
          const account = r.way.kind === 'conference' ? services.options.find((o) => o.provider === r.way.provider) : undefined
          // Ticking a service takes the account connected now; one saved
          // before is never changed for another without being asked.
          const tick = (on: boolean) => onChange(rows.map((x) => (x === r
            ? { ...r, on, way: on && account && !r.way.connectionId ? { ...r.way, connectionId: account.value.split(':')[2] || undefined } : r.way } : x)))
          return (
            <li key={key} className="appt-way">
              <div className="appt-way-head">
                <label className="check-row">
                  <input type="checkbox" checked={r.on} disabled={!r.on && (!!account?.disabled || !offered(r))} onChange={(e) => tick(e.target.checked)} />
                  <Icon name={icons[r.way.kind]} size={20} />
                  <span>{r.on ? name : account?.disabled ? account.label : offered(r) ? name : `${name} (unavailable)`}</span>
                </label>
                {r.on && ticked.length > 1 && (
                  <span className="appt-way-order">
                    <IconButton type="button" icon="arrowUp" label={`Move ${name} up`} disabled={r === ticked[0]} onClick={() => onChange(move(rows, key, -1))} />
                    <IconButton type="button" icon="arrowDown" label={`Move ${name} down`} disabled={r === ticked[ticked.length - 1]} onClick={() => onChange(move(rows, key, 1))} />
                  </span>
                )}
              </div>
              {r.on && (r.way.kind === 'place' || r.wide) && (
                <Field label="Location" value={r.way.location ?? ''} required={r.way.kind === 'place'} maxLength={2000} onChange={(e) => set({ location: e.target.value })} />
              )}
              {r.on && r.way.kind === 'plugnmeet' && (recorder || r.way.recording) && (
                <label className="check-row"><Switch checked={!!r.way.recording} onChange={(v) => set({ recording: v || undefined })} label="Allow recording" /> Allow recording</label>
              )}
              {r.on && r.way.kind === 'callMe' && (
                <Field label="Your number" type="tel" required value={r.way.phone ?? ''} maxLength={40} placeholder="+44 20 7946 0000" pattern="\s*(\+|00).*"
                  title="With the country code, as in +44 20 7946 0000" onChange={(e) => set({ phone: e.target.value })} />
              )}
              {r.on && r.way.kind === 'link' && (
                <Field label="Video link" type="url" required value={r.way.link ?? ''} maxLength={2000} placeholder="https://" onChange={(e) => set({ link: e.target.value })} />
              )}
              {r.on && !wrong && account?.email && <span className="field-value"><bdi>{account.email}</bdi></span>}
              {r.on && wrong && <p className="appt-way-wrong" role="status">{wrong}</p>}
              {r.on && wrong && account && !account.disabled && (
                <div className="actions"><Button type="button" onClick={() => set({ connectionId: account.value.split(':')[2] })}>Use the new {providerName(account.provider) === 'BigBlueButton' ? 'server' : 'account'}</Button></div>
              )}
            </li>
          )
        })}
      </ul>
      <ConferenceStatus services={{ ...services, provider: undefined, selected: undefined, replacement: undefined }} />
    </>
  )
}
