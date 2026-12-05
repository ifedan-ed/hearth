/**
 * Signatures in the browser: which one a message gets, keeping the list
 * current, and copying a mail server's own signatures into Hearth once.
 *
 * Hearth keeps one signature per sending address of each mailbox
 * (internal/mailapp signatures.go says why there and not on the mail
 * server). The page brings them (MailBoot.signatures); a change in
 * another tab arrives as "mail.signatures" and they are read again.
 */
import * as nc from './api'
import { escapeHtml } from './html'
import { connOf, state, type MailAccount } from './state'

export type MessageKind = 'new' | 'reply'

/** What a message gets: the signature's HTML and where it goes in a reply. */
export interface Placed { html: string, position: 'above' | 'below' }

/**
 * The signature of an address for a kind of message, or null: none
 * saved, removed (empty), or not used for that kind.
 */
export function pickSignature(list: nc.Signature[], acct: string, email: string | null | undefined, kind: MessageKind): Placed | null {
  if (!email) return null
  const s = list.find((x) => String(x.account) === connOf(acct) && x.email === email.toLowerCase())
  if (!s || !s.html.trim()) return null
  if (kind === 'new' ? !s.onNew : !s.onReply) return null
  return { html: s.html, position: s.position }
}

/**
 * The signature for a message from this address, from the person's list.
 * Signatures are kept per connection and address (mail_signatures), so a
 * group mailbox's address has each member's own signature, under the
 * mailbox it is reached through.
 */
export function signatureFor(acct: string, email: string | null | undefined, kind: MessageKind): Placed | null {
  return pickSignature(state.signatures, acct, email, kind)
}

/** The saved signature of an address, whatever its choices (the settings page). */
export function savedSignature(acct: string, email: string): nc.Signature | null {
  return state.signatures.find((x) => String(x.account) === connOf(acct) && x.email === email.toLowerCase()) ?? null
}

export async function reloadSignatures() {
  state.signatures = await nc.fetchSignatures()
}

/**
 * A server identity's own signature as HTML: its HTML one as it is (it
 * is sanitised wherever it is shown), else its text one with the lines
 * kept.
 */
export function serverSignatureHtml(identity: { htmlSignature?: string, textSignature?: string }): string {
  const html = identity.htmlSignature?.trim()
  if (html) return html
  const text = identity.textSignature?.trim()
  return text ? `<p>${escapeHtml(text).replace(/\n/g, '<br>')}</p>` : ''
}

/**
 * Copy the server's own signature of each address that has one and no
 * row in Hearth yet, once (the server ignores the copy when a row
 * exists, even an empty one: a signature the person removed). Quietly
 * does nothing on failure: the person can still set one in settings.
 */
export async function adoptServerSignatures(a: MailAccount) {
  const todo = a.identities.filter((i) => serverSignatureHtml(i) && !state.signatures.some((s) => String(s.account) === a.id && s.email === i.email.toLowerCase()))
  if (!todo.length) return
  try {
    let any = false
    for (const i of todo) any = (await nc.adoptSignature(Number(a.id), i.email, serverSignatureHtml(i))) || any
    if (any) await reloadSignatures()
  } catch {
    // Not copied now; the next start tries again.
  }
}
