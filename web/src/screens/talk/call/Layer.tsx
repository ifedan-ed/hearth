// The call layer: its own React root on the page's body (mounted once by
// index.ts), above every screen, so a call stays while the person moves
// between chats and apps. It shows a call ringing (Answer, Decline) and,
// while a call is on, the call (LiveView.tsx, in the call's chunk with
// LiveKit's client).
import { lazy, StrictMode, Suspense, useEffect, useSyncExternalStore } from 'react'
import { createRoot } from 'react-dom/client'
import { Icon } from '../../../ui/icons'
import { decline, getState, joinCall, subscribe, type Ringing } from './index'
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
  return (
    <>
      {st.ringing.length > 0 && (
        <div className="call-rings" role="region" aria-label="Incoming calls">
          {st.ringing.map((r) => <Ring key={r.call.id} r={r} />)}
        </div>
      )}
      {st.live && <Suspense fallback={null}><LiveView full={st.full} /></Suspense>}
    </>
  )
}

// Ring is one call ringing: who, and Answer or Decline. A soft tone plays
// while it rings, where the browser allows sound.
function Ring({ r }: { r: Ringing }) {
  useEffect(() => tone(), [])
  return (
    <div className="call-ring" role="alertdialog" aria-label={`${r.video ? 'Video call' : 'Call'} from ${r.name}`} data-surface="card">
      <span className="call-ring-icon"><Icon name={r.video ? 'video' : 'phone'} size={24} /></span>
      <span className="call-ring-text">
        <span className="call-ring-name">{r.name}</span>
        <span className="call-ring-kind">{r.video ? 'Video call' : 'Call'}</span>
      </span>
      <button type="button" className="call-round call-decline" aria-label="Decline" onClick={() => decline(r)}><Icon name="hangUp" size={24} /></button>
      <button type="button" className="call-round call-answer" aria-label="Answer" onClick={() => void joinCall(r.room, r.call, r.video)}>
        <Icon name={r.video ? 'video' : 'phone'} size={24} />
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
