/**
 * Opening one message, whatever named it: a row of the list (a folder, a
 * search), a link from Hearth's own search, a notification. One way in,
 * so a draft is the same thing wherever it is met: it opens in the
 * composer, as from Drafts, and is never read as received mail (found by
 * a search it used to open in the reader, 2026-12-10).
 */
import { editDraft } from './composer'
import { emails, handleError, splitRef, threadRefOf } from './state'
import { currentRole, GONE, hasBody, loadBodies, loadUnknown, openThread, roleMailbox, threadEmails } from './store'
import { showNotice } from './toast'
import type { Email } from './types'

/**
 * Whether an email is a draft still being written: it lies in its
 * mailbox's Drafts folder. The $draft keyword alone does not say so: a
 * message waiting in Scheduled carries it too, and that one is read, with
 * its Cancel send.
 */
export function isDraft(e: Email): boolean {
  const drafts = roleMailbox(e.acct, 'drafts')?.id
  return !!drafts && !!e.mailboxIds[drafts]
}

/**
 * Open the email with this reference, loading it first when the cache
 * does not have it. A draft opens in the composer with its body loaded;
 * outside Drafts, one that answers a conversation opens that conversation
 * too, under the composer, as when the reply was begun. Anything else
 * opens its conversation. One deleted meanwhile is said to be gone.
 */
export async function openMessage(ref: string): Promise<void> {
  try {
    if (!emails.has(ref)) await loadUnknown([ref])
    const e = emails.get(ref)
    if (!e) {
      showNotice(GONE)
      return
    }
    const thread = threadRefOf(e)
    if (!isDraft(e)) {
      await openThread(thread)
      return
    }
    await loadBodies([ref])
    const draft = emails.get(ref)
    if (!draft || !hasBody(draft)) {
      showNotice(GONE)
      return
    }
    if (currentRole() !== 'drafts' && threadEmails(thread).some((m) => !isDraft(m))) void openThread(thread)
    await editDraft(draft)
  } catch (err) {
    handleError(err, splitRef(ref).acct)
  }
}
