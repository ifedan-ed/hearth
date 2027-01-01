// A call's extras (docs/decisions.md, "Talk's breakout rooms" and "A
// whiteboard in a call"): the Whiteboard, React, People, Polls and Breakout
// rooms controls among the call's, and what they show in the call: the board beside the videos
// or over them, the room this tab is in with the rooms' timer in the
// call's top bar, a host's broadcasts, the host's panels (Breakout rooms,
// People), reactions, and what a host turned off here. Mounted by
// LiveView.tsx among the controls once the call is on; its own chunk, so
// the call's view stays as light as it was. What it shows elsewhere in
// the call goes there by portals into the call's own parts (.call-top,
// .call-full, .call-controls; the board takes its place in the call's grid by
// extras.css), so LiveView carries nothing of it.
import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react'
import { createPortal } from 'react-dom'
import { LineIcon as Icon, lines } from '../../../ui/lineIcons'
import { Button, IconButton } from '../../../ui/ui'
import * as board from './board'
import * as bo from './breakouts'
import * as held from './held'
import * as live from './live'
import * as people from './people'
import * as polls from './polls'
import Panel, { Clock } from './BreakoutPanel'
import Reactions from './Reactions'
import { Ctl } from './LiveView'
import './extras.css'

// The board's drawing (Excalidraw, from notes' sketch chunk): fetched on
// the first press. Excalidraw reads where its fonts are as it loads
// (Hearth serves them, notes/SketchLoader.tsx).
const Board = lazy(() => {
  ;(window as unknown as { EXCALIDRAW_ASSET_PATH: string }).EXCALIDRAW_ASSET_PATH = '/assets/excalidraw/'
  return import('./Board')
})

const People = lazy(() => import('./People'))
const PollPanel = lazy(() => import('./PollPanel'))

// The icons only the extras use, drawn as the call's others are.
lines.emoji = 'M12 3.5a8.5 8.5 0 1 1 0 17 8.5 8.5 0 0 1 0-17ZM8.5 14.2a4.2 4.2 0 0 0 7 0M9 9.6v.6M15 9.6v.6'
lines.poll = 'M6 19.5v-7M12 19.5v-15M18 19.5v-10'
// A person beside a list: the two people are the breakout rooms'.
lines.users = 'M8 5.5a3 3 0 1 1 0 6 3 3 0 0 1 0-6ZM2.5 19a5.5 5.5 0 0 1 11 0M15.5 7H21M15.5 11.5H21M17 16h4'

// Recording the call: its control and the word that it is recorded.
const Recording = lazy(() => import('./Recording'))

export default function Extras() {
  const l = useSyncExternalStore(live.subscribe, live.getLive)
  const b = useSyncExternalStore(board.subscribe, board.getBoard)
  const plan = useSyncExternalStore(bo.subscribe, bo.getBreakouts)
  // hosted: this server hears the call's hosts. One with people of other
  // servers is not split; who hosts it is told by its moderation.
  const hosted = !!live.breakoutWay()
  const splittable = hosted && !live.isWhole()
  const { mod } = useSyncExternalStore(people.subscribe, people.getPeople)
  const view = b.view
  const off = useSyncExternalStore(held.subscribe, held.getHeld)
  // panel: the host's panel that is open, one at a time.
  const [panel, setPanel] = useState<'rooms' | 'people' | 'polls' | null>(null)
  const asked = useSyncExternalStore(polls.subscribe, polls.getPolls)
  const at = useRef<HTMLSpanElement>(null)
  const [parts, setParts] = useState<Record<'top' | 'full' | 'bar', Element | null>>({ top: null, full: null, bar: null })
  useLayoutEffect(() => {
    const full = at.current?.closest('.call-full') ?? null
    setParts({ full, top: full?.querySelector('.call-top') ?? null, bar: at.current?.closest('.call-controls') ?? null })
  }, [])
  // Follow the call: the board always, the plan where the call can be split.
  useEffect(() => {
    board.follow()
    held.follow()
    if (!splittable) return
    bo.follow()
    polls.follow()
  }, [l?.call?.id, splittable])
  const p = plan.plan
  // The host clears the board and splits the call; a direct call has no
  // host, so either person may clear its board.
  const host = splittable ? !!p?.host : true
  const hosting = splittable ? host : hosted && !!mod
  const ask = splittable ? host : hosted
  useEffect(() => { if (ask) people.follow() }, [l?.call?.id, ask])
  const part = l?.part ?? 0
  const openBoard = () => {
    if (view !== 'off') return board.setView('off')
    board.show()
  }
  return (
    <>
      <span ref={at} hidden />
      <Ctl big icon="sketch" label={view === 'off' ? 'Whiteboard' : 'Hide the whiteboard'} active={view !== 'off'} onClick={openBoard} />
      <Reactions full={parts.full} />
      {hosting && <Ctl big icon="users" label="People" active={panel === 'people'} onClick={() => setPanel(panel === 'people' ? null : 'people')} />}
      {splittable && (host || asked.polls.length > 0) && <Ctl big icon="poll" label="Polls" active={panel === 'polls'} onClick={() => setPanel(panel === 'polls' ? null : 'polls')} />}
      {splittable && host && <Ctl big icon="people" label="Breakout rooms" active={panel === 'rooms'} onClick={() => setPanel(panel === 'rooms' ? null : 'rooms')} />}
      {parts.bar && off && createPortal(<div className="call-held" role="status"><Icon name="lock" size={16} />{off}</div>, parts.bar)}
      <Suspense fallback={null}><Recording top={parts.top} /></Suspense>
      {parts.top && l && (live.lkRoom()?.remoteParticipants.size ?? 0) > 0 && createPortal(<Clock at={l.since} />, parts.top)}
      {parts.top && p && (p.open || part !== 0) && createPortal(<RoomLine part={part} endsAt={p.open ? p.endsAt : undefined} />, parts.top)}
      {parts.top && (splittable ? p?.locked : mod?.locked) && createPortal(<span className="call-locked" role="status">Locked</span>, parts.top)}
      {parts.top && hosting && createPortal(
        <button type="button" className="btn call-end-all" onClick={() => void bo.endForAll()}>End for everyone</button>, parts.top)}
      {parts.full && (plan.said.length > 0 || asked.fresh.length > 0) && createPortal(<Said said={plan.said} asked={asked} onPoll={() => setPanel('polls')} />, parts.full)}
      {parts.full && view !== 'off' && createPortal(
        <div className={`call-board ${view}`} data-surface="card">
          <Suspense fallback={null}>
            <Board board={board} full={view === 'full'} host={host} onView={board.setView} />
          </Suspense>
        </div>, parts.full)}
      {parts.full && splittable && host && panel === 'rooms' && createPortal(<Panel onClose={() => setPanel(null)} />, parts.full)}
      {parts.full && splittable && panel === 'polls' && createPortal(<Suspense><PollPanel host={host} onClose={() => setPanel(null)} /></Suspense>, parts.full)}
      {parts.full && hosting && panel === 'people' && createPortal(<Suspense><People onClose={() => setPanel(null)} /></Suspense>, parts.full)}
    </>
  )
}

// RoomLine says in the call's top bar which room this tab is in, and the
// time left on the rooms' timer.
function RoomLine({ part, endsAt }: { part: number; endsAt?: string }) {
  return (
    <span className="call-room-line" role="status">
      <Icon name="people" size={16} />
      <span>{bo.roomName(part)}</span>
      {endsAt && <Clock at={Date.parse(endsAt)} left />}
    </span>
  )
}

// Said shows the host's broadcasts, and polls not seen yet, over the call
// until dismissed.
function Said({ said, asked, onPoll }: { said: bo.Said[]; asked: ReturnType<typeof polls.getPolls>; onPoll: () => void }) {
  return (
    <div className="call-said" role="log" aria-label="Messages in the call">
      {said.map((s) => (
        <div key={s.at} className="call-said-item" data-surface="card">
          <span className="call-said-text"><strong>{s.name || 'Host'}</strong> {s.text}</span>
          <IconButton icon="x" label="Dismiss" onClick={() => bo.dismiss(s)} />
        </div>
      ))}
      {asked.polls.filter((p) => asked.fresh.includes(p.id)).slice(-3).map((p) => (
        <div key={p.id} className="call-said-item" data-surface="card">
          <span className="call-said-text"><strong>{p.closed ? 'Poll closed' : `${p.byName || 'Host'} asks`}</strong> {p.q}</span>
          <Button onClick={onPoll}>{p.closed ? 'Results' : 'Vote'}</Button>
          <IconButton icon="x" label="Dismiss" onClick={() => polls.seen(p.id)} />
        </div>
      ))}
    </div>
  )
}
