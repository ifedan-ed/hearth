/**
 * Actions on whole conversations, shared by the list row buttons, the reader
 * toolbar and keyboard shortcuts. A conversation is named by its thread
 * reference, which carries its account.
 */
import { ask } from '../../../ui/ui'
import { observable } from './reactive'
import * as nc from './api'
import { showAction } from './toast'
import type { Email } from './types'
import { emails, handleError, isGroup, refOf, splitRef, state, threadRefOf } from './state'
import { currentRole, destroyThreads, ensureRoleMailbox, goPage, hasNext, moveThreads, openThread, PAGE, refreshAccount, setKeyword, threadEmails, viewMailboxFor } from './store'
import { whenText } from './when'

/** The conversation whose snooze time is being picked (toolbar or "b"). */
export const snoozing = observable({ thread: null as string | null })

/**
 * Folders a conversation can be snoozed from. Never in a group mailbox:
 * timed work (snooze, send later, remind) is done later by Hearth with
 * the person's own sign-in, in their own mailbox only.
 */
export function canSnooze(role: string | null, acct: string): boolean {
  return !isGroup(acct) && !['snoozed', 'scheduled', 'drafts', 'trash'].includes(role ?? '')
}

export function threadOfRow(ref: string): string | null {
  const e = emails.get(ref)
  return e ? threadRefOf(e) : null
}

export function isThreadUnread(threadRef: string): boolean {
  return threadEmails(threadRef).some((e) => !e.keywords.$seen)
}

/**
 * The star rule for a conversation, one for the list row, its hover
 * button, the reader toolbar, the selection menu and the "s" key: it is
 * starred when any of its messages carries $flagged, whichever one.
 */
export function threadFlagged(members: Email[]): boolean {
  return members.some((e) => e.keywords.$flagged)
}

/**
 * The messages whose $flagged changes when a conversation is starred
 * (`on`) or unstarred. Starring flags the newest message, as most mail
 * apps do (the newest that is not a draft, unless only drafts are left),
 * and nothing when it is starred already; unstarring takes the flag off
 * every flagged message, so no star is left behind on an older one.
 */
export function flagTargets(members: Email[], on: boolean): Email[] {
  if (!on) return members.filter((e) => e.keywords.$flagged)
  if (threadFlagged(members)) return []
  const written = members.filter((e) => !e.keywords.$draft)
  const pool = written.length ? written : members
  const newest = pool.reduce<Email | undefined>((a, e) => (!a || Date.parse(e.receivedAt) >= Date.parse(a.receivedAt) ? e : a), undefined)
  return newest ? [newest] : []
}

export function isThreadFlagged(threadRef: string): boolean {
  return threadFlagged(threadEmails(threadRef))
}

// byAccount splits conversations by their account: a move is one call per
// account (each has its own folders).
function byAccount(threadRefs: string[]): Map<string, string[]> {
  const out = new Map<string, string[]>()
  for (const t of threadRefs) {
    const acct = splitRef(t).acct
    out.set(acct, [...(out.get(acct) ?? []), t])
  }
  return out
}

// moveToRole moves conversations to each account's folder with that role
// (made when missing).
async function moveToRole(threadRefs: string[], role: string, name: string) {
  await Promise.all([...byAccount(threadRefs)].map(async ([acct, group]) => {
    try {
      await moveThreads(group, await ensureRoleMailbox(acct, role, name))
    } catch (e) {
      handleError(e, acct)
    }
  }))
}

/** Archive conversations (one, or a selection). */
export async function archive(...threadRefs: string[]) {
  await moveToRole(threadRefs, 'archive', 'Archive')
}

/** Move to Trash, or delete for good, once agreed to, when already in Trash. False: not agreed to. */
export async function trash(...threadRefs: string[]) {
  if (currentRole() === 'trash') {
    const n = threadRefs.length
    if (!n || !(await ask(`Delete ${n === 1 ? 'this conversation' : `${n} conversations`} for good?`, 'Delete'))) return false
    for (const group of byAccount(threadRefs).values()) void destroyThreads(group)
    return true
  }
  void moveToRole(threadRefs, 'trash', 'Trash')
  return true
}

export function markJunk(...threadRefs: string[]) {
  void moveToRole(threadRefs, 'junk', 'Junk')
}

export function toggleRead(threadRef: string) {
  const members = threadEmails(threadRef)
  const unread = members.some((e) => !e.keywords.$seen)
  void setKeyword(members.map(refOf), '$seen', unread)
}

/** Mark conversations read (every message) or unread (as toggleRead does it). */
export function setRead(threadRefs: string[], read: boolean) {
  if (read) {
    const unread = threadRefs.flatMap((t) => threadEmails(t)).filter((e) => !e.keywords.$seen)
    if (unread.length) void setKeyword(unread.map(refOf), '$seen', true)
  } else {
    // Like most mail apps: only the newest message of each becomes unread.
    const last = threadRefs.map((t) => threadEmails(t).at(-1)).filter((e): e is NonNullable<typeof e> => !!e)
    if (last.length) void setKeyword(last.map(refOf), '$seen', false)
  }
}

export function markRead(threadRef: string) {
  setRead([threadRef], true)
}

export function markUnread(threadRef: string) {
  setRead([threadRef], false)
}

export function toggleFlag(threadRef: string) {
  setFlag([threadRef], !isThreadFlagged(threadRef))
}

/** Star conversations or take every star off them (flagTargets says which messages). */
export function setFlag(threadRefs: string[], on: boolean) {
  const refs = threadRefs.flatMap((t) => flagTargets(threadEmails(t), on)).map(refOf)
  if (refs.length) void setKeyword(refs, '$flagged', on)
}

/** Select the row `step` away from the open one (j/k), past the page's end on the next page. */
export async function stepSelection(step: 1 | -1) {
  const threadsOf = () => state.list.map((ref) => threadOfRow(ref)).filter((t): t is string => !!t)
  let rows = threadsOf()
  const i = state.selectedThread ? rows.indexOf(state.selectedThread) : -1
  let to = Math.max(0, i + step)
  if (i >= 0 && !rows[i + step] && (step > 0 ? hasNext() : state.page > 1)) {
    const { page } = state
    await goPage(page + step)
    if (state.page === page) return
    rows = threadsOf()
    to = step > 0 ? 0 : rows.length - 1
  }
  const next = rows[Math.min(rows.length - 1, to)]
  if (next) void openThread(next)
}

/** Position of the open conversation in the whole list, for the reader's "53 / 1240". */
export function selectionPosition(): { index: number, count: number, last: boolean } | null {
  if (!state.selectedThread) return null
  const at = state.list.findIndex((ref) => threadOfRow(ref) === state.selectedThread)
  if (at === -1) return null
  const before = (state.page - 1) * PAGE
  return { index: before + at, count: state.total ?? before + state.list.length, last: at === state.list.length - 1 && !hasNext() }
}

/**
 * Snooze: the conversation leaves the folder for Snoozed until the time,
 * then the server brings it back to the Inbox, unread, on top. Only the
 * messages in the current folder move (a Sent copy stays in Sent).
 */
export async function snooze(threadRef: string, until: Date) {
  const acct = splitRef(threadRef).acct
  const from = viewMailboxFor(acct)
  const ids = threadEmails(threadRef).filter((e) => from === null || e.mailboxIds[from]).map((e) => e.id)
  try {
    const snoozedId = await ensureRoleMailbox(acct, 'snoozed', 'Snoozed')
    // The job first: if it cannot be registered nothing moves.
    const subject = threadEmails(threadRef).at(-1)?.subject ?? ''
    const key = await nc.addSnooze(acct, ids, snoozedId, until, subject)
    await moveThreads([threadRef], snoozedId)
    showAction(`Snoozed until ${whenText(until)}`, 'Undo', () => void unsnooze(acct, key, threadRef), 6000)
  } catch (e) {
    handleError(e, acct)
  }
}

/** Bring a snoozed conversation back now (the server does the move). */
export async function unsnooze(acct: string, key: string | null, threadRef: string) {
  try {
    if (key !== null && await nc.runTimed(acct, 'snooze', key)) {
      // Hearth's scheduler moves it back at once; the change comes in on
      // the event stream.
    } else {
      // No job (it was removed): move it back by hand.
      await moveThreads([threadRef], await ensureRoleMailbox(acct, 'inbox', 'Inbox'))
    }
    await refreshAccount(acct)
  } catch (e) {
    handleError(e, acct)
  }
}

/** The snooze job holding a message, if any. */
export async function snoozeOf(acct: string, emailId: string): Promise<nc.Timed | null> {
  const jobs = await nc.timedWork(acct)
  return jobs.find((j) => j.kind === 'snooze' && j.emailIds.includes(emailId)) ?? null
}
