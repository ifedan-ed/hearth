// Signing out after inactivity (docs/plans/organisations.md, O3): with
// an organisation's idle limit (Boot.idleMinutes) the page warns a
// minute before and signs out at it. Use in any tab of this browser
// counts for all of them: each tab writes its last use to localStorage
// and hears the others' through the storage event. The server ends a
// session unused that long by itself too (a closed tab); this is for a
// tab left open. Its own chunk, fetched only when a limit applies.
import { useEffect, useRef, useState } from 'react'
import { api } from '../api/client'
import { Button, Dialog } from '../ui/ui'
import './idle.css'

const key = 'hearth.active'
const warnMs = 60_000
// A use is written at most this often: a pointer moving does not write
// every frame.
const noteEvery = 5_000

function stored(): number {
  try { return Number(localStorage.getItem(key)) || 0 } catch { return 0 }
}
function store(t: number) {
  try { localStorage.setItem(key, String(t)) } catch { /* private mode: this tab alone */ }
}

export default function IdleWatch({ minutes, signOut }: { minutes: number; signOut: (idle: boolean) => void }) {
  const limit = minutes * 60_000
  const last = useRef(Date.now())
  const [left, setLeft] = useState<number | null>(null)
  // The Shell's sign-out is a new function each render; the timer keeps
  // the latest without restarting.
  const out = useRef(signOut)
  out.current = signOut
  useEffect(() => {
    store(last.current)
    const note = () => {
      const now = Date.now()
      if (now - last.current < noteEvery) return
      last.current = now
      store(now)
    }
    const events = ['pointerdown', 'keydown', 'wheel', 'touchstart'] as const
    events.forEach((e) => addEventListener(e, note, { capture: true, passive: true }))
    const heard = (e: StorageEvent) => { if (e.key === key) last.current = Math.max(last.current, Number(e.newValue) || 0) }
    addEventListener('storage', heard)
    let gone = false
    const tick = setInterval(() => {
      last.current = Math.max(last.current, stored())
      const idle = Date.now() - last.current
      if (idle >= limit && !gone) {
        gone = true
        out.current(true)
      } else setLeft(idle >= limit - warnMs ? limit - idle : null)
    }, 1000)
    return () => {
      clearInterval(tick)
      removeEventListener('storage', heard)
      events.forEach((e) => removeEventListener(e, note, { capture: true }))
    }
  }, [limit])

  const stay = () => {
    // The dialog's own close event comes a moment after the answer: with no
    // warning up it is not a use, and must not start the time again.
    if (left === null) return
    last.current = Date.now()
    store(last.current)
    setLeft(null)
    // The server counts the session's use by its requests.
    void api('GET', '/auth/me').catch(() => {})
  }
  const s = Math.max(0, Math.ceil((left ?? 0) / 1000))
  return (
    <Dialog open={left !== null} title="Signing out" onClose={stay}>
      <div className="stack">
        <p className="idle-count" role="timer" aria-live="polite">{`${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`}</p>
        <div className="actions"><Button kind="primary" onClick={stay} autoFocus>Stay signed in</Button></div>
      </div>
    </Dialog>
  )
}
