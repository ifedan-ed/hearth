// useDismiss closes an open popover (a menu, the app launcher, the
// notifications list) the way people expect: a press anywhere outside it
// and its button, or Escape. Escape also puts focus back on the button, so
// keyboard users carry on from where they opened it.
//
// Why a document listener and not a full-screen "scrim" behind the
// popover: a scrim lives in its parent's stacking context, so one inside
// the top bar sat below the page's content and never received the click
// it was there for. Listening on the document works wherever the popover
// is placed. pointerdown (not click) closes before the press does anything
// else, as native menus do, and covers mouse, pen and touch alike; it is
// taken in the capture phase so a handler that stops propagation further
// down cannot keep a menu open.
import { useEffect, type RefObject } from 'react'
import { useBackCloses } from './viewport'

/**
 * While `open`, call `close` on a pointerdown outside `anchor` (the element
 * holding both the button and its popover) and on Escape, after which the
 * focus returns to `button`.
 */
export function useDismiss(open: boolean, close: () => void, anchor: RefObject<HTMLElement | null>, button: RefObject<HTMLElement | null>) {
  // A phone's back gesture closes it too.
  useBackCloses(open, close)
  useEffect(() => {
    if (!open) return
    const down = (e: PointerEvent) => {
      if (!anchor.current?.contains(e.target as Node)) close()
    }
    const key = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      // Taken: the screen's own Escape (mail closes its conversation)
      // must not act on the same press.
      e.preventDefault()
      close()
      button.current?.focus()
    }
    document.addEventListener('pointerdown', down, true)
    document.addEventListener('keydown', key)
    return () => {
      document.removeEventListener('pointerdown', down, true)
      document.removeEventListener('keydown', key)
    }
  }, [open, close, anchor, button])
}

/**
 * useEscape closes a side panel (a file's details, a task's) on Escape,
 * unless the key was meant for a field being typed in or a list being
 * picked from, or a dialog or menu above the panel takes it first.
 */
export function useEscape(close: () => void) {
  // Mounted means open: a phone's back gesture closes it too.
  useBackCloses(true, close)
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || e.defaultPrevented) return
      const t = e.target
      if (t instanceof HTMLInputElement || t instanceof HTMLTextAreaElement || t instanceof HTMLSelectElement) return
      if (document.querySelector('dialog[open], [role=menu]')) return
      close()
    }
    addEventListener('keydown', key)
    return () => removeEventListener('keydown', key)
  }, [close])
}
