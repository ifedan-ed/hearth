/**
 * The page's mail state, shared by every module and component.
 *
 * Several accounts live side by side. JMAP ids are only unique within one
 * account, so everything cached is keyed by a reference that names the
 * account too: `<account>:<email id>` for emails, `<account>:<thread id>`
 * for threads. Emails are kept once in a cache and lists hold references
 * only, so a flag change shows everywhere at once.
 *
 * Per-account objects that must not be observed (the JMAP client) are
 * kept in `runtimes`, outside the store (reactive.ts).
 */
import type { Email, Identity, Mailbox } from './types'
import type { JmapClient } from './client'
import type { AuthKind } from './api'
import { GoneError, NotConnectedError } from './errors'
import { observable, ObservableMap } from './reactive'
import * as nc from './api'

/**
 * One connected (or formerly connected) mailbox: one of the person's own
 * (a connection: Hearth's account id), or a group mailbox they are a
 * member of, which is another account of one of their connections'
 * sessions (core/groupboxes.ts) and has the id "<connection>.<JMAP account>".
 */
export interface MailAccount {
  id: string
  /** Set for a group mailbox: the connection it is reached through and its JMAP account id there. */
  group: { conn: string, accountId: string } | null
  kind: 'jmap' | 'imap'
  server: string
  auth: AuthKind
  provider?: string
  username: string
  connected: boolean
  /** Why it is not working; empty when it is. */
  error: string
  /** The sign-in is gone; the user has to sign in again. */
  needsSignIn: boolean
  /** The mailbox's colour (core/colours.ts): its dot, its rows' bar, its chip. */
  colour: string
  /** The person's own Hearth Mail address: listed first, the default sender. */
  native: boolean
  /** Assigned to the person and connected by Hearth: hidden, never removed, by them. */
  owned: boolean
  mailboxes: Mailbox[]
  identities: Identity[]
  /** Unread mail in its inbox, as Hearth's watcher last counted it. */
  unread: number
}

export type View =
  | { kind: 'mailbox', account: string, mailboxId: string }
  /**
   * One role (inbox, starred, sent, drafts, archive, junk, trash) across
   * every mailbox, or in one (`account`) for Starred, which is a search
   * rather than a folder.
   */
  | { kind: 'unified', role: string, account?: string }
  /** A search; with `similar`, mail like that message (its reference) instead of a typed query. */
  | { kind: 'search', query: string, scope: string | 'all', similar?: string, label?: string }

export interface SearchInfo {
  /** References found by meaning only (for the small marker on rows). */
  meaning: Set<string>
  /** Set when search by meaning failed; shown above the results. */
  meaningError: string | null
  meaningUsed: boolean
}

export const state = observable({
  booted: false,
  configured: false,
  /** Group mailboxes are shown (MAIL_GROUP_MAILBOXES). */
  groupMailboxes: false,
  /** IMAP accounts, and Google's and Microsoft's sign-in, can be added. */
  imapAvailable: false,
  /** Servers without TLS may be added (a test setup on one machine). */
  plainAllowed: false,
  googleAvailable: false,
  microsoftAvailable: false,
  /** A sign-in error passed back to the page. */
  error: '',
  accounts: [] as MailAccount[],
  /**
   * Mailboxes the person hid: connected, in none of the lists, and not
   * loaded here. Mail settings lists them, to show again.
   */
  hidden: [] as nc.AccountInfo[],
  view: null as View | null,
  /** One email reference per conversation row of the page on screen. */
  list: [] as string[],
  /** The page of the list on screen, the first being 1 (store.ts, goPage). */
  page: 1,
  /** All the list has; null while a search has not come to its end. */
  total: null as number | null,
  /** A search with another page after this one, while total is null. */
  more: false,
  listLoading: false,
  listError: '',
  /** The open conversation, as a thread reference. */
  selectedThread: null as string | null,
  threadLoading: false,
  search: { meaning: new Set<string>(), meaningError: null, meaningUsed: false } as SearchInfo,
  /** Rows that arrived while the page was open, highlighted for a moment. */
  fresh: new Set<string>(),
  semanticEnabled: false,
  semanticAvailable: false,
  linkThresholdBytes: 10 * 1024 * 1024,
  contactsAvailable: true,
  /** Every sending address's signature (core/signatures.ts). */
  signatures: [] as nc.Signature[],
  /** The font and size new mail is written in (core/formats.ts keys). */
  composeFont: 'sans',
  composeSize: 11,
})

/** Email cache by reference. Entries are replaced, never mutated. */
export const emails = new ObservableMap<string, Email>()
/** Thread reference -> email references, oldest first. */
export const threads = new ObservableMap<string, string[]>()

export interface Runtime {
  client: JmapClient
  /** Email state the cache is at, for Email/changes. */
  emailState: string | null
}
export const runtimes = new Map<string, Runtime>()

export const refOf = (e: { acct: string, id: string }) => `${e.acct}:${e.id}`
export const threadRefOf = (e: { acct: string, threadId: string }) => `${e.acct}:${e.threadId}`
/** The account and the bare JMAP id of a reference. */
export function splitRef(ref: string): { acct: string, id: string } {
  const i = ref.indexOf(':')
  return { acct: ref.slice(0, i), id: ref.slice(i + 1) }
}

export function account(id: string): MailAccount | undefined {
  return state.accounts.find((a) => a.id === id)
}

export function connectedAccounts(): MailAccount[] {
  return state.accounts.filter((a) => a.connected)
}

/**
 * The person's own connected mailboxes: what All mailboxes combines,
 * search by meaning covers and new mail is sent from by default. Group
 * mailboxes are opened one at a time and are in none of those.
 */
export function ownAccounts(): MailAccount[] {
  return state.accounts.filter((a) => a.connected && !a.group)
}

/** The person's own mailboxes as listed, connected or not (All mailboxes is offered for two or more). */
export function ownMailboxes(): MailAccount[] {
  return state.accounts.filter((a) => !a.group)
}

/** Whether the mailbox is a group mailbox. */
export const isGroup = (acct: string) => !!account(acct)?.group

/**
 * The connection a mailbox is reached through, as Hearth's API names it
 * (/mail/accounts/<connection>/...): a group mailbox's is its member's
 * own mailbox, any other is itself.
 */
export const connOf = (acct: string) => account(acct)?.group?.conn ?? acct.split('.')[0]

/** For Hearth's API: the group mailbox's JMAP account id, or nothing for the person's own mailbox. */
export const sharedOf = (acct: string): string | undefined => account(acct)?.group?.accountId

/** The JMAP client of an account; throws if it is not connected. */
export function client(acct: string): JmapClient {
  const rt = runtimes.get(acct)
  if (!rt) throw new NotConnectedError('This account is not connected.')
  return rt.client
}

export function newAccount(info: nc.AccountInfo): MailAccount {
  const id = String(info.id)
  return {
    id, group: null, kind: info.kind, server: info.server, auth: info.auth, provider: info.provider, username: info.username,
    connected: false, error: info.error, needsSignIn: !!info.needsSignIn,
    colour: info.colour, native: info.native, owned: !!info.owned, mailboxes: [], identities: [], unread: 0,
  }
}

const storageKey = (acct: string, suffix: string) => `hearth-mail:${account(acct)?.username ?? acct}:${suffix}`

/** Small per-browser conveniences; storage may be unavailable. */
export function remember(acct: string, key: string, value: string) {
  try { localStorage.setItem(storageKey(acct, key), value) } catch { /* private mode */ }
}
export function recall(acct: string, key: string): string | null {
  try { return localStorage.getItem(storageKey(acct, key)) } catch { return null }
}

export function errorText(e: unknown): string {
  return e instanceof Error ? e.message : nc.messageOf(e)
}

let toast: ((message: string) => void) | null = null
export function onError(fn: (message: string) => void) { toast = fn }

/**
 * A lost sign-in marks that account (it shows "sign in again"; the other
 * accounts keep working); other errors are shown as a toast.
 */
export function handleError(e: unknown, acct: string | null = null, quiet = false) {
  // A group mailbox that went: its row goes with its own notice (core/groupboxes.ts).
  if (e instanceof GoneError) return
  if (e instanceof NotConnectedError || nc.codeOf(e) === 'not_connected') {
    // The sign-in is the connection's: a group mailbox's is its member's own mailbox.
    const a = acct ? account(connOf(acct)) : undefined
    if (a) {
      // Its group mailboxes stop with it; they work again when it signs in again.
      for (const g of state.accounts.filter((x) => x.group?.conn === a.id)) {
        runtimes.delete(g.id)
        g.connected = false
      }
      runtimes.delete(a.id)
      a.connected = false
      a.needsSignIn = true
      a.error = errorText(e)
    }
    if (!quiet) toast?.(a ? `${a.username}: ${errorText(e)}` : errorText(e))
    return
  }
  if (!quiet) toast?.(errorText(e))
}
