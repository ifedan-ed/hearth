/**
 * Which compose window is open. Kept outside the Composer component so the
 * component's code can load lazily on first use.
 */
import { observable, raw } from './reactive'
import type { Email } from './types'
import { dismiss, showAction, showError, showSuccess } from './toast'
import { emptyDraft, newMessageHtml, pickIdentity, replyDraft, textToParagraphs, type ComposeAttachment, type Draft, type ReplyKind } from './compose'
import { account, client, emails, errorText, ownAccounts, refOf } from './state'
import { signatureFor } from './signatures'
import { loadBodies } from './store'
import { viewAccount } from './store'
import * as nc from './api'
import { cancelScheduled, identityFor, ownAddresses, saveDraft, send, sendLater as scheduleSend, type Answering, type SentInfo } from './outgoing'
import { whenText } from './when'
import { cidName, escapeHtml, htmlBodyOf, htmlText, looksLikeHtml, picturesIn, quoteHtml, toFragment } from './html'
import { parseMailto } from './mailto'
import { holdPage } from '../../../lib/stale'
import { cameFrom, goBack, navigate } from '../../../lib/router'

export const composer = observable({
  open: false,
  draft: emptyDraft('', null) as Draft,
  /** The email being answered or forwarded, to flag it after sending. */
  answering: null as Answering | null,
  /** Bumped on every open so the editor remounts with the new content. */
  generation: 0,
  /** Messages in their Undo pause or on their way: a window of its own waits for them before it closes. */
  pending: 0,
})

// The save of the message on screen, from its composer, which alone can
// read the editor: true once nothing of it would be lost.
let keep: (() => Promise<boolean>) | null = null

/** The composer on screen gives its save; the function returned takes it back. */
export function keepsOpen(save: () => Promise<boolean>): () => void {
  keep = save
  return () => { if (keep === save) keep = null }
}

/**
 * Shows a message in the composer. The one being written there is saved
 * first; what cannot be saved yet stays on screen, and the person is told:
 * the new one is not opened then (false).
 */
async function open(draft: Draft, answering: Answering | null): Promise<boolean> {
  if (composer.open && keep && !(await keep())) {
    showError(composer.draft.attachments.some((a) => a.state === 'uploading')
      ? 'The open message still has a file on its way, so it stays here.'
      : 'The open message could not be saved, so it stays here.')
    return false
  }
  composer.draft = draft
  composer.answering = answering
  composer.open = true
  composer.generation++
  return true
}

/**
 * The mailbox a new message comes from: the one selected in the sidebar;
 * with All mailboxes, the person's own Hearth Mail address (native), else
 * the first in their list. A reply does not come here: it answers from
 * the address the message was sent to (replyDraft, pickIdentity).
 */
export function defaultAccount(): string {
  const inView = viewAccount()
  if (inView && account(inView)?.connected) return inView
  return defaultMailbox()
}

/** The default sender when no one mailbox is selected: one of the person's own. */
export function defaultMailbox(): string {
  const live = ownAccounts()
  return (live.find((a) => a.native) ?? live[0])?.id ?? ''
}

/** Starts a new message; `fill` adds to it before it is shown. */
export function compose(to: { name: string | null, email: string }[] = [], acct = defaultAccount(), fill?: (d: Draft) => void): Promise<boolean> {
  const a = account(acct)
  const identity = pickIdentity(a?.identities ?? [], null, a?.username ?? '')
  const draft = emptyDraft(acct, identity)
  draft.to = to
  draft.html = newMessageHtml(signatureFor(acct, identity?.email, 'new'))
  fill?.(draft)
  return open(draft, null)
}

/**
 * Open the composer from a mailto: link (core/mailto.ts): recipients,
 * subject, the message it answers and the body as the link gives them,
 * the body's lines above the signature. It comes from the person's
 * default mailbox, whichever one is in view: a link is clicked anywhere
 * in Hearth, or in another program.
 */
export function composeFromMailto(link: string): boolean {
  const fields = parseMailto(link)
  if (!fields) return false
  void compose(fields.to, defaultMailbox(), (d) => {
    d.cc = fields.cc
    d.bcc = fields.bcc
    d.subject = fields.subject
    if (fields.inReplyTo.length) {
      d.inReplyTo = fields.inReplyTo
      d.references = fields.inReplyTo
    }
    if (fields.body) {
      // A blank line parts paragraphs; a single line break stays one.
      const body = fields.body.split('\n\n').map((p) => `<p>${escapeHtml(p).replace(/\n/g, '<br>')}</p>`).join('')
      d.html = body + d.html.replace(/^<p><\/p>/, '')
    }
  })
  return true
}

/**
 * The text of a message's first body part of a type. JMAP lists the
 * plain part under htmlBody when there is no HTML one (and the other way
 * round), so the type is checked, as the reader does (Frame.tsx).
 */
function partValue(email: Email, parts: Email['textBody'], type: string): string {
  const id = parts?.find((p) => p.type === type)?.partId
  return (id ? email.bodyValues?.[id]?.value : undefined) ?? ''
}

/** The text of a message: its plain part (unless that is really HTML), or the HTML as text. */
export function bodyTextOf(email: Email): string {
  const text = partValue(email, email.textBody, 'text/plain')
  if (text && !looksLikeHtml(text)) return text
  const html = partValue(email, email.htmlBody, 'text/html') || text
  return htmlText(html) || email.preview
}

/**
 * The message being answered or forwarded, as the quote's HTML: its HTML
 * part sanitised for the composer (quoteHtml), else a plain part that is
 * really HTML, read the same way, else its text, escaped, line breaks kept.
 */
export function quoteBodyOf(email: Email, cids: Record<string, string> = {}): string {
  const html = htmlBodyOf(email)
  if (html) return quoteHtml(html, cids)
  const text = (email.textBody ?? []).filter((p) => p.type === 'text/plain').map((p) => (p.partId ? email.bodyValues?.[p.partId]?.value ?? '' : '')).join('\n')
  if (looksLikeHtml(text)) return quoteHtml(text, cids)
  return textToParagraphs(text || email.preview)
}

/**
 * The inline (cid:) pictures the message's body shows, as the quote
 * carries them: each part as a blob: address for the editor and as an
 * inline part of the answer, from the blob already on the account (as
 * Gmail does). A picture that cannot be fetched is left out.
 */
async function quotedPictures(email: Email): Promise<ComposeAttachment[]> {
  const shown = picturesIn(`${htmlBodyOf(email)}${partValue(email, email.textBody, 'text/plain')}`)
  const parts = (email.attachments ?? []).filter((p) => p.cid && p.blobId && shown.has(cidName(p.cid)))
  const pictures = await Promise.all(parts.map(async (p, i): Promise<ComposeAttachment | null> => {
    try {
      const src = await client(email.acct).blobObjectUrl(p.blobId!, p.name ?? 'picture', p.type)
      return { key: `q-${i}`, name: p.name ?? 'picture', type: p.type, size: p.size, blobId: p.blobId!, acct: email.acct, mode: 'attach', state: 'ready', cid: cidName(p.cid!), src }
    } catch {
      return null
    }
  }))
  return pictures.filter((p): p is ComposeAttachment => !!p)
}

export async function replyTo(kind: ReplyKind, email: Email) {
  const a = account(email.acct)
  const identity = pickIdentity(a?.identities ?? [], email, a?.username ?? '')
  const pictures = await quotedPictures(email)
  const cids = Object.fromEntries(pictures.map((p) => [p.cid!, p.src!]))
  const draft = replyDraft(kind, email, quoteBodyOf(email, cids), identity, ownAddresses(email.acct), signatureFor(email.acct, identity?.email, 'reply'))
  // Pictures sent back inline, not as files: the forward's own list
  // leaves inline parts out, so none is there twice.
  draft.attachments.push(...pictures)
  await open(draft, { ref: refOf(email), kind: kind === 'forward' ? 'forward' : 'reply' })
}

/**
 * Re-open a saved draft from a Drafts folder. Its pictures (inline parts)
 * are shown by blob: addresses in the editor and stay inline parts of
 * the message, with the Content-IDs they had.
 */
export async function editDraft(email: Email) {
  const draft = emptyDraft(email.acct, identityFor(email.acct, null))
  const fromAddress = email.from?.[0]?.email.toLowerCase()
  draft.identityId = account(email.acct)?.identities.find((i) => i.email.toLowerCase() === fromAddress)?.id ?? draft.identityId
  draft.kind = email.inReplyTo?.length ? 'reply' : 'new'
  draft.to = email.to ?? []
  draft.cc = email.cc ?? []
  draft.bcc = email.bcc ?? []
  draft.subject = email.subject ?? ''
  const parts = (email.attachments ?? []).filter((p) => p.blobId)
  const pictures = parts.filter((p) => p.cid && p.disposition === 'inline')
  const urls = await Promise.all(pictures.map((p) => client(email.acct).blobObjectUrl(p.blobId!, p.name ?? 'picture', p.type).catch(() => '')))
  // Every part of it, as the reader shows it: another mail program's draft
  // may have several, or only a plain one.
  let html = htmlBodyOf(email)
  pictures.forEach((p, i) => {
    if (html && urls[i]) html = html.split(`cid:${p.cid!.replace(/^<|>$/g, '')}`).join(urls[i])
  })
  draft.html = html ? bodyHtml(html) : quoteBodyOf(email)
  draft.attachments = parts.map((p, i) => {
    const at = pictures.indexOf(p)
    const picture = at !== -1 && urls[at] ? { cid: p.cid!.replace(/^<|>$/g, ''), src: urls[at] } : {}
    return { key: `d-${i}`, name: p.name ?? 'attachment', type: p.type, size: p.size, blobId: p.blobId!, acct: email.acct, mode: 'attach' as const, state: 'ready' as const, ...picture }
  })
  draft.inReplyTo = email.inReplyTo ?? null
  draft.references = email.references ?? null
  draft.savedId = email.id
  draft.savedAccount = email.acct
  await open(draft, null)
}

/** Open a saved draft by its reference (a composer in a window of its own). */
export async function editDraftByRef(ref: string) {
  await loadBodies([ref])
  const e = emails.get(ref)
  if (!e) throw new Error('The draft is no longer there.')
  await editDraft(e)
}

/** A saved draft's HTML body, sanitised, for the editor. */
function bodyHtml(html: string): string {
  // An inert document: its pictures are never fetched (editor/picture.ts draws them).
  const div = document.implementation.createHTMLDocument('').createElement('div')
  div.append(toFragment(html))
  return div.innerHTML
}

/** Whether there is nothing in a message worth keeping. */
export function isEmpty(d: Draft): boolean {
  return !(d.to.length + d.cc.length + d.bcc.length) && !d.subject.trim() && !d.text.trim() && !d.attachments.length
}

/**
 * Opens a message in a browser window of its own, by its reference in
 * Drafts once `save` has put it there (an empty one as a new message).
 * False when it could not be saved: it stays where it is, and says so.
 */
export async function openWindow(d: Draft, save: () => Promise<boolean>): Promise<boolean> {
  let which = ''
  if (!isEmpty(d)) {
    if (!(await save()) || !d.savedId || !d.savedAccount) {
      showError('The draft could not be saved, so it stays here.')
      return false
    }
    which = `&draft=${encodeURIComponent(`${d.savedAccount}:${d.savedId}`)}`
  }
  window.open(`/mail/compose?window=1${which}`, '_blank', 'popup,width=900,height=800')
  return true
}

/**
 * Saves a draft each time `save` is called, one save after another: two at
 * once both replaced the same saved draft and left two. `bring` readies
 * its pictures; `say` hears how it goes. `save` answers false when what is
 * written is not in Drafts (the save failed, or a file is still coming);
 * `settled` waits for the saves asked for so far.
 */
export function draftSaver(draft: Draft, bring: () => Promise<void>, say: (now: 'saving' | 'saved' | 'failed') => void): { save: () => Promise<boolean>, settled: () => Promise<boolean> } {
  let last = Promise.resolve(true)
  const save = () => (last = last.then(async () => {
    if (isEmpty(draft)) return true
    if (draft.attachments.some((a) => a.state === 'uploading')) return false
    say('saving')
    try {
      await bring()
      const saved = await saveDraft(draft)
      draft.savedId = saved.id
      draft.savedAccount = saved.acct
      say('saved')
      return true
    } catch {
      say('failed')
      return false
    }
  }))
  return { save, settled: () => last }
}

/** How long "Undo" is offered after Send. */
export const UNDO_MS = 5000

/**
 * Send after a short pause in which the user can still take it back, as
 * mature mail apps do. The composer closes at once; Undo reopens it as it
 * was. The draft is already saved on the server, so closing the tab during
 * the pause leaves it in Drafts rather than losing it.
 */
export function sendWithUndo(draft: Draft, answering: Answering | null) {
  const copy = detach(draft)
  // Another message may have the composer by now: it stays.
  if (composer.draft === draft) composer.open = false
  composer.pending++
  let toastId = 0
  const timer = setTimeout(async () => {
    dismiss(toastId)
    try {
      const info = await send(copy, answering)
      const from = copy.sentFrom
      if (from) showAction('Sent', 'Back to the file', () => cameFrom() === from ? goBack(from) : navigate(from), 8000)
      else showSuccess('Sent')
      await setReminder(copy, info)
    } catch (e) {
      showError(errorText(e))
      await open(copy, answering)
    } finally {
      composer.pending--
    }
  }, UNDO_MS)
  toastId = showAction('Sending', 'Undo', () => {
    clearTimeout(timer)
    composer.pending--
    void open(copy, answering)
  }, UNDO_MS)
}

/** A plain copy that later edits in a new compose window cannot touch. */
function detach(draft: Draft): Draft {
  return { ...raw(draft), to: [...raw(draft).to], cc: [...raw(draft).cc], bcc: [...raw(draft).bcc], attachments: raw(draft.attachments).map((a) => ({ ...raw(a) })) }
}

async function setReminder(draft: Draft, sent: SentInfo) {
  if (!draft.remindAt) return
  try {
    await nc.addReminder(draft.account, sent, new Date(draft.remindAt), draft.subject)
  } catch (e) {
    showError(`The reminder was not set: ${errorText(e)}`)
  }
}

/**
 * Send later: the message waits in Scheduled until Hearth's scheduler
 * sends it at its time, with the browser closed or not. Undo (or Cancel
 * send in Scheduled) takes it back to the composer.
 */
export async function sendLater(draft: Draft, answering: Answering | null, at: Date) {
  const copy = detach(draft)
  if (composer.draft === draft) composer.open = false
  composer.pending++
  let emailId: string
  try {
    const remindAt = copy.remindAt && copy.remindAt > at.getTime() ? new Date(copy.remindAt) : null;
    ({ emailId } = await scheduleSend(copy, answering, at, remindAt))
  } catch (e) {
    showError(errorText(e))
    await open(copy, answering)
    return
  } finally {
    composer.pending--
  }
  showAction(`Scheduled for ${whenText(at)}`, 'Undo', async () => {
    try {
      await cancelScheduled(copy.account, emailId)
      copy.savedId = emailId
      copy.savedAccount = copy.account
      await open(copy, answering)
    } catch (e) {
      showError(errorText(e))
    }
  }, 8000)
}

// Leaving the page while a message waits for its Undo pause would drop it
// back to Drafts; ask first.
holdPage(() => composer.pending > 0, true)
// A message being written stays on the page it is written on: the app's
// own load for a newer build waits until the composer is closed (the
// draft is in Drafts either way, but its window would be gone).
holdPage(() => composer.open)
