// A call's extras (docs/decisions.md, "Talk's breakout rooms" and "A
// whiteboard in a call"): the Whiteboard and Breakout rooms controls among
// the call's, and what they show in the call: the board beside the videos
// or over them, the room this tab is in with the rooms' timer in the
// call's top bar, a host's broadcasts, and the host's panel. Mounted by
// LiveView.tsx among the controls once the call is on; its own chunk, so
// the call's view stays as light as it was. What it shows elsewhere in
// the call goes there by portals into the call's own parts (.call-top,
// .call-full; the board takes its place in the call's grid by
// extras.css), so LiveView carries nothing of it.
import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react'
import { createPortal } from 'react-dom'
import { handheld } from '../../../lib/viewport'
import { Icon } from '../../../ui/icons'
import { IconButton } from '../../../ui/ui'
import * as board from './board'
import * as bo from './breakouts'
import * as live from './live'
import Panel, { Clock } from './BreakoutPanel'
import { Ctl } from './LiveView'
import './extras.css'

// The board's drawing (Excalidraw, from notes' sketch chunk): fetched on
// the first press. Excalidraw reads where its fonts are as it loads
// (Hearth serves them, notes/SketchLoader.tsx).
const Board = lazy(() => {
  ;(window as unknown as { EXCALIDRAW_ASSET_PATH: string }).EXCALIDRAW_ASSET_PATH = '/assets/excalidraw/'
  return import('./Board')
})

// View is how the board shows here: not at all, beside the videos, or
// over them.
type View = 'off' | 'side' | 'full'

export default function Extras() {
  const l = useSyncExternalStore(live.subscribe, live.getLive)
  const b = useSyncExternalStore(board.subscribe, board.getBoard)
  const plan = useSyncExternalStore(bo.subscribe, bo.getBreakouts)
  const splittable = !!live.breakoutWay()
  const [view, setView] = useState<View>('off')
  const [panel, setPanel] = useState(false)
  const at = useRef<HTMLSpanElement>(null)
  const [parts, setParts] = useState<{ top: Element | null; full: Element | null }>({ top: null, full: null })
  useLayoutEffect(() => {
    const full = at.current?.closest('.call-full') ?? null
    setParts({ full, top: full?.querySelector('.call-top') ?? null })
  }, [])
  // Follow the call: the board always, the plan where the call can be split.
  useEffect(() => {
    board.follow()
    if (splittable) bo.follow()
  }, [l?.call?.id, splittable])
  // Someone opened the board in this room: it shows here too, beside the
  // videos (over them on a phone); a move to another room starts closed.
  const shown = b.shown
  useEffect(() => {
    if (shown) setView((v) => (v === 'off' ? (handheld() ? 'full' : 'side') : v))
    else setView('off')
  }, [shown])
  const p = plan.plan
  // The host clears the board and splits the call; a direct call has no
  // host, so either person may clear its board.
  const host = splittable ? !!p?.host : true
  const part = l?.part ?? 0
  const openBoard = () => {
    if (view !== 'off') return setView('off')
    board.show()
    setView(handheld() ? 'full' : 'side')
  }
  return (
    <>
      <span ref={at} hidden />
      <Ctl big icon="sketch" label={view === 'off' ? 'Whiteboard' : 'Hide the whiteboard'} active={view !== 'off'} onClick={openBoard} />
      {splittable && host && <Ctl big icon="people" label="Breakout rooms" active={panel} onClick={() => setPanel(!panel)} />}
      {parts.top && l && (live.lkRoom()?.remoteParticipants.size ?? 0) > 0 && createPortal(<Clock at={l.since} />, parts.top)}
      {parts.top && p && (p.open || part !== 0) && createPortal(<RoomLine part={part} endsAt={p.open ? p.endsAt : undefined} />, parts.top)}
      {parts.top && splittable && p?.host && createPortal(
        <button type="button" className="btn call-end-all" onClick={() => void bo.endForAll()}>End for everyone</button>, parts.top)}
      {parts.full && plan.said.length > 0 && createPortal(<Said said={plan.said} />, parts.full)}
      {parts.full && view !== 'off' && createPortal(
        <div className={`call-board ${view}`} data-surface="card">
          <Suspense fallback={null}>
            <Board board={board} full={view === 'full'} host={host} onView={(v) => setView(v)} />
          </Suspense>
        </div>, parts.full)}
      {parts.full && panel && host && createPortal(<Panel onClose={() => setPanel(false)} />, parts.full)}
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

// Said shows the host's broadcasts over the call until dismissed.
function Said({ said }: { said: bo.Said[] }) {
  return (
    <div className="call-said" role="log" aria-label="Messages to every room">
      {said.map((s) => (
        <div key={s.at} className="call-said-item" data-surface="card">
          <span className="call-said-text"><strong>{s.name || 'Host'}</strong> {s.text}</span>
          <IconButton icon="x" label="Dismiss" onClick={() => bo.dismiss(s)} />
        </div>
      ))}
    </div>
  )
}
