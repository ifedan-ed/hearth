// The people in the call, for its hosts (people.ts): what the others may
// use, the lock, Mute everyone, and each person with how long they have spoken, a
// raised hand, their microphone (pressed: muted) and a menu for the rest.
// While the call is split it lists those in the host's own room; the
// settings and Mute everyone are for every room. A panel as the breakout
// rooms' (extras.css). Its own chunk, loaded on the first press.
import { useEffect, useState, useSyncExternalStore } from 'react'
import { Track, type Participant } from 'livekit-client'
import { useRows } from '../../../ui/find'
import { Icon } from '../../../ui/icons'
import { RowMenu, type MenuAction } from '../../../ui/rowmenu'
import { Button, Dialog, ErrorText, IconButton, Switch, useAction } from '../../../ui/ui'
import * as live from './live'
import { guestMark } from './names'
import * as people from './people'
import './people.css'

const USES = [['mic', 'Microphone', 'May speak'], ['camera', 'Camera', 'May use the camera'], ['screen', 'Share screen', 'May share the screen']] as const

const on = (p: Participant, source: Track.Source) => {
  const pub = p.getTrackPublication(source)
  return !!pub && !pub.isMuted
}

// length is a time as m:ss, or h:mm:ss.
function length(ms: number) {
  const s = Math.floor(ms / 1000)
  const two = (n: number) => String(n % 60).padStart(2, '0')
  return s < 3600 ? `${Math.floor(s / 60)}:${two(s)}` : `${Math.floor(s / 3600)}:${two(Math.floor(s / 60))}:${two(s)}`
}

export default function People({ onClose }: { onClose: () => void }) {
  const l = useSyncExternalStore(live.subscribe, live.getLive)
  const { mod } = useSyncExternalStore(people.subscribe, people.getPeople)
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; who: number } | null>(null)
  const [removing, setRemoving] = useState<{ who: number; name: string } | null>(null)
  const act = useAction(people.act)
  const [now, tick] = useState(Date.now)
  useEffect(() => {
    const t = setInterval(() => tick(Date.now()), 1000)
    return () => clearInterval(t)
  }, [])
  const room = live.lkRoom()
  // l redraws this as the call does: someone came or left, muted, spoke.
  const all: Participant[] = room ? [room.localParticipant, ...[...room.remoteParticipants.values()].sort((a, b) => (a.name ?? '').localeCompare(b.name ?? ''))] : []
  const list = useRows(all, (p) => p.name ?? '', 'Find people', { own: true, size: 20 })
  // A meeting's page has no chat (Way): one removed there is turned away.
  const meeting = l?.room === 0
  const actions = (p: Participant): MenuAction[] => {
    const who = Number(p.identity)
    const host = !!mod?.hosts.includes(who)
    const allowed = mod?.allowed.find((a) => a.who === who)
    return [
      { label: 'Turn camera off', icon: 'videoOff', hidden: !on(p, Track.Source.Camera), run: () => void act.run({ do: 'mute', source: 'camera', who }) },
      { label: 'Stop sharing', icon: 'screenShare', hidden: !on(p, Track.Source.ScreenShare), run: () => void act.run({ do: 'mute', source: 'screen', who }) },
      ...USES.map(([source, , label]) => ({
        label, checked: !!allowed?.[source], hidden: host || !mod || mod.others[source],
        run: () => void act.run({ do: 'allow', source, who, on: !allowed?.[source] }),
      })),
      { label: 'Remove from the call', icon: 'x' as const, danger: true, hidden: host, run: () => meeting ? setRemoving({ who, name: p.name ?? '' }) : void act.run({ do: 'remove', who }) },
    ]
  }
  const open = menu && all.find((p) => Number(p.identity) === menu.who)
  return (
    <section className="call-panel" aria-label="People" data-surface="panel">
      <header className="call-panel-head">
        <h2>People <span className="call-people-count">{all.length}</span></h2>
        <IconButton icon="x" label="Close" onClick={onClose} />
      </header>
      <div className="call-panel-body">
        {mod && <>
          <div className="call-use">
            <span>Lock the call<span className="call-person-more">Nobody new can join</span></span>
            <Switch label="Lock the call" checked={mod.locked} disabled={act.busy} onChange={(on) => void act.run({ do: 'lock', on })} />
          </div>
          <h3 className="call-people-head">Others may use</h3>
          {USES.map(([source, label]) => (
            <div key={source} className="call-use">
              <span>{label}</span>
              <Switch label={label} checked={mod.others[source]} disabled={act.busy} onChange={(v) => void act.run({ do: 'set', source, on: v })} />
            </div>
          ))}
          {!live.isWhole() && <div className="call-use">
            <span>Whiteboard</span>
            <Switch label="Whiteboard" checked={mod.board} disabled={act.busy} onChange={(on) => void act.run({ do: 'board', on })} />
          </div>}
          <div className="actions"><Button icon="micOff" busy={act.busy} onClick={() => void act.run({ do: 'mute', source: 'mic' })}>Mute everyone</Button></div>
          <ErrorText error={act.error} />
        </>}
        {list.find}
        <ul className="call-people">
          {list.rows.map((p) => {
            const who = Number(p.identity)
            const name = p.name || p.identity
            const mic = on(p, Track.Source.Microphone)
            return (
              <li key={p.identity} data-who={who}>
                <span className="call-person">
                  <span className="call-room-name">{name}{guestMark(who)}{p.isLocal && ' (you)'}</span>
                  <span className="call-person-more">{mod?.hosts.includes(who) ? 'Host, spoke ' : 'Spoke '}<span>{length(people.spoke.of(p.identity, now))}</span></span>
                </span>
                {p.attributes.hand === '1' && <Icon name="hand" size={18} label="Hand raised" />}
                {p.isLocal ? null : <>
                  <IconButton icon={mic ? 'micOn' : 'micOff'} label={mic ? `Mute ${name}` : `${name} is muted`} disabled={!mic} onClick={() => void act.run({ do: 'mute', source: 'mic', who })} />
                  {actions(p).some((a) => a !== 'sep' && !a.hidden) && <IconButton icon="more" label={`Actions for ${name}`} aria-haspopup="menu" aria-expanded={menu?.who === who} onClick={(e) => {
                    const r = e.currentTarget.getBoundingClientRect()
                    setMenu({ at: { x: r.right - 220, y: r.bottom }, who })
                  }} />}
                </>}
              </li>
            )
          })}
        </ul>
        {list.pager}
        {!!mod?.removed.length && <>
          <h3 className="call-people-head">Removed from the call</h3>
          <ul className="call-people">
            {mod.removed.map((p) => (
              <li key={p.who}>
                <span className="call-room-name">{p.name}</span>
                <Button aria-label={`Let ${p.name} back in`} onClick={() => void act.run({ do: 'return', who: p.who })}>Let back in</Button>
              </li>
            ))}
          </ul>
        </>}
      </div>
      {menu && open && <RowMenu at={menu.at} actions={actions(open)} close={() => setMenu(null)} />}
      {removing && (
        <Dialog open title={`Remove ${removing.name}?`} onClose={() => setRemoving(null)}>
          <p>They leave the call and cannot come back.</p>
          <div className="actions">
            <Button autoFocus onClick={() => setRemoving(null)}>Cancel</Button>
            <Button kind="danger" busy={act.busy} onClick={() => void act.run({ do: 'remove', who: removing.who }).then(() => setRemoving(null))}>Remove</Button>
          </div>
        </Dialog>
      )}
    </section>
  )
}
