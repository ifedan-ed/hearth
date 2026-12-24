// A message's touch gestures, as phones' chat apps have them: pulling it to
// the right replies quoting it (useSwipeReply), and pressing and holding it
// shows its actions (useHold), which a right click does with a mouse. Both
// are on every message, whoever wrote it.
import { useEffect, useRef, useState, type MouseEvent, type PointerEvent, type TouchEvent } from 'react'
import { HOLD_MS, SLOP } from '../../ui/hold'

// SWIPE is how far a message is pulled to the right to reply quoting it.
const SWIPE = 64

// useSwipeReply lets a touch pull a message to the right: it follows the
// finger (a transform set on the element, no redraw per move), shows the
// reply mark once far enough, and on release there answers by quoting it.
// A mostly vertical move is the list's scroll and is left alone.
export function useSwipeReply(onReply?: () => void) {
  const ref = useRef<HTMLDivElement>(null)
  const start = useRef<{ x: number; y: number; on: boolean | null } | null>(null)
  const [ready, setReady] = useState(false)
  // Following the finger with no easing; the way back eases (talk.css).
  const set = (dx: number) => {
    const el = ref.current
    if (!el) return
    el.style.transition = dx ? 'none' : ''
    el.style.transform = dx ? `translateX(${dx}px)` : ''
  }
  const handlers = onReply ? {
    onTouchStart: (e: TouchEvent) => {
      const t = e.touches[0]
      start.current = e.touches.length === 1 ? { x: t.clientX, y: t.clientY, on: null } : null
    },
    onTouchMove: (e: TouchEvent) => {
      const st = start.current
      if (!st) return
      const t = e.touches[0]
      const dx = t.clientX - st.x
      const dy = t.clientY - st.y
      if (st.on === null && (Math.abs(dx) > 8 || Math.abs(dy) > 8)) st.on = dx > 0 && Math.abs(dx) > Math.abs(dy) * 1.5
      if (!st.on) return
      const pull = Math.min(Math.max(dx, 0), SWIPE * 1.4)
      set(pull)
      if ((pull >= SWIPE) !== ready) setReady(pull >= SWIPE)
    },
    onTouchEnd: () => {
      const st = start.current
      start.current = null
      if (!st?.on) return
      set(0)
      if (ready) onReply()
      setReady(false)
    },
    onTouchCancel: () => {
      start.current = null
      set(0)
      setReady(false)
    },
  } : {}
  return { ref, handlers, ready }
}

// useHold calls onHold when a finger stays on the message for HOLD_MS
// without wandering more than SLOP (a scroll sends pointercancel and ends
// it), or on a right click. The click the lifted finger then makes is
// swallowed, so a hold does not also count as a tap. A right click over
// selected text keeps the browser's own menu (Copy there).
// touched: the last press on a message was a finger's, so the click it
// makes is a tap (a touch screen's tap shows or puts away the message's
// actions; a mouse has hover). By the press itself, not the screen's main
// pointer: a touch laptop's main pointer is fine but its taps are touch.
export let touched = false

// onHold is told where the finger or the mouse is, for a menu there.
export function useHold(onHold?: (at: { x: number; y: number }) => void) {
  const press = useRef<{ timer: number; x: number; y: number } | null>(null)
  const held = useRef(false)
  const end = () => {
    if (press.current) clearTimeout(press.current.timer)
    press.current = null
  }
  useEffect(() => end, [])
  if (!onHold) return {}
  return {
    onPointerDown: (e: PointerEvent) => {
      touched = e.pointerType === 'touch'
      held.current = false
      end()
      if (!touched || !e.isPrimary) return
      const at = { x: e.clientX, y: e.clientY }
      const timer = window.setTimeout(() => {
        press.current = null
        held.current = true
        // A light tick where there is one (Android); iOS Safari has none.
        navigator.vibrate?.(15)
        onHold(at)
      }, HOLD_MS)
      press.current = { timer, ...at }
    },
    onPointerMove: (e: PointerEvent) => {
      const p = press.current
      if (p && Math.hypot(e.clientX - p.x, e.clientY - p.y) > SLOP) end()
    },
    onPointerUp: end,
    onPointerCancel: end,
    onContextMenu: (e: MouseEvent) => {
      // A held touch already showed the actions (Android follows a long
      // press with this event); a mouse's right click shows them now.
      if (held.current || !String(getSelection() ?? '')) {
        e.preventDefault()
        if (!held.current) onHold({ x: e.clientX, y: e.clientY })
      }
    },
    onClickCapture: (e: MouseEvent) => {
      if (!held.current) return
      held.current = false
      e.preventDefault()
      e.stopPropagation()
    },
  }
}
