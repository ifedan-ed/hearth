/**
 * The subset of JMAP (RFC 8620 core, RFC 8621 mail) the app uses.
 * Property names follow the RFCs exactly so objects can go on the wire as is.
 */

export type Id = string

export interface EmailAddress {
  name: string | null
  email: string
}

export interface Mailbox {
  id: Id
  name: string
  parentId: Id | null
  role: string | null
  sortOrder: number
  totalEmails: number
  unreadEmails: number
  totalThreads: number
  unreadThreads: number
}

export interface EmailBodyPart {
  partId: string | null
  blobId: Id | null
  size: number
  name: string | null
  type: string
  charset?: string | null
  disposition: string | null
  cid: string | null
}

export interface EmailBodyValue {
  value: string
  isEncodingProblem?: boolean
  isTruncated?: boolean
}

/** An email as the list needs it; reading adds the body properties. */
export interface Email {
  /**
   * Not a JMAP property: the app's account this email belongs to, set when
   * it enters the cache. Email ids are only unique within one account.
   */
  acct: string
  id: Id
  blobId?: Id
  threadId: Id
  mailboxIds: Record<Id, boolean>
  keywords: Record<string, boolean>
  from: EmailAddress[] | null
  /** Who sent it when that is not the author: the member who wrote for a group mailbox. */
  sender?: EmailAddress[] | null
  to: EmailAddress[] | null
  cc?: EmailAddress[] | null
  bcc?: EmailAddress[] | null
  replyTo?: EmailAddress[] | null
  subject: string | null
  receivedAt: string
  sentAt?: string | null
  preview: string
  hasAttachment: boolean
  size: number
  messageId?: string[] | null
  inReplyTo?: string[] | null
  references?: string[] | null
  htmlBody?: EmailBodyPart[]
  textBody?: EmailBodyPart[]
  attachments?: EmailBodyPart[]
  bodyValues?: Record<string, EmailBodyValue>
  /** RFC 2369 unsubscribe links, and RFC 8058 one-click support. */
  'header:List-Unsubscribe:asURLs'?: string[] | null
  'header:List-Unsubscribe-Post:asText'?: string | null
}

export interface Identity {
  id: Id
  name: string
  email: string
  replyTo: EmailAddress[] | null
  textSignature?: string
  htmlSignature?: string
}

export interface Session {
  capabilities: Record<string, Record<string, unknown>>
  accounts: Record<Id, { name: string, isPersonal: boolean, isReadOnly: boolean, accountCapabilities?: Record<string, unknown> }>
  primaryAccounts: Record<string, Id>
  username: string
  apiUrl: string
  downloadUrl: string
  uploadUrl: string
  eventSourceUrl: string
  state: string
}

/** [method name, arguments, call id] */
export type Invocation = [string, Record<string, unknown>, string]

export interface FilterCondition {
  inMailbox?: Id
  inMailboxOtherThan?: Id[]
  text?: string
  from?: string
  hasKeyword?: string
  notKeyword?: string
}

export const LIST_PROPERTIES = [
  'id', 'threadId', 'mailboxIds', 'keywords', 'from', 'to', 'subject',
  'receivedAt', 'preview', 'hasAttachment', 'size',
] as const

export const READ_PROPERTIES = [
  ...LIST_PROPERTIES, 'blobId', 'sender', 'cc', 'bcc', 'replyTo', 'sentAt', 'messageId', 'inReplyTo',
  'references', 'htmlBody', 'textBody', 'attachments', 'bodyValues',
  'header:List-Unsubscribe:asURLs', 'header:List-Unsubscribe-Post:asText',
] as const
