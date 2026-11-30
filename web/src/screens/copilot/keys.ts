// The chat's keyboard shortcuts. The list is also what the shortcuts
// dialog shows (ui/keys.tsx, press ?), so the two cannot drift apart.
// Letters go with Alt (by the key's place, so macOS's Option letters
// work too): the composer has the focus nearly always, and a bare letter
// there is typing. Browser and system keys are left alone (Ctrl+K is the
// header's search; Ctrl+Shift+O and Ctrl+Shift+C are the browser's).
// The panel takes only the composer's own keys (Enter, Escape, ArrowUp):
// the app beside it has its own shortcuts.
import { useEffect, useRef } from 'react'
import type { Shortcut } from '../../ui/keys'

export const SHORTCUTS: Shortcut[] = [
  { keys: ['Enter'], label: 'Send' },
  { keys: ['Shift', 'Enter'], label: 'New line' },
  { keys: ['Esc'], label: 'Stop the answer' },
  { keys: ['↑'], label: 'Edit the last question (empty field)' },
  { keys: ['Shift', 'Esc'], label: 'Go to the message field' },
  { keys: ['Alt', 'N'], label: 'New chat' },
  { keys: ['Alt', 'R'], label: 'Answer again' },
  { keys: ['Alt', 'C'], label: 'Copy the last answer' },
  { keys: ['?'], label: 'Shortcuts' },
]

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

function typing(t: EventTarget | null): boolean {
  const el = t as HTMLElement | null
  return !!el && (el.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(el.tagName))
}

/** useChatKeys listens for the shortcuts while the chat screen is open. */
export function useChatKeys(h: Handlers) {
  const now = useRef(h)
  now.current = h
  useEffect(() => {
    const on = (e: KeyboardEvent) => {
      // Dialogs and menus handle their own keys.
      if (e.defaultPrevented || document.querySelector('dialog[open], [role=menu], .cp-models')) return
      const run = (fn: () => void) => { e.preventDefault(); fn() }
      const k = now.current
      if (e.key === 'Escape' && e.shiftKey) return run(k.focus)
      if (e.altKey && !e.ctrlKey && !e.metaKey) {
        if (e.code === 'KeyN') return run(k.fresh)
        if (e.code === 'KeyR') return run(k.again)
        if (e.code === 'KeyC') return run(k.copy)
        return
      }
      if (typing(e.target) || e.ctrlKey || e.metaKey) return
      if (e.key === '?') return run(k.help)
      if (e.key === 'Escape') return run(k.stop)
    }
    window.addEventListener('keydown', on)
    return () => window.removeEventListener('keydown', on)
  }, [])
}
