// The line over every page of a copy made for looking back
// (docs/look-back.md): which night it is of, and that nothing changes. It
// stands outside React, so no screen, sign-in or full-screen viewer can
// leave it out; its own chunk, fetched only in a copy (main.tsx).
import type { Schemas } from '../api/client'
import './look-back.css'

export function banner(copy: Schemas['LookBackCopy']) {
  const taken = new Date(copy.taken)
  const at = `${taken.toLocaleDateString(undefined, { dateStyle: 'long' })}, ${taken.toLocaleTimeString(undefined, { timeStyle: 'short' })}`
  const line = document.createElement('p')
  line.className = 'look-back'
  line.textContent = `Copy of ${at}. Nothing can be changed here.`
  document.body.prepend(line)
  // Every bar, sheet and full-screen view keeps clear of the notch by
  // --safe-top (styles.css), and so of the line.
  const room = new CSSStyleSheet()
  room.replaceSync(':root { --safe-top: calc(env(safe-area-inset-top, 0px) + var(--banner)) }')
  document.adoptedStyleSheets = [...document.adoptedStyleSheets, room]
}
