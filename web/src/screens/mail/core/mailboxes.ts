/** Ordering and labelling of mailboxes for the sidebar. */
import type { Mailbox } from './types'

const ROLE_ORDER = ['inbox', 'snoozed', 'drafts', 'scheduled', 'sent', 'archive', 'junk', 'trash']

const ROLE_LABELS: Record<string, string> = {
  inbox: 'Inbox', starred: 'Starred', snoozed: 'Snoozed', drafts: 'Drafts', scheduled: 'Scheduled', sent: 'Sent', archive: 'Archive', junk: 'Junk', trash: 'Trash',
}

/** The label of a role ("sent" -> "Sent"). */
export function roleLabel(role: string): string {
  return ROLE_LABELS[role] ?? role
}

/** Servers name role folders differently ("Sent Items", "Deleted Items"). */
export function mailboxLabel(m: Mailbox): string {
  return (m.role && ROLE_LABELS[m.role]) || m.name
}

export interface MailboxNode { mailbox: Mailbox, depth: number }

/**
 * Role folders first in a fixed order, then the rest as a tree, siblings by
 * sortOrder then name.
 */
export function orderMailboxes(list: Mailbox[]): MailboxNode[] {
  const children = new Map<string | null, Mailbox[]>()
  const ids = new Set(list.map((m) => m.id))
  for (const m of list) {
    const parent = m.parentId && ids.has(m.parentId) ? m.parentId : null
    const bucket = children.get(parent) ?? []
    bucket.push(m)
    children.set(parent, bucket)
  }
  const rank = (m: Mailbox) => {
    const i = m.role ? ROLE_ORDER.indexOf(m.role) : -1
    return i === -1 ? ROLE_ORDER.length : i
  }
  const sort = (a: Mailbox, b: Mailbox) => rank(a) - rank(b) || a.sortOrder - b.sortOrder || a.name.localeCompare(b.name)
  const out: MailboxNode[] = []
  const walk = (parent: string | null, depth: number) => {
    for (const m of (children.get(parent) ?? []).sort(sort)) {
      out.push({ mailbox: m, depth })
      walk(m.id, depth + 1)
    }
  }
  walk(null, 0)
  return out
}

export function byRole(list: Mailbox[], role: string): Mailbox | undefined {
  return list.find((m) => m.role === role)
}

/**
 * Folders this app makes itself and finds again by role. A server that
 * does not know the role (it is newer than RFC 8621's list) gets a plain
 * folder of that name instead; it is given the role here, in the app only,
 * so everything that looks for the role finds it.
 */
export const OWN_FOLDERS: Record<string, string> = { snoozed: 'Snoozed', scheduled: 'Scheduled' }

export function withLocalRoles(list: Mailbox[]): Mailbox[] {
  let out = list
  for (const [role, name] of Object.entries(OWN_FOLDERS)) {
    if (out.some((m) => m.role === role)) continue
    // At the top, or else under the Inbox, where some servers keep them all.
    const at = (parent?: string | null) => out.findIndex((m) => !m.role && (m.parentId || null) === parent && m.name.toLowerCase() === name.toLowerCase())
    const top = at(null)
    const i = top === -1 ? at(byRole(list, 'inbox')?.id) : top
    if (i !== -1) out = out.map((m, j) => (j === i ? { ...m, role } : m))
  }
  return out
}
