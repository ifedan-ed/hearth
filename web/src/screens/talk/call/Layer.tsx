// The call layer: its own React root on the page's body (mounted once by
// index.ts), above every screen, so a call stays while the person moves
// between chats and apps. It shows a call ringing (Answer, Decline) and,
// while a call is on, the call (LiveView.tsx, in the call's chunk with
// LiveKit's client).
import { lazy, StrictMode, Suspense, useEffect, useState, useSyncExternalStore } from 'react'
import { createRoot } from 'react-dom/client'
import { Icon } from '../../../ui/icons'
import { decline, getState, startCall, subscribe, type Ringing } from './index'
import './call.css'

const LiveView = lazy(() => import('./LiveView'))

export function mountLayer() {
  const el = document.createElement('div')
  el.className = 'call-layer'
  document.body.appendChild(el)
  createRoot(el).render(<StrictMode><Layer /></StrictMode>)
}

function Layer() {
  const st = useSyncExternalStore(subscribe, getState)
  const ringTop = useClearTop(st.ringing.length > 0)
  return (
    <>
      {st.ringing.length > 0 && (
        <div className="call-rings" role="region" aria-label="Incoming calls" style={{ top: ringTop }}>
          {st.ringing.map((r) => <Ring key={r.call.id} r={r} />)}
        </div>
      )}
      {st.live && <Suspense fallback={null}><LiveView full={st.full} /></Suspense>}
    </>
  )
}

// CLEAR: what the ring stands below. The frame's header always; a screen
// marks its own top controls with data-ring-above (Talk's chat header, its
// find bar and its call strip), so the ring lands in the corner of the
// content under them, as Teams' and Slack's do, and never over a button
// (go-live check, 2026-12-04: over a chat's Call, Find, star and info).
const CLEAR = 'header.topbar, [data-ring-above]'

// rowOf is the top row a screen's navigation toggle (ui/layout.tsx
// NavToggle) stands in: its highest ancestor still no taller than about
// one row. Most screens put their own buttons there (Files' New, view and
// sort), so they need no mark of their own.
function rowOf(toggle: Element): Element {
  const row = toggle.getBoundingClientRect().height * 2.5
  let el = toggle
  while (el.parentElement && el.parentElement.getBoundingClientRect().height <= row) el = el.parentElement
  return el
}

// clearTop is the lowest bottom edge of the visible top bars in the
// page's top half, plus a gap: where the ring's top goes. A bar further
// down (a sheet's own head) is not the page's top and is left out.
// With no bar in view it is undefined: the stylesheet's place stands,
// which keeps clear of a phone's notch.
function clearTop(): number | undefined {
  const bars = [...document.querySelectorAll(CLEAR), ...[...document.querySelectorAll('.nav-toggle')].map(rowOf)]
  let y = 0
  for (const el of bars) {
    const r = el.getBoundingClientRect()
    if (r.height > 0 && r.bottom > 0 && r.top < innerHeight / 2) y = Math.max(y, r.bottom)
  }
  return y > 0 ? Math.round(y) + 8 : undefined
}

// useClearTop follows clearTop while a call rings: on a resize and on any
// change to the page (a route, the call strip arriving), at most once a
// frame. Nothing is watched when nothing rings.
function useClearTop(active: boolean): number | undefined {
  const [top, setTop] = useState<number>()
  useEffect(() => {
    if (!active) return
    let frame = 0
    const measure = () => {
      if (frame) return
      frame = requestAnimationFrame(() => {
        frame = 0
        setTop(clearTop())
      })
    }
    measure()
    const seen = new MutationObserver(measure)
    seen.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ['class', 'hidden'] })
    addEventListener('resize', measure)
    return () => {
      seen.disconnect()
      removeEventListener('resize', measure)
      cancelAnimationFrame(frame)
    }
  }, [active])
  return top
}

// Ring is one call ringing: who, and Answer or Decline. A soft tone plays
// while it rings, where the browser allows sound.
function Ring({ r }: { r: Ringing }) {
  useEffect(() => tone(), [])
  const { room, call } = r
  const name = room.kind === 'direct' ? room.peer?.displayName || room.peer?.username || 'Call' : room.name
  const kind = call.video ? 'Video call' : 'Call'
  const icon = call.video ? 'video' : 'phone'
  return (
    <div className="call-ring" role="alertdialog" aria-label={`${kind} from ${name}`} data-surface="card">
      <span className="call-ring-icon"><Icon name={icon} size={24} /></span>
      <span className="call-ring-text">
        <span className="call-ring-name">{name}</span>
        <span className="call-ring-kind">{kind}</span>
      </span>
      <button type="button" className="call-round call-decline" aria-label="Decline" onClick={() => decline(call)}><Icon name="hangUp" size={24} /></button>
      <button type="button" className="call-round call-answer" aria-label="Answer" onClick={() => void startCall(room.id, call.video, call)}>
        <Icon name={icon} size={24} />
      </button>
    </div>
  )
}

// tone plays two short notes every two seconds until stopped, through
// Web Audio (no sound file to fetch). A browser that holds sound back
// until a press just stays quiet.
function tone(): () => void {
  let ctx: AudioContext | null = null
  try {
    ctx = new AudioContext()
  } catch {
    return () => {}
  }
  const beep = () => {
    if (!ctx || ctx.state !== 'running') return
    for (const [at, f] of [[0, 660], [0.25, 880]] as const) {
      const o = ctx.createOscillator()
      const g = ctx.createGain()
      o.frequency.value = f
      g.gain.setValueAtTime(0.0001, ctx.currentTime + at)
      g.gain.exponentialRampToValueAtTime(0.08, ctx.currentTime + at + 0.03)
      g.gain.exponentialRampToValueAtTime(0.0001, ctx.currentTime + at + 0.22)
      o.connect(g).connect(ctx.destination)
      o.start(ctx.currentTime + at)
      o.stop(ctx.currentTime + at + 0.25)
    }
  }
  void ctx.resume().then(beep, () => {})
  const t = setInterval(beep, 2000)
  return () => {
    clearInterval(t)
    void ctx?.close()
  }
}
