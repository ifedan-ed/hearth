// The chat's keyboard shortcuts (their list for the shortcuts dialog is
// in Shortcuts.tsx, loaded when ? is pressed).
// Letters go with Alt (by the key's place, so macOS's Option letters
// work too): the composer has the focus nearly always, and a bare letter
// there is typing. Browser and system keys are left alone (Ctrl+K is the
// header's search; Ctrl+Shift+O and Ctrl+Shift+C are the browser's).
// The panel takes only the composer's own keys (Enter, Escape, ArrowUp):
// the app beside it has its own shortcuts.
import { useEffect, useRef } from 'react'

/** later fetches what the chat does not need to be drawn (later.tsx), right after it is. */
export const later = () => import('./later')

/** Handlers are what the screen-wide keys do. */
export type Handlers = {
  focus: () => void
  stop: () => void
  fresh: () => void
  again: () => void
  copy: () => void
  help: () => void
}

/**
 * touchScreen says whether Enter makes a new line rather than sending
 * (a touch screen with no hover: a phone or tablet, as their chat apps
 * do; a phone keyboard has no Shift+Enter).
 */
export function touchScreen(): boolean {
  return typeof matchMedia === 'function' && matchMedia('(hover: none) and (pointer: coarse)').matches
}

/** useChatKeys listens for the shortcuts while the chat screen is open. */
export function useChatKeys(h: Handlers) {
  const now = useRef(h)
  now.current = h
  useEffect(() => {
    let off: (() => void) | undefined
    let live = true
    void later().then((m) => { if (live) off = m.watchKeys(now) })
    return () => { live = false; off?.() }
  }, [])
}
