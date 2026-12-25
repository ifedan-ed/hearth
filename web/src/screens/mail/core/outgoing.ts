/**
 * Drafts and sending, for whichever account a message is sent from.
 *
 * A draft lives in the From account's Drafts folder and is replaced on
 * each save (JMAP emails are immutable). Sending creates the message,
 * submits it and moves it to Sent in one request; sending later leaves it
 * in Scheduled for Hearth's scheduler.
 */
import { currentBoot } from '../../../lib/boot'
import * as nc from './api'
import type { Identity, Invocation } from './types'
import { sentParts, toEmailCreate, type Draft } from './compose'
import { account, client, connectedAccounts, splitRef } from './state'
import type { EmailAddress } from './types'
import { ensureRoleMailbox, forgetEmail, roleMailbox, setKeyword, setOrThrow } from './store'

/**
 * Every identity of every connected mailbox, for the From menu. A group
 * mailbox's address is offered once, under the group mailbox: the mail
 * server also lists it among each member's own identities, but mail sent
 * from there would be filed in the member's own Sent, where the other
 * members never see it.
 */
export function allIdentities(): { acct: string, identity: Identity }[] {
  const live = connectedAccounts()
  const ofGroups = (conn: string) => new Set(live.filter((g) => g.group?.conn === conn)
    .flatMap((g) => [g.username, ...g.identities.map((i) => i.email)]).map((x) => x.toLowerCase()))
  return live.flatMap((a) => {
    const theirs = a.group ? null : ofGroups(a.id)
    return a.identities.filter((i) => !theirs?.has(i.email.toLowerCase())).map((identity) => ({ acct: a.id, identity }))
  })
}

/**
 * Who a message from a group mailbox is sent by: the member, in the
 * Sender header (RFC 5322 3.6.2: the mailbox of the one who sent it when
 * that is not the author), so From stays the group's address and name
 * and the message still says who wrote it, to the recipient and to the
 * other members in the group's Sent. Null for the person's own mail.
 *
 * The member as Hearth knows her: her name in Hearth (her username when
 * she has none) and her connection's own address. Hearth refuses any
 * other Sender in a group mailbox (internal/mailapp groupSenderRefusal),
 * so both sides take it from the same place.
 */
export function senderFor(acct: string): EmailAddress | null {
  const conn = account(account(acct)?.group?.conn ?? '')
  if (!conn) return null
  const user = currentBoot()?.user
  return { name: user ? user.displayName || user.username : null, email: conn.username }
}

export function identityFor(acct: string, id: string | null): Identity | null {
  const list = account(acct)?.identities ?? []
  return list.find((i) => i.id === id) ?? list[0] ?? null
}

/** The account's own addresses, to leave out of reply-all. */
export function ownAddresses(acct: string): string[] {
  const a = account(acct)
  return a ? [...a.identities.map((i) => i.email), a.username] : []
}

export async function upload(acct: string, file: Blob, type: string) {
  return client(acct).upload(file, type)
}

/**
 * Blobs belong to one account. When a forward or a draft moves to another
 * From account, its attachments are copied over: downloaded from the old
 * account and uploaded to the new one, in the browser.
 */
async function bringAttachments(draft: Draft) {
  for (const a of draft.attachments) {
    if (a.mode !== 'attach' || !a.blobId || !a.acct || a.acct === draft.account) continue
    const source = client(a.acct)
    const url = await source.blobObjectUrl(a.blobId, a.name, a.type)
    const data = await (await fetch(url)).blob()
    const uploaded = await upload(draft.account, data, a.type)
    a.blobId = uploaded.blobId
    a.acct = draft.account
  }
}

/** Save or replace the server copy of a draft; returns where it now lives. */
export async function saveDraft(draft: Draft): Promise<{ id: string, acct: string }> {
  const identity = identityFor(draft.account, draft.identityId)
  if (!identity) throw new Error('This mailbox has no sending identity.')
  // A new mailbox may have no Drafts folder yet (a fresh IMAP account
  // often has only an Inbox): it is made, as Archive is.
  const drafts = { id: await ensureRoleMailbox(draft.account, 'drafts', 'Drafts') }
  await bringAttachments(draft)
  const sameAccount = draft.savedId && draft.savedAccount === draft.account
  const r = await setOrThrow(draft.account, {
    create: { d: toEmailCreate(draft, identity, drafts.id, { $draft: true }, senderFor(draft.account)) },
    ...(sameAccount ? { destroy: [draft.savedId] } : {}),
  })
  if (draft.savedId && draft.savedAccount && !sameAccount) {
    // The From account changed: the old copy goes from the old account.
    await setOrThrow(draft.savedAccount, { destroy: [draft.savedId] }).catch(() => undefined)
  }
  const id = r.s.args.created.d.id as string
  await attachFrom(draft, id).catch(() => undefined)
  return { id, acct: draft.account }
}

/**
 * The files of a saved draft from the draft itself. A file's blob is an
 * upload the server keeps for an hour, or a part of the draft this save
 * replaced, which is gone now: either way the next save, or the send,
 * was refused for it ("blob not found"). The saved copy has them all.
 */
async function attachFrom(draft: Draft, id: string) {
  const files = sentParts(draft)
  if (files.length === 0) return
  const c = client(draft.account)
  const r = await c.request([['Email/get', { accountId: c.accountId, ids: [id], properties: ['attachments'], bodyProperties: ['blobId', 'name', 'cid'] }, 'a']])
  const parts = (r.a.args.list[0]?.attachments ?? []) as { blobId: string | null, name: string | null, cid: string | null }[]
  for (const a of files) {
    // By name or Content-ID, each part once: servers list the pictures
    // before or after the files.
    const i = parts.findIndex((p) => p.blobId && (a.cid ? p.cid === a.cid : p.name === a.name))
    if (i === -1) continue
    a.blobId = parts.splice(i, 1)[0].blobId!
    a.acct = draft.account
  }
}

export async function discardDraft(draft: Draft) {
  if (draft.savedId && draft.savedAccount) {
    await setOrThrow(draft.savedAccount, { destroy: [draft.savedId] })
    forgetEmail(draft.savedAccount, draft.savedId)
  }
}

/** What the sent message answers, to flag the original. */
export interface Answering { ref: string, kind: 'reply' | 'forward' }

export interface SentInfo {
  emailId: string
  submissionId: string
  /** An IMAP mailbox's: emailId names the draft there, not the message in Sent. */
  messageId?: string
}

/**
 * Send in one request: create the message in Drafts, submit it, and on
 * success move it to Sent and clear the draft flag (RFC 8621 7.5).
 */
export async function send(draft: Draft, answering: Answering | null): Promise<SentInfo> {
  const acct = draft.account
  const identity = identityFor(acct, draft.identityId)
  if (!identity) throw new Error('This mailbox has no sending identity.')
  const drafts = { id: await ensureRoleMailbox(acct, 'drafts', 'Drafts') }
  const sent = { id: await ensureRoleMailbox(acct, 'sent', 'Sent') }
  if (draft.to.length + draft.cc.length + draft.bcc.length === 0) throw new Error('Add a recipient.')
  await bringAttachments(draft)
  const c = client(acct)
  const accountId = c.accountId
  const sameAccount = draft.savedId && draft.savedAccount === acct
  const calls: Invocation[] = [
    ['Email/set', {
      accountId,
      create: { draft: toEmailCreate(draft, identity, drafts.id, { $draft: true }, senderFor(acct)) },
      ...(sameAccount ? { destroy: [draft.savedId] } : {}),
    }, 'e'],
    ['EmailSubmission/set', {
      accountId,
      create: { sub: { identityId: identity.id, emailId: '#draft' } },
      onSuccessUpdateEmail: { '#sub': { [`mailboxIds/${drafts.id}`]: null, [`mailboxIds/${sent.id}`]: true, 'keywords/$draft': null } },
    }, 's'],
  ]
  const r = await c.request(calls)
  // Made but not sent: the copy in Drafts is the draft from now on (the
  // one saved before it went with this request), so the next save
  // replaces it instead of leaving it behind.
  const made = r.e.args.created?.draft?.id as string | undefined
  if (made && r.s.args.notCreated?.sub) {
    draft.savedId = made
    draft.savedAccount = acct
    await attachFrom(draft, made).catch(() => undefined)
  }
  const notCreated = r.e.args.notCreated?.draft ?? r.s.args.notCreated?.sub
  if (notCreated) throw new Error(notCreated.description || notCreated.type || 'The mail server did not accept the message.')
  const info: SentInfo = { emailId: r.e.args.created.draft.id as string, submissionId: r.s.args.created.sub.id as string,
    messageId: r.e.args.created.draft.messageId?.[0] as string | undefined }
  await afterSending(draft, answering)
  return info
}

/** The old draft goes (from another account too); the original is flagged. */
async function afterSending(draft: Draft, answering: Answering | null) {
  if (draft.savedId && draft.savedAccount && draft.savedAccount !== draft.account) {
    await setOrThrow(draft.savedAccount, { destroy: [draft.savedId] }).catch(() => undefined)
  }
  if (draft.savedId && draft.savedAccount) forgetEmail(draft.savedAccount, draft.savedId)
  if (answering && account(splitRef(answering.ref).acct)?.connected) {
    void setKeyword([answering.ref], answering.kind === 'forward' ? '$forwarded' : '$answered', true)
  }
}

/**
 * Send later: the message waits in Scheduled, and Hearth's scheduler
 * submits it at its time (to the second, with every browser closed),
 * then files it in Sent and sets the reminder after it, if asked.
 */
export async function sendLater(draft: Draft, answering: Answering | null, at: Date, remindAt: Date | null): Promise<{ emailId: string, key: string }> {
  const acct = draft.account
  const identity = identityFor(acct, draft.identityId)
  if (!identity) throw new Error('This mailbox has no sending identity.')
  if (draft.to.length + draft.cc.length + draft.bcc.length === 0) throw new Error('Add a recipient.')
  await bringAttachments(draft)
  const scheduled = await ensureRoleMailbox(acct, 'scheduled', 'Scheduled')
  const sameAccount = draft.savedId && draft.savedAccount === acct
  const r = await setOrThrow(acct, {
    create: { d: toEmailCreate(draft, identity, scheduled, { $draft: true }, senderFor(acct)) },
    ...(sameAccount ? { destroy: [draft.savedId] } : {}),
  })
  const emailId = r.s.args.created.d.id as string
  // The draft it was made from is gone; taken back, its files are here.
  await attachFrom(draft, emailId).catch(() => undefined)
  let key: string
  try {
    key = await nc.addSendLater(acct, emailId, identity.id, at, remindAt, draft.subject)
  } catch (e) {
    // Nothing would send it: the message in Scheduled is the draft now, and
    // goes when that is saved or sent.
    draft.savedId = emailId
    draft.savedAccount = acct
    throw e
  }
  await afterSending(draft, answering)
  return { emailId, key }
}

/** Take back a scheduled message before it goes: the job removed, the message back in Drafts. */
export async function cancelScheduled(acct: string, emailId: string) {
  const drafts = { id: await ensureRoleMailbox(acct, 'drafts', 'Drafts') }
  const scheduled = roleMailbox(acct, 'scheduled')
  const job = (await nc.timedWork(acct)).find((j) => j.kind === 'send' && j.emailIds.includes(emailId))
  if (!job || !(await nc.cancelTimed(acct, 'send', job.key))) throw new Error('It has already been sent.')
  await setOrThrow(acct, { update: { [emailId]: { ...(scheduled ? { [`mailboxIds/${scheduled.id}`]: null } : {}), [`mailboxIds/${drafts.id}`]: true, 'keywords/$draft': true } } })
}

/** When a message in Scheduled goes out, if it is waiting. */
export async function pendingSend(acct: string, emailId: string): Promise<{ key: string, at: string } | null> {
  const job = (await nc.timedWork(acct)).find((j) => j.kind === 'send' && j.emailIds.includes(emailId))
  return job ? { key: job.key, at: job.at } : null
}
