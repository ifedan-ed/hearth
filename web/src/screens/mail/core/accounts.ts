/**
 * Starting the mail screen and keeping every account up to date.
 *
 * Each connected account gets its own JMAP client (to Hearth, which
 * passes the requests on). New mail is not watched for here: Hearth's
 * server follows every mailbox (JMAP push or IMAP IDLE) and tells the tab
 * on its one event stream; an event "mail" for an account makes this
 * module fetch that account's changes (refreshAccount). One account
 * failing (signed out, server down) never stops the others.
 *
 * A member's group mailboxes are mailboxes here too, found in their own
 * mailbox's session (groupboxes.ts): never asked for before the opening view
 * is on screen.
 */
import { on } from '../../../lib/events'
import type { Identity, Mailbox, Session } from './types'
import * as nc from './api'
import {
  account, handleError, newAccount, ownAccounts, runtimes, state, type MailAccount, type View,
} from './state'
import { GoneError } from './errors'
import { clientFor, groupId, loadGroups, setLoader, syncGroups } from './groupboxes'
import { withLocalRoles } from './mailboxes'
import { dropAccountRows, openHome, openMailbox, refreshAccount, roleMailbox, showPreloaded, useFirstScreen, viewAccount } from './store'
import { showNotice } from './toast'
import { startIndexStatus } from './indexStatus'
import { adoptServerSignatures, reloadSignatures } from './signatures'

/** Several state changes arrive together for one new mail; one refresh. */
const DEBOUNCE_MS = 150
const timers = new Map<string, ReturnType<typeof setTimeout>>()
let started = false
let lists = false
let stopLive: (() => void) | null = null

/**
 * Start from what the page (or GET /mail/boot) brought: accounts, their
 * sessions and the inboxes of the view that was open last, so the list
 * draws without a request. `params` are the address's query: a sign-in
 * coming back. A message to open (?open=) or to write (/mail/compose) is
 * the screen's, once mail has started (Mail.tsx).
 */
export async function boot(initial: nc.MailBoot, params: URLSearchParams): Promise<void> {
  state.semanticAvailable = initial.semanticAvailable
  state.semanticEnabled = initial.semantic
  state.linkThresholdBytes = initial.linkThreshold
  state.imapAvailable = initial.imap
  state.plainAllowed = initial.plain
  state.groupMailboxes = !!initial.groupMailboxes
  state.googleAvailable = initial.google
  state.microsoftAvailable = initial.microsoft
  state.hidden = initial.accounts.filter((a) => a.hidden)
  state.accounts = initial.accounts.filter((a) => !a.hidden).map(newAccount)
  state.signatures = initial.signatures ?? []
  state.composeFont = initial.composeFont
  state.composeSize = initial.composeSize
  state.error = params.get('connectError') ?? ''

  // The group mailboxes join the list as each session is taken in, so
  // the loop runs over the person's own mailboxes as they came.
  for (const a of [...state.accounts]) {
    const session = initial.sessions[a.id]
    if (session && !a.needsSignIn) startClient(a, session)
  }
  const live = ownAccounts()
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
  startIndexStatus()
  // Group mailboxes' folders and counts: now that the view is on screen.
  void loadGroups()
  // A mailbox whose server did not answer in the time the page waits for
  // (first.go firstWait) came without its session: asked for again now,
  // or it stayed empty, with no word why, until the page was loaded anew.
  if (state.accounts.some((a) => !a.connected && !a.needsSignIn && !a.error)) void reloadAccounts()
  // Each address's own signature on its server comes into Hearth once.
  for (const a of ownAccounts()) void adoptServerSignatures(a)
}

function pickView(view: string): View | null {
  const live = ownAccounts()
  if (live.length === 0) return null
  if (view === 'all' && live.length > 1) return { kind: 'unified', role: 'inbox' }
  const a = live.find((x) => x.id === view) ?? (live.length > 1 ? null : live[0])
  if (!a) return { kind: 'unified', role: 'inbox' }
  const inbox = roleMailbox(a.id, 'inbox')
  return inbox ? { kind: 'mailbox', account: a.id, mailboxId: inbox.id } : null
}

function startClient(a: MailAccount, session: Session) {
  runtimes.set(a.id, { client: clientFor(a.id, session), emailState: null })
  a.connected = true
  a.needsSignIn = false
  a.error = ''
  a.username = session.username || a.username
  // The group mailboxes its sign-in may use, from the same session.
  syncGroups(a, session)
}

setLoader(loadAccount)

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
    // A group mailbox that went leaves the list (groupboxes.ts): no error to keep.
    if (e instanceof GoneError) return
    // The organisation's mail policy says so in its own words (POLICY_OFF).
    if (!a.needsSignIn) a.error = accountError(e)
  }
}

/**
 * Listen to Hearth's event stream for this screen's accounts, from each
 * time the screen is opened until it is left (teardown). `again`: it was
 * left before, and what happened meanwhile was not heard: looked at now.
 */
export function follow(again: boolean) {
  if (again) nudgeAll()
  if (!lists) {
    // The list of mailboxes and the signatures change seldom: followed for
    // as long as the page lives, with the screen left too.
    lists = true
    on('mail.accounts', () => void reloadAccounts())
    on('mail.signatures', () => void reloadSignatures().catch(() => undefined))
  }
  if (started) return
  started = true
  const offs = [
    // `shared`: the change is in that group mailbox of the account's sign-in.
    on('mail', (d: { account: number, shared?: string }) => schedule(d.shared ? groupId(String(d.account), d.shared) : String(d.account))),
    on('mail.unread', (d: { account: number, unread: number }) => {
      const a = account(String(d.account))
      if (a) a.unread = d.unread
    }),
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
    // A hidden mailbox is in none of the lists: it leaves like a removed
    // one, and comes back like a new one when it is shown again.
    const all = await nc.fetchAccounts()
    state.hidden = all.filter((a) => a.hidden)
    infos = all.filter((a) => !a.hidden)
  } catch (e) {
    handleError(e)
    return
  }
  const ids = new Set(infos.map((i) => String(i.id)))
  const open = viewAccount()
  // A group mailbox goes with the mailbox it is reached through.
  const going = state.accounts.filter((a) => !ids.has(a.group?.conn ?? a.id)).map((a) => a.id)
  if (going.length > 0) {
    // Out of the list at once, with their clients: a screen drawn while
    // the rest is read (Mail settings asks each connected mailbox what
    // its server offers) must not meet a mailbox without its client.
    for (const x of going) runtimes.delete(x)
    state.accounts = state.accounts.filter((a) => !going.includes(a.id))
    // The view on one of them is left; home opens once the list is read.
    if (open && going.includes(open)) state.view = null
    for (const x of going) dropAccountRows(x)
  }
  const groups = state.accounts.filter((a) => a.group)
  const sessions = new Map<string, Session>()
  const chunks = await Promise.all(infos.map(async (info): Promise<MailAccount[]> => {
    const id = String(info.id)
    const old = account(id)
    if (old && old.connected && !info.needsSignIn) {
      old.error = info.error
      // Changed in Mail settings, here or in another tab.
      old.colour = info.colour
      old.native = info.native
      old.owned = !!info.owned
      // Where group mailboxes are shown its session is read again: this
      // is how a member's list follows a change of a group's members
      // made in Hearth at once (the server sends mail.accounts for it).
      if (state.groupMailboxes && old.kind === 'jmap') {
        try {
          sessions.set(id, await nc.fetchSession(id))
        } catch (e) {
          handleError(e, id, true)
        }
      }
      return [old, ...groups.filter((g) => g.group!.conn === id)]
    }
    const a = newAccount(info)
    if (!info.needsSignIn) {
      try {
        sessions.set(id, await nc.fetchSession(id))
      } catch (e) {
        a.error = accountError(e)
        a.needsSignIn = nc.codeOf(e) === 'not_connected'
      }
    }
    return [a]
  }))
  // A group mailbox that went while this was being read stays gone, or it
  // would leave, and say so, a second time.
  const now = new Set(state.accounts.map((a) => a.id))
  state.accounts = chunks.flat().filter((a) => !a.group || now.has(a.id))
  // With the list in place, each session read brings its mailbox's group
  // mailboxes in line: new ones join after it, those that went leave.
  const gone: string[] = []
  for (const a of state.accounts.filter((x) => !x.group)) {
    const session = sessions.get(a.id)
    if (!session) continue
    if (a.connected) {
      runtimes.get(a.id)?.client.adopt(session)
      gone.push(...syncGroups(a, session))
    } else {
      startClient(a, session)
    }
  }
  for (const name of gone) showNotice(`${name} is no longer available`)
  await Promise.all(state.accounts.filter((a) => a.connected && a.mailboxes.length === 0).map(loadAccount))
  if (!state.view || (open && !account(open)?.connected)) await openHome()
}

/** Show an account that was just added (its inbox). */
export async function adoptAccount(info: nc.AccountInfo) {
  await reloadAccounts()
  const a = account(String(info.id))
  const inbox = a ? roleMailbox(a.id, 'inbox') : undefined
  if (a && inbox) await openMailbox(a.id, inbox.id)
}

/**
 * Take a mailbox out of the lists (it stays connected), or put a hidden
 * one back. The list is read again: a hidden mailbox leaves like a
 * removed one.
 */
export async function setAccountHidden(id: string | number, hidden: boolean) {
  await nc.setHidden(id, hidden)
  await reloadAccounts()
}

/**
 * Move one of the person's mailboxes up or down among those they can
 * order (the native one stays first). The server takes the whole order,
 * the hidden ones after the shown.
 */
export async function moveAccount(id: string, by: -1 | 1) {
  const shown = state.accounts.filter((a) => !a.group).map((a) => a.id)
  const at = shown.indexOf(id)
  const to = at + by
  if (at === -1 || to < 0 || to >= shown.length || account(shown[to])?.native || account(id)?.native) return
  ;[shown[at], shown[to]] = [shown[to], shown[at]]
  await nc.orderAccounts([...shown.map(Number), ...state.hidden.map((a) => a.id)])
  await reloadAccounts()
}

/** Disconnect an account; its mail stays on its server. */
export async function removeAccount(id: string) {
  await nc.removeAccount(id)
  // Its group mailboxes are reached through it: they go too.
  const going = state.accounts.filter((a) => a.id === id || a.group?.conn === id).map((a) => a.id)
  for (const x of going) runtimes.delete(x)
  state.accounts = state.accounts.filter((a) => !going.includes(a.id))
  const view = state.view
  const wasHere = view && going.some((x) => (view.kind === 'mailbox' && view.account === x) || (view.kind === 'search' && view.scope === x) || (view.kind === 'unified' && view.account === x))
  for (const x of going) dropAccountRows(x)
  if (wasHere || view?.kind === 'unified') await openHome()
}

/** Unread mail in every inbox, for the page title. */
export function inboxUnread(): number {
  let n = 0
  for (const a of ownAccounts()) n += roleMailbox(a.id, 'inbox')?.unreadEmails ?? a.unread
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
