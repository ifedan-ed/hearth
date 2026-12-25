/**
 * Hearth's mail API (internal/httpapi/mail.go): what only Hearth can do.
 * Mail itself goes through the JMAP client (client.ts) to the same
 * server; this is the account list, sign-ins, timed work, invitations,
 * contacts, files and search by meaning.
 */
import type { EventHint } from './eventHints'
import { api, ApiError } from '../../../api/client'
import type { Session } from './types'

/** The message an error should show. */
export function messageOf(error: unknown): string {
  if (error instanceof ApiError) return error.message
  if (error instanceof Error) return error.message
  return 'Something went wrong.'
}

export function codeOf(error: unknown): string | undefined {
  return error instanceof ApiError ? error.code : undefined
}

export type AuthKind = 'oauth' | 'password' | 'token'

/** One mailbox as Hearth lists it (mailapp.MailAccount). */
export interface AccountInfo {
  id: number
  kind: 'jmap' | 'imap'
  auth: AuthKind
  server: string
  username: string
  provider?: string
  error: string
  needsSignIn: boolean
  /** One of core/colours.ts COLOURS. */
  colour: string
  /** The person's own Hearth Mail address (only an admin removes it). */
  native: boolean
  /**
   * A mailbox of the organisation's mail server assigned to the person,
   * connected by Hearth itself: hidden, never removed, by them.
   */
  owned?: boolean
  /** Taken out of the lists by the person; it stays connected. */
  hidden?: boolean
}

export interface IMAPSettings {
  host: string, port: number, security: 'tls' | 'starttls' | 'none', username: string
  smtpHost: string, smtpPort: number, smtpSecurity: 'tls' | 'starttls' | 'none', smtpUsername?: string
  sieveHost?: string, sievePort?: number
  name: string, email: string, filesSent?: boolean
}

/** JMAP responses (arguments by call id) of an inbox made with the page. */
export interface FirstScreen {
  inboxId: string
  m: Record<string, any>
  i: Record<string, any>
  q: Record<string, any>
  t: Record<string, any>
  e: Record<string, any>
}

/** What the mail screen starts from (mailapp.MailBoot). */
export interface MailBoot {
  accounts: AccountInfo[]
  sessions: Record<string, Session>
  firstScreens: Record<string, FirstScreen>
  view: string
  semantic: boolean
  semanticAvailable: boolean
  linkThreshold: number
  imap: boolean
  google: boolean
  microsoft: boolean
  /** Servers without TLS may be added (test setups only). */
  plain: boolean
  /** Group mailboxes are shown (MAIL_GROUP_MAILBOXES). */
  groupMailboxes?: boolean
  signatures: Signature[]
  composeFont: string
  composeSize: number
}

/** One sending address's signature (mailapp.Signature); html empty: removed. */
export interface Signature {
  account: number
  email: string
  html: string
  onNew: boolean
  onReply: boolean
  position: 'above' | 'below'
}

export const fetchSignatures = async () => (await api<{ signatures: Signature[] }>('GET', '/mail/signatures')).signatures
export const saveSignature = async (s: Omit<Signature, 'updated'>) => (await api<{ signature: Signature }>('PUT', '/mail/signatures', s)).signature
export const adoptSignature = async (account: number, email: string, html: string) =>
  (await api<{ adopted: boolean }>('POST', '/mail/signatures/adopt', { account, email, html })).adopted
/** Store a picture for a signature; its address to show and send it by. */
export const addSignaturePicture = async (picture: Blob) => (await api<{ id: string, url: string }>('POST', '/mail/signature-pictures', undefined, { raw: picture, type: picture.type })).url
export const setComposeFont = (font: string, size: number) => api('PUT', '/mail/compose-font', { font, size })

export const fetchBoot = () => api<MailBoot>('GET', '/mail/boot')
export const fetchAccounts = async () => (await api<{ accounts: AccountInfo[] }>('GET', '/mail/accounts')).accounts
export const fetchSession = (id: string) => api<Session>('GET', `/mail/accounts/${id}/session`)

export interface Probe { kind: '' | 'jmap' | 'imap', server: string, loginHint: string, provider?: string, imap?: IMAPSettings }

export const probeServer = (address: string) => api<Probe>('GET', `/mail/probe?address=${encodeURIComponent(address)}`)

export async function addAccount(body: { address: string, auth: 'password' | 'token', username: string, secret: string }): Promise<AccountInfo> {
  return (await api<{ account: AccountInfo }>('POST', '/mail/accounts', body)).account
}

export async function addIMAP(imap: IMAPSettings, password: string): Promise<AccountInfo> {
  return (await api<{ account: AccountInfo }>('POST', '/mail/accounts/imap', { imap, password })).account
}

export const removeAccount = (id: string) => api('DELETE', `/mail/accounts/${id}`)
/** Take a mailbox out of the person's lists, or put it back. */
export const setHidden = (id: string | number, hidden: boolean) => api('PATCH', `/mail/accounts/${id}`, { hidden })
/** The person's own order of their mailboxes: every id, once. */
export const orderAccounts = (ids: number[]) => api('PUT', '/mail/accounts/order', { ids })
export const setAccountColour = async (id: string, colour: string) => (await api<{ account: AccountInfo }>('PATCH', `/mail/accounts/${id}`, { colour })).account

/** Where Google's or Microsoft's sign-in for their mail starts (a navigation, not a fetch). */
export function connectUrl(options: { address?: string, provider: string, fresh?: boolean }): string {
  const q = new URLSearchParams()
  if (options.address) q.set('address', options.address)
  q.set('provider', options.provider)
  if (options.fresh) q.set('fresh', 'true')
  return `/api/v1/mail/oauth/start?${q}`
}

/** Remember the open view so the next page load brings its inbox. Best effort. */
export function rememberView(view: string): void {
  void api('PUT', '/mail/prefs/view', { view }).catch(() => undefined)
}

/** A suggested recipient: a member, a group, a contact, or an Other contact (someone written to before). */
export interface ContactHit { name: string, email: string, kind: 'person' | 'group' | 'contact' | 'other' }

export async function searchContacts(q: string): Promise<ContactHit[]> {
  return (await api<{ contacts: ContactHit[] }>('GET', `/mail/contacts?q=${encodeURIComponent(q)}&limit=8`)).contacts
}

export async function lookupContacts(emails: string[]): Promise<Record<string, boolean>> {
  if (emails.length === 0) return {}
  return (await api<{ known: Record<string, boolean> }>('GET', `/mail/contacts/known?emails=${encodeURIComponent(emails.join(','))}`)).known
}

/** Add or fill in a contact with details the person confirmed. */
export async function upsertContact(body: { name: string, email: string, phone?: string, org?: string, title?: string, address?: string, url?: string }): Promise<'created' | 'updated'> {
  return (await api<{ result: 'created' | 'updated' }>('PUT', '/mail/contacts', body)).result
}

export interface UploadedBlob { blobId: string, name: string, type: string, size: number }

/**
 * A Hearth file copied on the server into a blob of the account; with
 * `shared`, of that group mailbox of the account's sign-in (its JMAP
 * account id; state.ts connOf and sharedOf give both).
 */
export const attachFromFiles = (account: string, path: string, shared?: string) => api<UploadedBlob>('POST', `/mail/accounts/${account}/attach-file`, { path, shared })

export interface ShareLink { url: string, name: string, size: number }

export const createShareLink = (path: string) => api<ShareLink>('POST', '/mail/share-link', { path })

export async function uploadTarget(name: string): Promise<string> {
  return (await api<{ path: string }>('POST', '/mail/upload-target', { name })).path
}

export async function saveToFiles(account: string, blobId: string, name: string, folder: string, shared?: string): Promise<string> {
  return (await api<{ path: string }>('POST', `/mail/accounts/${account}/save-to-files`, { blobId, name, folder, shared })).path
}

/** Every attachment of a message copied into a folder of Files on the server; their paths come back in the message's order. */
export async function saveAll(account: string, emailId: string, folder: string, shared?: string): Promise<string[]> {
  return (await api<{ paths: string[] }>('POST', `/mail/accounts/${account}/save-all`, { emailId, folder, shared })).paths
}

/** A rule that saves a sender's attachments into a folder as their mail arrives; `folder` is empty when it can no longer be reached. */
export interface SaveRule { id: number, account: number, sender: string, folder: string }

export const saveRules = async () => (await api<{ rules: SaveRule[] }>('GET', '/mail/save-rules')).rules
export const putSaveRule = async (account: number, sender: string, folder: string) =>
  (await api<{ rule: SaveRule }>('PUT', '/mail/save-rules', { account, sender, folder })).rule
export const deleteSaveRule = (id: number) => api<void>('DELETE', `/mail/save-rules/${id}`)

/** A Hearth file a message links to that some recipients on Hearth cannot open. */
export interface LinkedFile { id: number, name: string, isDir: boolean, people: { email: string, name: string }[] }

export const linkAccess = async (ids: number[], recipients: string[]) =>
  (await api<{ files: LinkedFile[] }>('POST', '/mail/link-access', { ids, recipients })).files
export const linkShare = async (id: number, recipients: string[], role: 'view' | 'edit') =>
  (await api<{ shared: number }>('POST', '/mail/link-share', { id, recipients, role })).shared

export interface AccountIndexStatus {
  account: number
  state: 'idle' | 'backfilling' | 'syncing' | 'error'
  indexed: number
  total: number | null
  lastSyncAt: string | null
  error: string | null
}

export interface SemanticStatus {
  available: boolean
  enabled: boolean
  status?: { accounts: AccountIndexStatus[], model: { name: string, ok: boolean }, qdrant: { ok: boolean }, error: string | null }
  error?: string
}

/** Which invitations arriving by mail go into Calendar unanswered: from people the person knows, all, or none. */
export type Invitations = 'known' | 'always' | 'never'
export const invitations = async () => (await api<{ invitations: Invitations }>('GET', '/mail/prefs/invitations')).invitations
export const setInvitations = (invitations: Invitations) => api<{ invitations: Invitations }>('PUT', '/mail/prefs/invitations', { invitations })

export const semanticStatus = () => api<SemanticStatus>('GET', '/mail/semantic')
export const setSemantic = (enabled: boolean) => api<SemanticStatus>('PUT', '/mail/semantic', { enabled })

export interface SemanticHit { account: string, emailId: string, score: number }

const hits = (r: { results: { account: number, emailId: string, score: number }[] }): SemanticHit[] =>
  r.results.map((h) => ({ account: String(h.account), emailId: h.emailId, score: h.score }))

export async function semanticSearch(q: string, accounts: string[]): Promise<SemanticHit[]> {
  return hits(await api('GET', `/mail/semantic/search?q=${encodeURIComponent(q)}&accounts=${accounts.join(',')}&limit=40`))
}

/** Mail like one message, by its own vectors, in the given accounts. */
export async function semanticSimilar(account: string, emailId: string, accounts: string[]): Promise<SemanticHit[]> {
  return hits(await api('GET', `/mail/semantic/similar?account=${account}&emailId=${encodeURIComponent(emailId)}&accounts=${accounts.join(',')}&limit=30`))
}

// ---------------------------------------------------------------------------
// Invitations (internal/mailapp/invite.go)

export interface CalendarInfo { id: number, name: string, color: string }
export interface Attendee { name: string, email: string, status: string, role: string, isMe: boolean }

/** An invitation as the server describes it against Hearth Calendar. */
export interface Invitation {
  method: 'REQUEST' | 'CANCEL' | 'REPLY' | 'PUBLISH' | string
  uid: string
  sequence: number
  title: string
  location: string
  description: string
  url?: string
  /** ISO in UTC for timed events, YYYY-MM-DD for all-day ones. */
  start?: string
  end?: string
  allDay: boolean
  timezone?: string
  rrule?: string
  recurrenceId?: string
  occurrences: number
  status: string
  organizer?: { name: string, email: string }
  attendees: Attendee[]
  myStatus?: string
  iAmOrganizer: boolean
  calendar?: { calendarId: number, uri: string, myStatus?: string, cancelled: boolean }
  outdated: boolean
  conflicts: { title: string, start: string, allDay: boolean }[]
  calendars: CalendarInfo[]
  defaultCalendar: number
}

/** Where an "Add to calendar" suggestion is saved already. */
export interface HintPlace { kind: 'event' | 'task', calendarId: number, uri: string, day: string, title: string }

/**
 * The suggestions checked against the person's calendars and tasks
 * (found[i] for hints[i], null when not saved), and the meeting link the
 * server finds in the message (the invitations' finder).
 */
export async function checkHints(hints: EventHint[], text: string): Promise<{ found: (HintPlace | null)[], meeting: string }> {
  const r = await api<{ found: (HintPlace | null)[] | null, meeting?: string }>('POST', '/mail/event-hints', {
    hints: hints.map((h) => ({ uid: h.uid || undefined, title: h.title.slice(0, 500), start: h.start.slice(0, 16), timeZone: h.timezone, allDay: h.allDay || undefined, kind: h.kind })),
    text: text.slice(0, 262144),
  })
  return { found: r.found ?? [], meeting: r.meeting ?? '' }
}

export const inspectInvitation = (account: string, blobId: string) => api<Invitation>('POST', `/mail/accounts/${account}/invitation`, { blobId })
export const respondInvitation = (account: string, blobId: string, answer: 'ACCEPTED' | 'TENTATIVE' | 'DECLINED', calendar: number) =>
  api<{ to: string, calendarId: number }>('POST', `/mail/accounts/${account}/invitation/respond`, { blobId, answer, calendar })
export async function cancelInvitation(account: string, blobId: string): Promise<string> {
  return (await api<{ result: string }>('POST', `/mail/accounts/${account}/invitation/cancel`, { blobId })).result
}
export async function applyInvitationReply(account: string, blobId: string): Promise<string> {
  return (await api<{ result: string }>('POST', `/mail/accounts/${account}/invitation/reply`, { blobId })).result
}

// ---------------------------------------------------------------------------
// Timed work on Hearth's scheduler (internal/mailapp/jobs.go)

export interface Timed { kind: 'snooze' | 'remind' | 'send', key: string, at: string, emailIds: string[] }

export async function timedWork(account: string): Promise<Timed[]> {
  return (await api<{ timed: Timed[] }>('GET', `/mail/accounts/${account}/timed`)).timed
}

export async function addSnooze(account: string, emailIds: string[], snoozedId: string, until: Date, subject: string): Promise<string> {
  return (await api<{ key: string }>('POST', `/mail/accounts/${account}/snooze`, { emailIds, snoozedId, until: until.toISOString(), subject })).key
}

export async function addReminder(account: string, sent: { emailId: string, messageId?: string }, at: Date, subject: string): Promise<string> {
  return (await api<{ key: string }>('POST', `/mail/accounts/${account}/remind`, { emailId: sent.emailId, messageId: sent.messageId, at: at.toISOString(), subject })).key
}

export async function addSendLater(account: string, emailId: string, identityId: string, at: Date, remindAt: Date | null, subject: string): Promise<string> {
  return (await api<{ key: string }>('POST', `/mail/accounts/${account}/send-later`, {
    emailId, identityId, at: at.toISOString(), ...(remindAt ? { remindAt: remindAt.toISOString() } : {}), subject,
  })).key
}

export async function cancelTimed(account: string, kind: Timed['kind'], key: string): Promise<boolean> {
  return (await api<{ done: boolean }>('DELETE', `/mail/accounts/${account}/timed/${kind}/${encodeURIComponent(key)}`)).done
}

export async function runTimed(account: string, kind: Timed['kind'], key: string): Promise<boolean> {
  return (await api<{ done: boolean }>('POST', `/mail/accounts/${account}/timed/${kind}/${encodeURIComponent(key)}/run`)).done
}

/** RFC 8058 one-click unsubscribe, sent by Hearth. */
export const unsubscribe = (url: string) => api('POST', '/mail/unsubscribe', { url })
