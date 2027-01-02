// The mail screen's left column (docs/design.md, "Mail: mailboxes"):
// New message; Mailboxes, a short list of All mailboxes, each mailbox
// (the native one first, as the server lists them; a member's group
// mailboxes after the mailbox they are reached through) and Add mailbox; then
// the folders once, for what is selected there: the combined folders for
// All mailboxes, or the selected mailbox's own folders. A mailbox that is
// signed out or cannot be reached says so under its row and leaves the
// others working.
import { warmComposer } from './composerCode'
import { Link, navigate } from '../../lib/router'
import { AppNavigation, NavCaption, NavItem, NavSettings } from '../../ui/layout'
import { Icon, type IconName } from '../../ui/icons'
import { compose } from './core/composer'
import { describeIndex, indexStatus } from './core/indexStatus'
import { mailboxLabel, orderMailboxes } from './core/mailboxes'
import { POLICY_OFF } from './core/accounts'
import { connectedAccounts, ownAccounts, ownMailboxes, state, type MailAccount } from './core/state'
import { openMailbox, openUnified, roleMailbox, selectedScope } from './core/store'
import { COMBINED, inboxUnreadOf, mailboxName, selectMailbox } from './core/selection'
import { connectUrl } from './core/api'
import { AccountDot, StackedDots } from './parts'

const icons: Record<string, IconName> = {
  inbox: 'inbox', starred: 'star', snoozed: 'snooze', scheduled: 'scheduled', drafts: 'file', sent: 'send', archive: 'archive', junk: 'junk', trash: 'trash',
}
/** Unread counts in these folders are noise; Drafts shows how many drafts there are. */
const quiet = new Set(['sent', 'trash', 'archive', 'junk', 'snoozed'])

function countFor(role: string | null, unread: number, total: number): number {
  if (role === 'drafts' || role === 'scheduled') return total
  return quiet.has(role ?? '') ? 0 : unread
}

/** Unread across inboxes; how many drafts across Drafts; nothing elsewhere. */
function combinedCount(role: string): number {
  if (role !== 'inbox' && role !== 'drafts') return 0
  return ownAccounts().reduce((n, a) => {
    const m = roleMailbox(a.id, role)
    return n + (m ? (role === 'drafts' ? m.totalEmails : m.unreadEmails) : 0)
  }, 0)
}

const count = (n: number) => (n > 9999 ? '9999+' : String(n))

export function Sidebar() {
  const view = state.view
  const path = location.pathname
  const settings = path.startsWith('/mail/settings')
  const go = (fn: () => void) => {
    if (settings) navigate('/mail')
    fn()
  }
  const scope = selectedScope()
  // All mailboxes is the person's own mailboxes together; group mailboxes are opened one at a time.
  const several = ownMailboxes().length > 1
  const selected = scope === 'all' ? null : state.accounts.find((a) => a.id === scope) ?? null
  const totalUnread = ownAccounts().reduce((n, a) => n + inboxUnreadOf(a), 0)
  return (
    <AppNavigation label="Folders"
      top={
        <button className="btn btn-primary nav-new mail-compose-btn" type="button" title="New message (c)" disabled={connectedAccounts().length === 0} onPointerDown={warmComposer} onClick={() => void compose()}>
          <Icon name="pencil" size={18} /><span>New message</span>
        </button>
      }
      footer={<NavSettings name="Mail settings" href="/mail/settings" active={settings && path !== '/mail/settings/add'} />}>
      <section className="mail-boxes" aria-label="Mailboxes">
        <NavCaption title="Mailboxes" />
        {several && (
          <NavItem name="All mailboxes" lead={<StackedDots colours={ownMailboxes().map((a) => a.colour)} />} className="strong-count"
            active={!settings && scope === 'all'} count={totalUnread > 0 ? count(totalUnread) : undefined} onClick={() => go(() => void selectMailbox('all'))} />
        )}
        {state.accounts.map((a) => <MailboxRow key={a.id} a={a} active={!settings && scope === a.id} go={go} />)}
        <NavItem name="Add mailbox" icon="plus" href="/mail/settings/add" active={path === '/mail/settings/add'} />
      </section>
      <section className="mail-folders" aria-label="Folders">
        <NavCaption title="Folders" />
        {selected ? <MailboxFolders a={selected} settings={settings} go={go} /> : COMBINED
          .filter(({ role }) => role === 'starred' || ownAccounts().some((a) => roleMailbox(a.id, role)))
          .map((c) => {
            const n = combinedCount(c.role)
            return (
              <NavItem key={c.role} name={c.label} icon={icons[c.role]} active={!settings && view?.kind === 'unified' && !view.account && view.role === c.role}
                count={n > 0 ? count(n) : undefined} className={c.role === 'inbox' ? 'strong-count' : undefined} onClick={() => go(() => void openUnified(c.role))} />
            )
          })}
      </section>
    </AppNavigation>
  )
}

/** One mailbox under Mailboxes: its dot, address and unread mail; signing in again when that is needed. */
function MailboxRow({ a, active, go }: { a: MailAccount, active: boolean, go: (fn: () => void) => void }) {
  const s = indexStatus.byAccount[a.id]
  const index = state.semanticEnabled && s ? describeIndex(s, indexStatus.problem) : null
  const n = inboxUnreadOf(a)
  return (
    <div className="mail-box" data-account={a.username}>
      <NavItem name={<><span className="mail-box-name">{mailboxName(a)}</span>{index && (
        <span className={`mail-index ${index.tone}`} role="img" aria-label={`Search by meaning: ${index.label}`} title={`Search by meaning: ${index.label}\n${index.detail}`}>
          <Icon name="sparkles" size={13} />
        </span>
      )}</>} lead={<AccountDot colour={a.colour} />} title={a.username} active={active} dim={!a.connected}
        count={n > 0 ? count(n) : undefined} onClick={() => go(() => (a.connected ? void selectMailbox(a.id) : navigate('/mail/settings')))} />
      {!a.connected && (
        <div className="mail-problem">
          <span title={a.error}><Icon name="alert" size={15} />{a.needsSignIn ? 'Signed out' : a.error === POLICY_OFF ? 'Switched off' : 'Not reachable'}</span>
          {a.needsSignIn && !a.owned && (a.auth === 'oauth' && a.provider
            ? <a className="btn" href={connectUrl({ address: a.username, provider: a.provider })}>Sign in</a>
            : <Link className="btn" href="/mail/settings">Sign in</Link>)}
        </div>
      )}
    </div>
  )
}

/** The selected mailbox's folders: Inbox, Starred, its other role folders, then its own as a tree. */
function MailboxFolders({ a, settings, go }: { a: MailAccount, settings: boolean, go: (fn: () => void) => void }) {
  const view = state.view
  if (!a.connected) return null
  const ordered = orderMailboxes(a.mailboxes)
  const rows = ordered.map(({ mailbox, depth }) => {
    const n = countFor(mailbox.role, mailbox.unreadEmails, mailbox.totalEmails)
    return (
      <NavItem key={mailbox.id} name={mailboxLabel(mailbox)} icon={icons[mailbox.role ?? ''] ?? 'folder'} className={`depth-${Math.min(depth, 4)}${mailbox.role === 'inbox' ? ' strong-count' : ''}`}
        active={!settings && view?.kind === 'mailbox' && view.account === a.id && view.mailboxId === mailbox.id}
        count={n > 0 ? count(n) : undefined} onClick={() => go(() => void openMailbox(a.id, mailbox.id))} />
    )
  })
  // Starred, a search for the star rather than a folder, right under the Inbox.
  rows.splice(ordered.findIndex(({ mailbox }) => mailbox.role === 'inbox') + 1, 0, (
    <NavItem key="starred" name="Starred" icon="star" active={!settings && view?.kind === 'unified' && view.account === a.id && view.role === 'starred'}
      onClick={() => go(() => void openUnified('starred', a.id))} />
  ))
  return <>{rows}</>
}
