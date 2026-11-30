// Small pieces the mail screens share: a mailbox's colour dot and mark, a
// sender's avatar, the toasts with Undo, a menu that closes on an
// outside click, the time picker for snooze and send later, and the
// shortcuts list.
import { lazy, Suspense, useCallback, useEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { useDismiss } from '../../lib/dismiss'
import { Button, Dialog } from '../../ui/ui'
import { Icon } from '../../ui/icons'
import { hueOf, initials } from './core/address'
import { colourVar } from './core/colours'
import { dismiss, toasts } from './core/toast'
import type { EmailAddress } from './core/types'
import { localInput, presets, whenText, type WhenKind } from './core/when'
import { SHORTCUTS } from './shortcuts'

/** A mailbox's colour as a dot (the sidebar, settings, the composer's From). */
export function AccountDot({ colour, title }: { colour: string, title?: string }) {
  return <span className="mail-acct-dot" style={{ background: colourVar(colour) }} title={title} aria-hidden={title ? undefined : true} />
}

/** All mailboxes: up to three of their dots, overlapping. */
export function StackedDots({ colours }: { colours: string[] }) {
  return (
    <span className="mail-dots" aria-hidden>
      {colours.slice(0, 3).map((c, i) => <span key={i} className="mail-acct-dot" style={{ background: colourVar(c) }} />)}
    </span>
  )
}

/** A mailbox as a round mark: its first letter on its colour (the phone's switcher). */
export function MailboxAvatar({ name, colour, size = 32 }: { name: string, colour: string, size?: number }) {
  return (
    <span className="mail-box-avatar" style={{ width: size, height: size, fontSize: size * 0.42, background: colourVar(colour) }} aria-hidden>
      {(name.trim()[0] ?? '?').toUpperCase()}
    </span>
  )
}

/** A person's initials on their own colour (a stable hue per address). */
export function MailAvatar({ address, size = 36 }: { address: EmailAddress | null | undefined, size?: number }) {
  const hue = hueOf(address?.email ?? '?')
  return (
    <span className="avatar" style={{ width: size, height: size, fontSize: size * 0.4, background: `hsl(${hue} 42% 44%)` }} aria-hidden>
      {initials(address)}
    </span>
  )
}

/** The mail screen's toasts: a message, sometimes with one action (Undo). */
export function MailToasts() {
  return (
    <div className="mail-toasts" role="status" aria-live="polite">
      {toasts.map((t) => (
        <div key={t.id} className={`mail-toast ${t.kind}`}>
          <span>{t.text}</span>
          {t.action && <button type="button" onClick={() => { t.action!.run(); dismiss(t.id) }}>{t.action.label}</button>}
        </div>
      ))}
    </div>
  )
}

/** A button with a menu under it; the menu closes on a pick, a press
 * outside, Escape (lib/dismiss.ts, as the top bar's menus) or a scroll.
 * The menu is placed in the window (fixed), not in the button's box: in
 * the reader's toolbar, which scrolls sideways on narrow screens, an
 * absolutely placed menu was clipped to the toolbar and never seen. */
export function MenuButton({ icon, label, children, align = 'right' }: { icon: Parameters<typeof Icon>[0]['name'], label: string, children: (close: () => void) => ReactNode, align?: 'left' | 'right' }) {
  const [at, setAt] = useState<CSSProperties | null>(null)
  const ref = useRef<HTMLDivElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  const close = useCallback(() => setAt(null), [])
  const open = at !== null
  useDismiss(open, close, ref, button)
  useEffect(() => {
    if (!open) return
    // The menu stays where it opened; a scroll moves the button away.
    const away = (e: Event) => { if (!ref.current?.contains(e.target as Node)) close() }
    addEventListener('scroll', away, true)
    return () => removeEventListener('scroll', away, true)
  }, [open, close])
  const toggle = () => {
    if (open) return close()
    const r = button.current!.getBoundingClientRect()
    // Down to the window's foot; the list scrolls inside if longer.
    const place = { top: r.bottom + 4, maxHeight: Math.max(160, innerHeight - r.bottom - 12) }
    setAt(align === 'left'
      ? { ...place, left: Math.max(8, Math.min(r.left, innerWidth - 208)) }
      : { ...place, right: Math.max(8, innerWidth - r.right) })
  }
  return (
    <div className="mail-menu-anchor" ref={ref}>
      <button ref={button} type="button" className="icon-btn" aria-label={label} title={label} aria-haspopup="menu" aria-expanded={open} onClick={toggle}>
        <Icon name={icon} size={19} />
      </button>
      {at && <div className="mail-menu" role="menu" style={at}>{children(close)}</div>}
    </div>
  )
}

const WHEN_TITLES: Record<WhenKind, string> = { snooze: 'Snooze until', send: 'Send later', remind: 'Remind me if no reply' }

/** Ready-made times and a free one, in the viewer's time zone. */
export function WhenDialog({ kind, open, onClose, onPick }: { kind: WhenKind, open: boolean, onClose: () => void, onPick: (at: Date) => void }) {
  const now = new Date()
  const [custom, setCustom] = useState(() => localInput(new Date(now.getTime() + 3600_000)))
  const pick = (at: Date) => {
    onPick(at)
    onClose()
  }
  const at = new Date(custom)
  const valid = !Number.isNaN(at.getTime()) && at.getTime() > Date.now()
  return (
    <Dialog open={open} title={WHEN_TITLES[kind]} onClose={onClose}>
      <div className="mail-when">
        {presets(kind, now).map((p) => (
          <button key={p.label} type="button" className="mail-when-choice" onClick={() => pick(p.at)}>
            <span>{p.label}</span><span className="muted">{whenText(p.at, now)}</span>
          </button>
        ))}
        <form className="mail-when-custom" onSubmit={(e) => { e.preventDefault(); if (valid) pick(at) }}>
          <input type="datetime-local" aria-label="Date and time" value={custom} min={localInput(now)} onChange={(e) => setCustom(e.target.value)} />
          <Button kind="primary" type="submit" disabled={!valid}>Set</Button>
        </form>
      </div>
    </Dialog>
  )
}

// The shortcuts dialog (shared, ui/keys.tsx), fetched when first asked for.
const ShortcutsDialog = lazy(() => import('../../ui/keys'))

/** The keyboard shortcuts (press ?). */
export function Shortcuts({ open, onClose }: { open: boolean, onClose: () => void }) {
  if (!open) return null
  return <Suspense fallback={null}><ShortcutsDialog open onClose={onClose} list={SHORTCUTS} /></Suspense>
}
