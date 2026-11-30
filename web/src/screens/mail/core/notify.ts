/**
 * Which newly arrived mail deserves a desktop notification. Pure, so the
 * rules are covered by unit tests; showing the notifications is in
 * mail/notifications.ts.
 *
 * No notification for: mail already read (read in another client), drafts,
 * mail the user sent (it comes from one of their own addresses, or sits in
 * Sent), mail in Junk or Trash, and mail in the folder the user is looking
 * at right now with the tab in front (it appears in the list anyway).
 */
import type { Email } from './types'

export interface NotifyRules {
  /** The account's own addresses, lower-cased. */
  own: Set<string>
  /** Mailbox ids of Junk, Trash, Sent and Drafts. */
  quiet: Set<string>
  /** The mailbox on screen, when the tab is in front; null otherwise. */
  inView: string | null
}

export function shouldNotify(e: Email, rules: NotifyRules): boolean {
  if (e.keywords.$seen || e.keywords.$draft) return false
  const from = e.from?.[0]?.email.toLowerCase()
  if (from && rules.own.has(from)) return false
  const boxes = Object.keys(e.mailboxIds).filter((id) => e.mailboxIds[id])
  if (boxes.length === 0 || boxes.some((id) => rules.quiet.has(id))) return false
  if (rules.inView && boxes.includes(rules.inView)) return false
  return true
}

/** Up to this many arrive together as separate notifications; more become one. */
export const GROUP_OVER = 3

export type Plan = { kind: 'each', emails: Email[] } | { kind: 'group', emails: Email[] }

export function planNotifications(emails: Email[]): Plan | null {
  if (emails.length === 0) return null
  return emails.length > GROUP_OVER ? { kind: 'group', emails } : { kind: 'each', emails }
}
