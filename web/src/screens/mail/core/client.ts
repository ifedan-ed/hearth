/**
 * A small JMAP client for one mailbox, talking to Hearth only.
 *
 * A mailbox is an account within a connection: a connection is one
 * sign-in at a mail server (a mailbox Hearth lists), and its JMAP
 * session names the accounts that sign-in may use, the person's own and
 * each group mailbox they are a member of (core/groupboxes.ts). A client is
 * bound to one of them, so everything built on a client (lists, flags,
 * moves, search, drafts, sending, attachments) works the same in a group
 * mailbox as in the person's own, through the same connection.
 *
 * Every request goes to the account's addresses under
 * /api/v1/mail/accounts/{id}/ (the session Hearth hands out points there),
 * and Hearth passes it on to the mail server with the account's sign-in,
 * or answers it itself for IMAP accounts (internal/imapjmap). So the
 * browser holds no token or password, needs no CORS from any mail server,
 * and keeps the page's connect-src 'self'. Several method calls travel in
 * one HTTP request, chained with back-references, as in Tidings.
 *
 * There is no push stream here: new mail arrives on Hearth's one event
 * stream (mail/live.ts).
 */
import { csrfToken } from '../../../api/client'
import { GoneError, MethodError, NotConnectedError, TransportError } from './errors'
import type { Id, Invocation, Session } from './types'

export const USING = [
  'urn:ietf:params:jmap:core',
  'urn:ietf:params:jmap:mail',
  'urn:ietf:params:jmap:submission',
]

/** Used when the server has them; naming an unknown one fails the whole request. */
export const OPTIONAL = ['urn:ietf:params:jmap:vacationresponse', 'urn:ietf:params:jmap:sieve'] as const

/** Responses keyed by call id. */
export type Responses = Record<string, { name: string, args: Record<string, any> }>

/** What the mail server answers for an account the sign-in may not (or no longer) use. */
const GONE = new Set(['accountNotFound', 'forbidden'])

export class JmapClient {
  private blobUrls = new Map<string, Promise<string>>()
  /** The session state last seen in a response, so one change is reported once. */
  private seenState: string

  /**
   * `shared`: the account of the session this client is for when it is
   * not the person's own (a group mailbox). `refresh` reads the session
   * again and brings the mailbox list in line; it resolves to whether
   * this client's account is still listed. It is called when the mail
   * server says the session is no longer the one held (RFC 8620 3.4,
   * sessionState: an account came or went), and when it refuses a call
   * in the shared account.
   */
  constructor(public session: Session, private shared: Id | null = null, private refresh: (() => Promise<boolean>) | null = null) {
    this.seenState = session.state
  }

  get accountId(): Id {
    if (this.shared) return this.shared
    const id = this.session.primaryAccounts['urn:ietf:params:jmap:mail']
    if (!id) throw new TransportError('The mail server session has no mail account.')
    return id
  }

  /** Take a newly fetched session (the connection's clients share one). */
  adopt(session: Session) {
    this.session = session
    this.seenState = session.state
  }

  /** Whether the server offers a capability for the mail account. */
  supports(capability: string): boolean {
    return capability in (this.session.capabilities ?? {})
  }

  /**
   * Send method calls in one request. Method-level errors are thrown as
   * MethodError unless `tolerate` lists that call id.
   */
  async request(calls: Invocation[], tolerate: string[] = []): Promise<Responses> {
    const using = [...USING, ...OPTIONAL.filter((c) => this.supports(c))]
    const response = await this.fetch(this.session.apiUrl, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ using, methodCalls: calls }),
    })
    const json = await response.json() as { methodResponses: [string, Record<string, any>, string][], sessionState?: string }
    // The answer names the session's state: when it is not the one last
    // seen, the accounts this sign-in may use may have changed.
    if (json.sessionState && json.sessionState !== this.seenState) {
      this.seenState = json.sessionState
      void this.refresh?.()
    }
    const out: Responses = {}
    for (const [name, args, id] of json.methodResponses) {
      if (name === 'error' && this.shared && this.refresh && GONE.has(String(args.type))) {
        // Gone only when the session no longer lists the group mailbox
        // (its row goes, with a notice); a refusal while it is still
        // listed is a refusal of this call and is shown as one.
        if (!(await this.refresh())) throw new GoneError()
      }
      if (name === 'error' && !tolerate.includes(id)) {
        throw new MethodError(String(args.type), args.description as string | undefined)
      }
      // A call id can appear more than once when a method implicitly
      // triggers another (EmailSubmission/set -> Email/set).
      out[out[id] ? `${id}:${name}` : id] = { name, args }
    }
    return out
  }

  /** Upload bytes as a blob; returns the blob id. */
  async upload(data: Blob, type: string): Promise<{ blobId: Id, size: number, type: string }> {
    const target = this.session.uploadUrl.replace('{accountId}', encodeURIComponent(this.accountId))
    const response = await this.fetch(target, {
      method: 'POST',
      headers: { 'Content-Type': type || 'application/octet-stream' },
      body: data,
    })
    return await response.json()
  }

  /** Where a blob downloads from (a link the browser follows with its cookie). */
  downloadUrl(blobId: Id, name: string, type: string, inline = false): string {
    const url = this.session.downloadUrl
      .replace('{accountId}', encodeURIComponent(this.accountId))
      .replace('{blobId}', encodeURIComponent(blobId))
      .replace('{name}', encodeURIComponent(name || 'download'))
      .replace('{type}', encodeURIComponent(type || 'application/octet-stream'))
    return inline ? url + '&inline=true' : url
  }

  /** A small blob as text (a Sieve script, an invitation). Not cached. */
  async blobText(blobId: Id, type = 'text/plain'): Promise<string> {
    const response = await this.fetch(this.downloadUrl(blobId, 'blob.txt', type), { method: 'GET' })
    return response.text()
  }

  /**
   * A blob as an object URL, for pictures inside a message (the reading
   * frame cannot load Hearth's API itself without a cookie it may not
   * send). Cached per blob for the life of the page.
   */
  blobObjectUrl(blobId: Id, name: string, type: string): Promise<string> {
    let cached = this.blobUrls.get(blobId)
    if (!cached) {
      cached = (async () => {
        const response = await this.fetch(this.downloadUrl(blobId, name, type, true), { method: 'GET' })
        return URL.createObjectURL(await response.blob())
      })()
      cached.catch(() => this.blobUrls.delete(blobId))
      this.blobUrls.set(blobId, cached)
    }
    return cached
  }

  /** fetch() to Hearth with the session's CSRF token; errors as JMAP errors. */
  async fetch(input: string, init: RequestInit): Promise<Response> {
    const headers = new Headers(init.headers)
    if (init.method && init.method !== 'GET') headers.set('X-CSRF-Token', csrfToken())
    let response: Response
    try {
      response = await fetch(input, { ...init, headers, credentials: 'same-origin' })
    } catch (e) {
      if ((e as Error)?.name === 'AbortError') throw e
      throw new TransportError('Hearth is not reachable.')
    }
    if (response.ok) return response
    const body = await response.json().catch(() => ({})) as { code?: string, message?: string }
    // Hearth answers 409 not_connected when the mail server refused the
    // stored sign-in: only signing in again fixes that.
    if (body.code === 'not_connected') throw new NotConnectedError(body.message || 'Sign in to this mailbox again.')
    if (response.status === 401 && body.code === 'unauthorized') {
      location.assign('/')
    }
    throw new TransportError(body.message || `The mail server answered HTTP ${response.status}.`, body.code)
  }
}
