/**
 * Building outgoing mail as JMAP objects. Pure functions, so the exact wire
 * format is covered by unit tests.
 */
import type { Given } from '../../../lib/handover'
import type { Email, EmailAddress, Identity } from './types'
import { baseSubject, fileSize, longDate } from './format'
import { displayName, formatAddress } from './address'
import { attachedFiles, escapeHtml } from './html'
import type { MessageKind, Placed } from './signatures'

export interface ComposeAttachment {
  /** Local key for the UI list. */
  key: string
  name: string
  type: string
  size: number
  /** Set once uploaded as a blob (attached). */
  blobId?: string
  /** The account whose server holds blobId. */
  acct?: string
  /** Set once shared from Hearth Files (sent as a link). */
  link?: string
  mode: 'attach' | 'link'
  /** tooBig: over a server limit; waits for the switch to a link (or Send does it). */
  state: 'uploading' | 'ready' | 'error' | 'tooBig'
  /** The limit it breaks, in bytes, when tooBig. */
  limit?: number
  progress?: number
  error?: string
  /** Hearth Files path, when the file came from Files. */
  path?: string
  /** The local file, until it is uploaded. */
  file?: File
  /**
   * A picture in the text rather than a file beside it: its Content-ID,
   * and the address the editor shows it by (a blob:, a Hearth address).
   * Sent as an inline part (disposition inline, multipart/related), which
   * Gmail, Outlook and Apple Mail show in place; never listed as a chip.
   */
  cid?: string
  src?: string
}

export interface Draft {
  /** The account the message is sent from. */
  account: string
  identityId: string | null
  to: EmailAddress[]
  cc: EmailAddress[]
  bcc: EmailAddress[]
  subject: string
  /** Rich text from the editor. */
  html: string
  /** Plain text alternative, derived from the editor. */
  text: string
  attachments: ComposeAttachment[]
  inReplyTo: string[] | null
  references: string[] | null
  /** The draft email currently saved on the server, replaced on each save. */
  savedId: string | null
  /** The account savedId lives in (the From account may change after a save). */
  savedAccount: string | null
  /** "Remind me if no reply" by this time (ms), set after sending. */
  remindAt: number | null
  /** New mail or an answer: which signature choice applies when From changes. */
  kind: MessageKind
  /** The address of the open file it was begun from (Send by mail there): the way back to it. */
  sentFrom?: string
  /** What another screen gave it to attach, until the composer has. */
  given?: Given
  /** Mail was left with this message open and not all of it in Drafts. */
  unsaved?: boolean
}

export function emptyDraft(account: string, identity: Identity | null): Draft {
  return {
    account, identityId: identity?.id ?? null, to: [], cc: [], bcc: [], subject: '', html: '', text: '',
    attachments: [], inReplyTo: null, references: null, savedId: null, savedAccount: null, remindAt: null, kind: 'new',
  }
}

/**
 * The identity to answer from: the one the original was addressed to, so
 * a reply to a message sent to an alias comes from that alias; or the
 * one it was sent from, for a message of one's own. Otherwise
 * the account's own address, otherwise the first identity.
 */
export function pickIdentity(identities: Identity[], original: Email | null, username: string): Identity | null {
  const lower = (s: string) => s.toLowerCase()
  if (original) {
    const addressed = new Set([...(original.to ?? []), ...(original.cc ?? []), ...(original.bcc ?? [])].map((a) => lower(a.email)))
    const hit = identities.find((i) => addressed.has(lower(i.email)))
    if (hit) return hit
    // One's own sent message is followed up from the address it went from.
    const own = identities.find((i) => (original.from ?? []).some((a) => lower(a.email) === lower(i.email)))
    if (own) return own
  }
  return identities.find((i) => lower(i.email) === lower(username)) ?? identities[0] ?? null
}

/**
 * The signature block of a new message or an answer, as the editor reads
 * it (editor/schema.ts Signature), or nothing.
 */
export function signatureBlock(signature: Placed | null): string {
  return signature ? `<div class="hearth-signature">${signature.html}</div>` : ''
}

/** A new message's starting HTML: a line to type on, then the signature. */
export function newMessageHtml(signature: Placed | null): string {
  return `<p></p>${signatureBlock(signature)}`
}

/**
 * An answer's starting HTML: a line to type on at the very top, one blank
 * line under it, then the quoted message in its block (editor/schema.ts
 * Quoted), with the signature above or below it as the person chose. The
 * blank line keeps what is typed apart from the signature or the "On ...
 * wrote:" line, as other mail programs do.
 */
function answerHtml(quote: string, signature: Placed | null): string {
  const block = `<div class="hearth-quote">${quote}</div>`
  const sig = signatureBlock(signature)
  return signature?.position === 'below' ? `<p></p><p></p>${block}${sig}` : `<p></p><p></p>${sig}${block}`
}

/** Inline pictures that the HTML refers to, and the HTML with cid: in their place. */
export function inlineParts(html: string, attachments: ComposeAttachment[]): { html: string, parts: ComposeAttachment[] } {
  const parts: ComposeAttachment[] = []
  for (const a of attachments) {
    if (!a.cid || !a.src || !a.blobId) continue
    const attr = `src="${escapeHtml(a.src)}"`
    if (!html.includes(attr)) continue
    html = html.split(attr).join(`src="cid:${a.cid}"`)
    parts.push(a)
  }
  return { html, parts }
}

/** The files a draft carries as parts: attachments, then the pictures its text shows. */
export function sentParts(draft: Draft): ComposeAttachment[] {
  return [...draft.attachments.filter((a) => a.mode === 'attach' && a.blobId && !a.cid), ...inlineParts(draft.html, draft.attachments).parts]
}

/** The share-link block appended to the message for files sent as links. */
export function linksBlock(links: ComposeAttachment[]): { html: string, text: string } {
  if (links.length === 0) return { html: '', text: '' }
  // Plain blocks rather than a table: readers treat table layouts as a
  // designed newsletter, and a short list of links needs no layout.
  const items = links.map((a) => `<div style="margin:4px 0"><a href="${escapeHtml(a.link ?? '')}">${escapeHtml(a.name)}</a> (${fileSize(a.size)})</div>`).join('')
  return {
    html: `<div style="margin-top:16px">${items}</div>`,
    text: '\n\n' + links.map((a) => `${a.name} (${fileSize(a.size)}): ${a.link}`).join('\n'),
  }
}

/**
 * The Email object for Email/set create. Attachments that went out as
 * links appear in the body, not as parts.
 */
export function toEmailCreate(draft: Draft, identity: Identity, mailboxId: string, extraKeywords: Record<string, boolean> = {}, sender: EmailAddress | null = null): Record<string, unknown> {
  const attached = draft.attachments.filter((a) => a.mode === 'attach' && a.blobId && !a.cid)
  const linked = draft.attachments.filter((a) => a.mode === 'link' && a.link && !a.cid)
  const block = linksBlock(linked)
  const inline = inlineParts(draft.html, draft.attachments)
  const email: Record<string, unknown> = {
    mailboxIds: { [mailboxId]: true },
    keywords: { $seen: true, ...extraKeywords },
    from: [{ name: identity.name || null, email: identity.email }],
    to: draft.to,
    subject: draft.subject,
    bodyValues: {
      text: { value: draft.text + block.text },
      html: { value: `<!doctype html><html><head><meta charset="utf-8"></head><body>${inline.html}${block.html}</body></html>` },
    },
    textBody: [{ partId: 'text', type: 'text/plain' }],
    htmlBody: [{ partId: 'html', type: 'text/html' }],
    attachments: [
      ...attached.map((a) => ({ blobId: a.blobId, type: a.type || 'application/octet-stream', name: a.name, disposition: 'attachment' })),
      ...inline.parts.map((a) => ({ blobId: a.blobId, type: a.type || 'image/png', name: a.name, disposition: 'inline', cid: a.cid })),
    ],
  }
  // Sent for someone else (a group mailbox): who did, when not the From address itself.
  if (sender && sender.email.toLowerCase() !== identity.email.toLowerCase()) email.sender = [sender]
  if (draft.cc.length) email.cc = draft.cc
  if (draft.bcc.length) email.bcc = draft.bcc
  if (identity.replyTo?.length) email.replyTo = identity.replyTo
  if (draft.inReplyTo?.length) email.inReplyTo = draft.inReplyTo
  if (draft.references?.length) email.references = draft.references
  return email
}

export type ReplyKind = 'reply' | 'replyAll' | 'forward'

/**
 * Prefill for reply, reply-all or forward. `quote` is the original's
 * body as safe HTML (composer.ts quoteBodyOf: its HTML part sanitised,
 * or its text as paragraphs); `self` excludes our own addresses;
 * `signature` is the answering address's, when it has one for answers.
 */
export function replyDraft(kind: ReplyKind, original: Email, quote: string, identity: Identity | null, self: string[], signature: Placed | null = null): Draft {
  const draft = emptyDraft(original.acct, identity)
  draft.kind = 'reply'
  const mine = new Set(self.map((s) => s.toLowerCase()))
  const notMine = (a: EmailAddress) => !mine.has(a.email.toLowerCase())
  const subject = baseSubject(original.subject)
  if (kind === 'forward') {
    draft.subject = `Fwd: ${subject}`
    const header = [
      '---------- Forwarded message ----------',
      `From: ${(original.from ?? []).map(formatAddress).join(', ')}`,
      `Date: ${longDate(original.receivedAt)}`,
      `Subject: ${original.subject ?? ''}`,
      `To: ${(original.to ?? []).map(formatAddress).join(', ')}`,
    ]
    draft.html = answerHtml(`<p>${header.map(escapeHtml).join('<br>')}</p>${quote}`, signature)
    // The pictures the text shows travel in the quoted body; the rest go
    // as files, just as the reader shows them.
    draft.attachments = attachedFiles(original)
      .filter((p) => p.blobId)
      .map((p, i) => ({ key: `fwd-${i}`, name: p.name ?? 'attachment', type: p.type, size: p.size, blobId: p.blobId!, acct: original.acct, mode: 'attach', state: 'ready' }))
  } else {
    draft.subject = `Re: ${subject}`
    const replyTo = original.replyTo?.length ? original.replyTo : (original.from ?? [])
    draft.to = replyTo.filter(notMine)
    // Answering one's own sent message goes to its recipients, as in
    // other mail apps; only a note to oneself is answered to oneself.
    if (draft.to.length === 0) draft.to = (original.to ?? []).filter(notMine)
    if (draft.to.length === 0) draft.to = [...(original.to ?? [])]
    if (kind === 'replyAll') {
      const seen = new Set(draft.to.map((a) => a.email.toLowerCase()))
      const add = (list: EmailAddress[] | null | undefined, into: EmailAddress[]) => {
        for (const a of list ?? []) {
          const key = a.email.toLowerCase()
          if (!seen.has(key) && notMine(a)) { seen.add(key); into.push(a) }
        }
      }
      add(original.to, draft.to)
      add(original.cc, draft.cc)
    }
    const who = displayName(original.from?.[0])
    draft.html = answerHtml(`<p>On ${escapeHtml(longDate(original.receivedAt))}, ${escapeHtml(who)} wrote:</p><blockquote type="cite">${quote}</blockquote>`, signature)
    draft.inReplyTo = original.messageId ?? null
    draft.references = [...(original.references ?? []), ...(original.messageId ?? [])]
  }
  return draft
}

/** Plain text as paragraphs: escaped, a blank line parts paragraphs, a single break stays one. */
export function textToParagraphs(text: string): string {
  return text.trim().split(/\n{2,}/).map((p) => `<p>${escapeHtml(p).replace(/\n/g, '<br>')}</p>`).join('')
}
