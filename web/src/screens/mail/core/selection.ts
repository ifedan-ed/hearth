/**
 * Which mailboxes the screen shows: one, or All mailboxes. The sidebar's
 * Mailboxes list and the phone's switcher sheet both select through
 * here, so the two always agree. The selection is not stored apart from
 * the view (store.ts selectedScope reads it from the view).
 */
import { state, type MailAccount } from './state'
import { ensureLoaded } from './groupboxes'
import { currentRole, openMailbox, openUnified, roleMailbox } from './store'

/** All mailboxes' folders: Starred is a search for the star in each, the rest each mailbox's folder with the role. */
export const COMBINED: { role: string, label: string }[] = [
  { role: 'inbox', label: 'Inbox' }, { role: 'starred', label: 'Starred' }, { role: 'sent', label: 'Sent' }, { role: 'drafts', label: 'Drafts' },
  { role: 'archive', label: 'Archive' }, { role: 'junk', label: 'Junk' }, { role: 'trash', label: 'Trash' },
]

/** Unread mail in one mailbox's inbox, for its row. */
export const inboxUnreadOf = (a: MailAccount) => (a.connected ? roleMailbox(a.id, 'inbox')?.unreadEmails ?? a.unread : 0)

/** What a mailbox is called in the lists: its address, or its server. */
export const mailboxName = (a: MailAccount) => a.username || a.server

/**
 * Select a mailbox, or All mailboxes ('all'), keeping the folder in view
 * where the new selection has it: Sent of one mailbox becomes Sent of all
 * of them, and back. Anything else opens the Inbox.
 */
export async function selectMailbox(scope: string | 'all') {
  const role = currentRole()
  if (scope === 'all') return openUnified(role && COMBINED.some((c) => c.role === role) ? role : 'inbox')
  if (role === 'starred') return openUnified('starred', scope)
  // A group mailbox's folders load after the opening view; a press on
  // its row before that waits for them.
  await ensureLoaded(scope)
  const a = state.accounts.find((x) => x.id === scope)
  const box = (role && roleMailbox(scope, role)) || roleMailbox(scope, 'inbox') || a?.mailboxes[0]
  if (box) return openMailbox(scope, box.id)
}
