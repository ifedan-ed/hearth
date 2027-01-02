// Small pieces the mail screens share: a mailbox's colour dot and mark, a
// sender's avatar, the toasts with Undo, a menu that closes on an
// outside click, the time picker for snooze and send later, the
// shortcuts list, and the composer's From, file chips, share prompt and
// links line (here rather than in the composer's own chunk, which is held to
// its size).
import { lazy, Suspense, useCallback, useEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { useDismiss } from '../../lib/dismiss'
import { Button, Dialog } from '../../ui/ui'
import { Icon } from '../../ui/icons'
import { hueOf, initials } from './core/address'
import { linkAccess, linkShare, type LinkedFile } from './core/api'
import type { ComposeAttachment, Draft } from './core/compose'
import { fileSize } from './core/format'
import { linkedIds } from './core/linked'
import { allIdentities, identityFor } from './core/outgoing'
import { account, errorText, state } from './core/state'
import { colourVar } from './core/colours'
import { dismiss, showError, toasts } from './core/toast'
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

// The share prompt before Send: a message that links to Hearth files
// (internal links, /files/id/<id>, pasted into the text) and goes to
// people on this Hearth who cannot open them offers to share the files
// with them first, as Gmail does for Drive links. The shares are ordinary
// ones (internal/mailapp linkshare.go), shown in each file's sharing
// panel and withdrawn there. Share links (/s/...) open for anyone and
// need nothing.

/** The server takes this many of each in one question (linkshare.go). */
const MAX_FILES = 20
const MAX_RECIPIENTS = 100

/**
 * The linked files some recipients on Hearth cannot open; none when the
 * text links to no Hearth file (no request then). A failed question
 * never stops a send: the message goes as written.
 */
export async function unopened(draft: Draft): Promise<LinkedFile[]> {
  const ids = linkedIds(draft.html, location.origin).slice(0, MAX_FILES)
  const recipients = [...draft.to, ...draft.cc, ...draft.bcc].map((a) => a.email).slice(0, MAX_RECIPIENTS)
  if (!ids.length || !recipients.length) return []
  try {
    return await linkAccess(ids, recipients)
  } catch {
    return []
  }
}

/** Share and send, send as it is, or go back to the message. */
export function LinkSharePrompt({ files, onCancel, onSend }: { files: LinkedFile[], onCancel: () => void, onSend: () => void }) {
  const [busy, setBusy] = useState(false)
  const share = async () => {
    setBusy(true)
    try {
      for (const f of files) await linkShare(f.id, f.people.map((p) => p.email), 'view')
      onSend()
    } catch (e) {
      showError(errorText(e))
      setBusy(false)
    }
  }
  return (
    <Dialog open title="Share before sending?" onClose={onCancel}>
      <ul className="mail-share-list">
        {files.map((f) => (
          <li key={f.id}><span className="mail-share-name">{f.name}</span>
            <span className="muted">{f.people.map((p) => p.name || p.email).join(', ')} can’t open it</span></li>
        ))}
      </ul>
      <div className="actions">
        <Button kind="ghost" onClick={onCancel} disabled={busy}>Cancel</Button>
        <Button onClick={onSend} disabled={busy}>Send without sharing</Button>
        <Button kind="primary" busy={busy} onClick={() => void share()}>Share and send</Button>
      </div>
    </Dialog>
  )
}

/**
 * The composer's gate before Send and Send later: gate(go) asks about
 * the linked files of the draft draftOf gives (flush first puts the
 * editor's text into it) and runs go at once when there is nothing to ask, or after the
 * prompt's answer; prompt is the dialog to render. One question at a
 * time: a second Send while it is out does nothing.
 */
export function useShareGate(flush: () => void, draftOf: () => Draft): [ReactNode, (go: () => Promise<void>) => Promise<void>] {
  const [asked, setAsked] = useState<{ files: LinkedFile[], go: () => Promise<void> } | null>(null)
  const asking = useRef(false)
  const gate = async (go: () => Promise<void>) => {
    if (asking.current) return
    asking.current = true
    let files: LinkedFile[] = []
    try {
      flush()
      files = await unopened(draftOf())
    } finally {
      asking.current = false
    }
    if (files.length) setAsked({ files, go })
    else await go()
  }
  const prompt = asked && <LinkSharePrompt files={asked.files} onCancel={() => setAsked(null)} onSend={() => { setAsked(null); void asked.go() }} />
  return [prompt, gate]
}

/** The composer's From: every identity of every account, grouped when there are several. Nothing with one address. */
export function FromField({ acct: from, identityId, onChange }: { acct: string, identityId: string | null, onChange: (acct: string, identityId: string) => void }) {
  const groups = new Map<string, { label: string, options: ReactNode[] }>()
  const senders = allIdentities()
  for (const { acct, identity } of senders) {
    const g = groups.get(acct) ?? { label: account(acct)?.username ?? acct, options: [] }
    g.options.push(<option key={identity.id} value={`${acct}|${identity.id}`}>{identity.name ? `${identity.name} <${identity.email}>` : identity.email}</option>)
    groups.set(acct, g)
  }
  if (senders.length < 2) return null
  const mailbox = account(from)
  return (
    <label className="mail-from"><span>From</span>
      {/* Which mailbox it leaves from, in that mailbox's colour. */}
      {groups.size > 1 && mailbox && <AccountDot colour={mailbox.colour} />}
      <select aria-label="From" value={`${from}|${identityFor(from, identityId)?.id ?? ''}`} onChange={(e) => {
        const [acct, id] = e.target.value.split('|')
        onChange(acct, id)
      }}>
        {groups.size > 1 ? [...groups].map(([acct, g]) => <optgroup key={acct} label={g.label}>{g.options}</optgroup>) : [...groups.values()][0].options}
      </select>
    </label>
  )
}

/**
 * One file of a message in the composer: attached or a link, uploading,
 * too big, failed. What its buttons do is the composer's (attachments.ts).
 */
export function AttachmentChip({ a, fits, onSwitch, onRetry, onRemove }: { a: ComposeAttachment, fits: boolean, onSwitch: () => void, onRetry: () => void, onRemove: () => void }) {
  return (
    <li className={`mail-attach ${a.state}`}>
      <Icon name={a.mode === 'link' ? 'link' : 'paperclip'} size={16} />
      <span className="mail-attach-name" title={a.name}>{a.name}</span>
      <span className="muted">{a.state === 'uploading' ? (a.progress !== undefined ? `${Math.round(a.progress * 100)}%` : '…') : fileSize(a.size)}</span>
      {a.state === 'tooBig' && <button type="button" className="mail-link" onClick={onSwitch}>Too big · send as link</button>}
      {a.state === 'error' && <button type="button" className="mail-link" title={a.error} onClick={onRetry}>Failed · retry</button>}
      {a.state === 'ready' && (a.mode === 'attach' || fits) && <button type="button" className="mail-link" onClick={onSwitch}>{a.mode === 'link' ? 'Attach instead' : 'Send as link'}</button>}
      <button type="button" className="icon-btn" aria-label={`Remove ${a.name}`} onClick={onRemove}><Icon name="x" size={15} /></button>
    </li>
  )
}

/**
 * The line under the composer's files when some go as share links, with
 * what mail carries: the lower of the deployment's threshold and what the
 * sending server takes (cap). Nothing when none do.
 */
export function LinksNote({ list, cap }: { list: ComposeAttachment[], cap: number }) {
  const count = list.filter((a) => a.mode === 'link' || a.state === 'tooBig').length
  if (!count) return null
  const carries = Math.min(state.linkThresholdBytes, cap)
  return (
    <p className="mail-links-note" role="status">
      <Icon name="link" size={16} />
      <span>{count === 1 ? 'Sent as a Hearth link' : `${count} files sent as Hearth links`}{Number.isFinite(carries) ? `: mail carries up to ${fileSize(carries)}` : ''}</span>
    </p>
  )
}
