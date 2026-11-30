// Whether Hearth is drawn dark now: the person's theme (Appearance), or
// the device's when they follow it ("system"). One answer for every
// screen that must match the page's light or dark (the reader's Auto,
// Office's "as Hearth", the Copilot's figures, sketches), and a hook
// that redraws when either changes: Appearance puts the new theme on
// <html> (lib/theming.ts, applyTheming), the device switches through the
// media query. Not on the first page: only the screens that use it load it.
import { useSyncExternalStore } from 'react'

const query = () => matchMedia('(prefers-color-scheme: dark)')

/** isDark says whether the page is drawn dark at this moment. */
export function isDark(): boolean {
  const t = document.documentElement.dataset.theme ?? 'system'
  return t.startsWith('dark') || (t === 'system' && query().matches)
}

// subscribe watches both ways the answer changes: the theme attribute on
// <html> and the device's scheme. Nothing runs until one of them moves.
function subscribe(change: () => void) {
  const mq = query()
  mq.addEventListener?.('change', change)
  const seen = new MutationObserver(change)
  seen.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
  return () => {
    mq.removeEventListener?.('change', change)
    seen.disconnect()
  }
}

/** useDark is isDark for a component, redrawn as soon as it changes. */
export function useDark(): boolean {
  return useSyncExternalStore(subscribe, isDark)
}
