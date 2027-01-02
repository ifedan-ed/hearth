// Pressing and holding a message shows its actions, as phones' chat apps
// have it, which a right click does with a mouse. It is on every message,
// whoever wrote it. (Pulling one to the right is swipe.ts.)
import { useEffect, useRef, type MouseEvent, type PointerEvent } from 'react'
import { HOLD_MS, SLOP } from '../../ui/hold'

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
