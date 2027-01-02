// RowMenu: the menu at a point (a row's … button or a right click) that
// Files, Contacts and Tasks share. It lives with the shared controls, its
// styles with it: in Files' stylesheet it came unstyled in Contacts until
// Files had been opened once.
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Icon, type IconName } from './icons'
import { useBackCloses } from '../lib/viewport'
import './rowmenu.css'

// checked makes the action an on/off choice (a menu checkbox with a tick
// when on) rather than a command. icon may be left out where a word says
// it all (a zoom's 150%): its place stays, so the labels line up.
export type MenuAction = { label: string; icon?: IconName; run: () => void; danger?: boolean; hidden?: boolean; checked?: boolean } | 'sep'

/**
 * The room a floating box placed by script must leave at each edge: the
 * safe areas (the notch, the home indicator) and, at the bottom, the
 * keyboard. Read through the --safe-* tokens, so they are px the browser
 * has resolved and the mobile audit's simulated insets count too.
 */
function edges(): { top: number; right: number; bottom: number; left: number } {
  const el = document.createElement('div')
  el.style.cssText = 'position:fixed;visibility:hidden;pointer-events:none;padding:var(--safe-top) var(--safe-right) calc(var(--safe-bottom) + var(--kb)) var(--safe-left)'
  document.body.append(el)
  const s = getComputedStyle(el)
  const out = { top: parseFloat(s.paddingTop) || 0, right: parseFloat(s.paddingRight) || 0, bottom: parseFloat(s.paddingBottom) || 0, left: parseFloat(s.paddingLeft) || 0 }
  el.remove()
  return out
}

// RowMenu is kept inside the window and closes on a pick, Escape or a
// press outside.
export function RowMenu({ at, actions, close }: { at: { x: number; y: number }; actions: MenuAction[]; close: () => void }) {
  const ref = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState(at)
  // Mounted means open: a phone's back gesture closes it.
  useBackCloses(true, close)
  // The focus goes back where it was before the menu took it, unless what
  // was picked has moved it: else the arrows no longer move in the list.
  // Never to a field, which would open a phone's keyboard.
  useLayoutEffect(() => {
    const menu = ref.current, from = document.activeElement as HTMLElement | null
    return () => {
      if (menu?.contains(document.activeElement) && !from?.matches('input, textarea, [contenteditable]')) from?.focus({ preventScroll: true })
    }
  }, [])
  useLayoutEffect(() => {
    const r = ref.current?.getBoundingClientRect()
    if (!r) return
    // Inside the window, clear of the notch, the home indicator and the keyboard.
    const e = edges()
    setPos({ x: Math.max(8 + e.left, Math.min(at.x, innerWidth - e.right - r.width - 8)), y: Math.max(8 + e.top, Math.min(at.y, innerHeight - e.bottom - r.height - 8)) })
    ref.current?.querySelector('button')?.focus()
  }, [at])
  useEffect(() => {
    const k = (e: KeyboardEvent) => e.key === 'Escape' && close()
    addEventListener('keydown', k)
    return () => removeEventListener('keydown', k)
  }, [close])
  const shown = actions.filter((a) => a === 'sep' || !a.hidden)
  return (
    <>
      <div className="menu-scrim" onClick={close} onContextMenu={(e) => { e.preventDefault(); close() }} />
      <div ref={ref} className="rowmenu" role="menu" data-surface="menu" style={{ left: pos.x, top: pos.y }}>
        {shown.map((a, i) => a === 'sep' ? <hr key={i} /> : (
          <button key={a.label} role={a.checked === undefined ? 'menuitem' : 'menuitemcheckbox'} aria-checked={a.checked} className={a.danger ? 'danger' : ''} onClick={() => { close(); a.run() }}>
            {a.icon ? <Icon name={a.icon} size={18} /> : <span className="rowmenu-noicon" aria-hidden />}{a.label}
            {a.checked && <span className="rowmenu-tick"><Icon name="check" size={18} /></span>}
          </button>
        ))}
      </div>
    </>
  )
}

