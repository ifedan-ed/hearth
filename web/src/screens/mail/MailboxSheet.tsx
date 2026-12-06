// The phone's mailbox switcher (docs/design.md, "Mail: mailboxes"): the
// avatar in Mail's own header opens a sheet from the bottom with All
// mailboxes, each mailbox with its unread mail, and Add mailbox. It is a
// modal <dialog>, so focus stays inside, Escape and the backdrop close
// it, and the back gesture closes it too (useBackCloses). The sidebar's
// Mailboxes list does the same on a computer (core/selection.ts).
import { useEffect, useId, useRef, useState } from 'react'
import { Link } from '../../lib/router'
import { useBackCloses } from '../../lib/viewport'
import { Icon } from '../../ui/icons'
import { ownAccounts, ownMailboxes, state, type MailAccount } from './core/state'
import { selectedScope } from './core/store'
import { inboxUnreadOf, mailboxName, selectMailbox } from './core/selection'
import { MailboxAvatar, StackedDots } from './parts'

/** The second line of a mailbox in the sheet: where it lives. */
function kindOf(a: MailAccount): string {
  if (a.group) return 'Group mailbox'
  if (a.native || a.owned) return 'Hearth'
  if (a.provider === 'google') return 'Google'
  if (a.provider === 'microsoft') return 'Microsoft'
  return a.server.replace(/^https?:\/\//, '')
}

/** The header's button: the selected mailbox's mark (or All mailboxes' dots), opening the sheet. */
export function MailboxSwitch() {
  const [open, setOpen] = useState(false)
  const scope = selectedScope()
  const a = scope === 'all' ? null : state.accounts.find((x) => x.id === scope)
  return (
    <>
      <button type="button" className="icon-btn mail-switch" aria-label="Mailboxes" aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(true)}>
        {a ? <MailboxAvatar name={mailboxName(a)} colour={a.colour} size={30} /> : <StackedDots colours={ownMailboxes().map((x) => x.colour)} />}
      </button>
      {open && <MailboxSheet onClose={() => setOpen(false)} />}
    </>
  )
}

function MailboxSheet({ onClose }: { onClose: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  const titleId = useId()
  useBackCloses(true, onClose)
  useEffect(() => {
    const d = ref.current
    if (d && !d.open) d.showModal()
    // The sheet itself takes focus, not its first row: a focus ring on All
    // mailboxes read as a selection on phones. Tab goes on to the rows.
    d?.focus()
  }, [])
  const scope = selectedScope()
  const pick = (s: string | 'all') => {
    onClose()
    void selectMailbox(s)
  }
  const total = ownAccounts().reduce((n, a) => n + inboxUnreadOf(a), 0)
  return (
    // A press on the backdrop lands on the dialog itself: it closes.
    <dialog ref={ref} className="mail-sheet" data-surface="dialog" aria-labelledby={titleId} tabIndex={-1}
      onClick={(e) => { if (e.target === e.currentTarget) onClose() }}
      onCancel={(e) => { e.preventDefault(); onClose() }}>
      <span className="mail-sheet-grip" aria-hidden />
      <h2 id={titleId}>Mailboxes</h2>
      <ul className="mail-sheet-list">
        {ownMailboxes().length > 1 && (
          <li>
            <button type="button" className="mail-sheet-row" aria-current={scope === 'all' || undefined} onClick={() => pick('all')}>
              <span className="mail-sheet-mark"><StackedDots colours={ownMailboxes().map((a) => a.colour)} /></span>
              <span className="mail-sheet-name">All mailboxes</span>
              {total > 0 && <span className="mail-sheet-count">{total}</span>}
            </button>
          </li>
        )}
        {state.accounts.map((a) => {
          const n = inboxUnreadOf(a)
          const inner = (
            <>
              <span className="mail-sheet-mark"><MailboxAvatar name={mailboxName(a)} colour={a.colour} /></span>
              <span className="mail-sheet-name">{mailboxName(a)}<span className="muted">{a.connected ? kindOf(a) : a.needsSignIn ? 'Signed out' : 'Not reachable'}</span></span>
              {n > 0 && <span className="mail-sheet-count">{n}</span>}
            </>
          )
          return (
            <li key={a.id}>
              {a.connected
                ? <button type="button" className="mail-sheet-row" aria-current={scope === a.id || undefined} onClick={() => pick(a.id)}>{inner}</button>
                // Signed out: to the settings, where it signs in again.
                : <Link href="/mail/settings" className="mail-sheet-row" onClick={onClose}>{inner}</Link>}
            </li>
          )
        })}
        <li>
          <Link href="/mail/settings/add" className="mail-sheet-row" onClick={onClose}>
            <span className="mail-sheet-mark"><Icon name="plus" size={20} /></span>
            <span className="mail-sheet-name">Add mailbox</span>
          </Link>
        </li>
      </ul>
    </dialog>
  )
}
