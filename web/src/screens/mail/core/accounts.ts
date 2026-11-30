/**
 * Starting the mail screen and keeping every account up to date.
 *
 * Each connected account gets its own JMAP client (to Hearth, which
 * passes the requests on). New mail is not watched for here: Hearth's
 * server follows every mailbox (JMAP push or IMAP IDLE) and tells the tab
 * on its one event stream; an event "mail" for an account makes this
 * module fetch that account's changes (refreshAccount). One account
 * failing (signed out, server down) never stops the others.
 */
import { on } from '../../../lib/events'
import { JmapClient } from './client'
import type { Identity, Mailbox, Session } from './types'
import * as nc from './api'
import {
  account, connectedAccounts, handleError, newAccount, runtimes, state, type MailAccount, type View,
} from './state'
import { withLocalRoles } from './mailboxes'
import { dropAccountRows, openEmail, openHome, openMailbox, refreshAccount, roleMailbox, showPreloaded, useFirstScreen } from './store'
import { composeFromMailto } from './composer'
import { startIndexStatus } from './indexStatus'
import { adoptServerSignatures, reloadSignatures } from './signatures'

/** Several state changes arrive together for one new mail; one refresh. */
const DEBOUNCE_MS = 150
const timers = new Map<string, ReturnType<typeof setTimeout>>()
let started = false
let stopLive: (() => void) | null = null

/**
 * Start from what the page (or GET /mail/boot) brought: accounts, their
 * sessions and the inboxes of the view that was open last, so the list
 * draws without a request. `params` are the address's query: a mailto:
 * handed over by the browser, a result to open, a sign-in coming back.
 */
export async function boot(initial: nc.MailBoot, params: URLSearchParams): Promise<void> {
  state.semanticAvailable = initial.semanticAvailable
  state.semanticEnabled = initial.semantic
  state.linkThresholdBytes = initial.linkThreshold
  state.imapAvailable = initial.imap
  state.plainAllowed = initial.plain
  state.googleAvailable = initial.google
  state.microsoftAvailable = initial.microsoft
  state.accounts = initial.accounts.map(newAccount)
  state.signatures = initial.signatures ?? []
  state.composeFont = initial.composeFont
  state.composeSize = initial.composeSize
  state.error = params.get('connectError') ?? ''
  const mailto = params.get('mailto')
  const openRef = params.get('open')
  const composeTo = params.get('to')

  for (const a of state.accounts) {
    const session = initial.sessions[a.id]
    if (session && !a.needsSignIn) startClient(a, session)
  }
  const live = connectedAccounts()
  const firstScreens = initial.firstScreens ?? {}
  for (const a of live) {
    const first = firstScreens[a.id]
    if (first) {
      a.mailboxes = withLocalRoles(first.m.list as Mailbox[])
      a.identities = (first.i?.list ?? []) as Identity[]
      a.unread = roleMailbox(a.id, 'inbox')?.unreadEmails ?? 0
      useFirstScreen(a.id, first)
    }
  }

  // Draw at once when the page brought what the opening view needs.
  const wanted = pickView(initial.view)
  const preloaded = !!wanted && (wanted.kind === 'unified' && wanted.role === 'inbox'
    ? live.every((a) => firstScreens[a.id])
    : wanted.kind === 'mailbox' && !!firstScreens[wanted.account])
  if (wanted && preloaded) showPreloaded(wanted)
  state.booted = preloaded || live.length === 0

  // Folders and identities of every account not preloaded; then the
  // opening view if it was not.
  await Promise.all(live.filter((a) => !firstScreens[a.id]).map((a) => loadAccount(a)))
  if (!preloaded) await openHome(initial.view === 'all' ? null : initial.view || null)
  state.booted = true
  follow()
  startIndexStatus()
  // Each address's own signature on its server comes into Hearth once.
  for (const a of connectedAccounts()) void adoptServerSignatures(a)
  if (mailto && connectedAccounts().length) composeFromMailto(mailto)
  else if (composeTo && connectedAccounts().length) composeFromMailto(`mailto:${composeTo}`)
  if (openRef && account(openRef.split(':')[0])?.connected) void openEmail(openRef)
}

function pickView(view: string): View | null {
  const live = connectedAccounts()
  if (live.length === 0) return null
  if (view === 'all' && live.length > 1) return { kind: 'unified', role: 'inbox' }
  const a = live.find((x) => x.id === view) ?? (live.length > 1 ? null : live[0])
  if (!a) return { kind: 'unified', role: 'inbox' }
  const inbox = roleMailbox(a.id, 'inbox')
  return inbox ? { kind: 'mailbox', account: a.id, mailboxId: inbox.id } : null
}

function startClient(a: MailAccount, session: Session) {
  runtimes.set(a.id, { client: new JmapClient(session), emailState: null })
  a.connected = true
  a.needsSignIn = false
  a.error = ''
  a.username = session.username || a.username
}

/** Folders and sending identities, in one request. */
async function loadAccount(a: MailAccount) {
  const rt = runtimes.get(a.id)
  if (!rt) return
  try {
    const accountId = rt.client.accountId
    const r = await rt.client.request([['Mailbox/get', { accountId }, 'm'], ['Identity/get', { accountId }, 'i']], ['i'])
    a.mailboxes = withLocalRoles(r.m.args.list as Mailbox[])
    a.unread = roleMailbox(a.id, 'inbox')?.unreadEmails ?? 0
    if (r.i && r.i.name !== 'error') a.identities = r.i.args.list as Identity[]
  } catch (e) {
    handleError(e, a.id, true)
    // The organisation's mail policy says so in its own words (POLICY_OFF).
    if (!a.needsSignIn) a.error = accountError(e)
  }
}

/** Listen to Hearth's event stream for this screen's accounts. */
function follow() {
  if (started) return
  started = true
  const offs = [
    on('mail', (d: { account: number }) => schedule(String(d.account))),
    on('mail.unread', (d: { account: number, unread: number }) => {
      const a = account(String(d.account))
      if (a) a.unread = d.unread
    }),
    on('mail.accounts', () => void reloadAccounts()),
    on('mail.signatures', () => void reloadSignatures().catch(() => undefined)),
    // A reconnected stream may have missed events: look at everything.
    on('hello', () => nudgeAll()),
  ]
  const visible = () => { if (!document.hidden) nudgeAll() }
  document.addEventListener('visibilitychange', visible)
  window.addEventListener('online', nudgeAll)
  stopLive = () => {
    offs.forEach((f) => f())
    document.removeEventListener('visibilitychange', visible)
    window.removeEventListener('online', nudgeAll)
  }
}

function schedule(acct: string) {
  if (!runtimes.has(acct)) return
  const pending = timers.get(acct)
  if (pending) clearTimeout(pending)
  timers.set(acct, setTimeout(() => {
    timers.delete(acct)
    void refreshAccount(acct)
  }, DEBOUNCE_MS))
}

function nudgeAll() {
  for (const acct of runtimes.keys()) schedule(acct)
}

/**
 * The account list changed (added here or in another tab, signed out on
 * the server): take in new accounts, drop removed ones, keep the rest.
 */
export async function reloadAccounts() {
  let infos: nc.AccountInfo[]
  try {
    infos = await nc.fetchAccounts()
  } catch (e) {
    handleError(e)
    return
  }
  const ids = new Set(infos.map((i) => String(i.id)))
  for (const a of [...state.accounts]) {
    if (!ids.has(a.id)) {
      runtimes.delete(a.id)
      dropAccountRows(a.id)
    }
  }
  const next: MailAccount[] = []
  for (const info of infos) {
    const id = String(info.id)
    const old = account(id)
    if (old && old.connected && !info.needsSignIn) {
      old.error = info.error
      // Changed in Mail settings, here or in another tab.
      old.colour = info.colour
      old.native = info.native
      next.push(old)
      continue
    }
    const a = newAccount(info)
    next.push(a)
    if (!info.needsSignIn) {
      try {
        startClient(a, await nc.fetchSession(id))
      } catch (e) {
        a.error = accountError(e)
        a.needsSignIn = nc.codeOf(e) === 'not_connected'
      }
    }
  }
  state.accounts = next
  await Promise.all(state.accounts.filter((a) => a.connected && a.mailboxes.length === 0).map(loadAccount))
  if (!state.view || (state.view.kind === 'mailbox' && !account(state.view.account)?.connected)) await openHome()
}

/** Show an account that was just added (its inbox). */
export async function adoptAccount(info: nc.AccountInfo) {
  await reloadAccounts()
  const a = account(String(info.id))
  const inbox = a ? roleMailbox(a.id, 'inbox') : undefined
  if (a && inbox) await openMailbox(a.id, inbox.id)
}

/** Disconnect an account; its mail stays on its server. */
export async function removeAccount(id: string) {
  await nc.removeAccount(id)
  runtimes.delete(id)
  state.accounts = state.accounts.filter((a) => a.id !== id)
  const view = state.view
  const wasHere = view && ((view.kind === 'mailbox' && view.account === id) || (view.kind === 'search' && view.scope === id))
  dropAccountRows(id)
  if (wasHere || view?.kind === 'unified') await openHome()
}

/** Unread mail in every inbox, for the page title. */
export function inboxUnread(): number {
  let n = 0
  for (const a of connectedAccounts()) n += roleMailbox(a.id, 'inbox')?.unreadEmails ?? a.unread
  return n
}

/** Leave the mail screen: stop listening (the state stays for a return). */
export function teardown() {
  stopLive?.()
  stopLive = null
  started = false
}

// POLICY_OFF is a mailbox's state while the organisation's mail policy
// keeps it off (internal/mailapp policy.go): said as "Switched off", not
// as a server that cannot be reached.
export const POLICY_OFF = 'Switched off by your organisation'

// accountError is why a mailbox does not work, as its row says it: the
// organisation's mail policy in its own words (POLICY_OFF), else the
// error's message.
function accountError(e: unknown): string {
  if (nc.codeOf(e) === 'mail_policy' || (e as { code?: string } | null)?.code === 'mail_policy') return POLICY_OFF
  return nc.messageOf(e)
}
