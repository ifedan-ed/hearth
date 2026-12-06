/**
 * Group mailboxes: a mailbox that belongs to a group and is used by its
 * members, each with their own sign-in.
 *
 * Nothing is stored for one, here or on Hearth's server. A connection's
 * JMAP session lists the accounts its sign-in may use; every account
 * there beside the person's own that holds mail is a group mailbox, and
 * becomes a mailbox of the screen with a client bound to that account
 * (client.ts), reached through the same connection. So the list follows
 * the mail server: the page arrives with the sessions (no request to
 * learn of group mailboxes), and when an answer of the mail server says
 * the session changed, or refuses a group mailbox, the session is read
 * again and the list brought in line. A mailbox that went leaves with
 * one notice; nothing of it stays cached.
 *
 * A group mailbox is opened on its own: All mailboxes, the top-bar
 * search and search by meaning stay the person's own mail (state.ts
 * ownAccounts). Its folders and counts load after the opening view is on
 * screen, never before.
 */
import { JmapClient } from './client'
import { COLOURS } from './colours'
import * as nc from './api'
import { account, handleError, runtimes, state, type MailAccount } from './state'
import { dropAccountRows, openHome, viewAccount } from './store'
import { showNotice } from './toast'
import type { Session } from './types'

const MAIL = 'urn:ietf:params:jmap:mail'

/** The group mailboxes a session lists: its accounts with mail beside the person's own, by name. */
export function groupsIn(session: Session): { accountId: string, name: string }[] {
  const own = session.primaryAccounts[MAIL]
  return Object.entries(session.accounts ?? {})
    .filter(([id, a]) => id !== own && !a.isPersonal && MAIL in (a.accountCapabilities ?? {}))
    .map(([accountId, a]) => ({ accountId, name: a.name }))
    .sort((x, y) => x.name.localeCompare(y.name))
}

/**
 * A group mailbox's colour: always the same for the same address, from
 * the mailbox colours (nothing is stored for a group mailbox).
 */
export function colourFor(name: string, not = ''): string {
  let h = 0
  for (const ch of name.toLowerCase()) h = (h * 31 + ch.charCodeAt(0)) >>> 0
  // Never the colour of the mailbox it is listed under: the two rows
  // and their mail would look like one mailbox.
  const c = COLOURS[h % COLOURS.length]
  return c === not ? COLOURS[(h + 1) % COLOURS.length] : c
}

/** The id of a group mailbox: its connection, a dot, its JMAP account id (no id of either holds a dot or a colon). */
export const groupId = (conn: string, accountId: string) => `${conn}.${accountId}`

/**
 * A client of a connection: told when its session changed, where group
 * mailboxes are shown. Its refresh says whether its account is still
 * listed afterwards (the person's own always is).
 */
export function clientFor(conn: string, session: Session, shared: string | null = null): JmapClient {
  if (!state.groupMailboxes) return new JmapClient(session, shared)
  return new JmapClient(session, shared, async () => {
    await refreshSession(conn)
    return !shared || !!account(groupId(conn, shared))
  })
}

/**
 * Bring a connection's group mailboxes in line with its session: new ones
 * join after their connection's row, those no longer listed leave. The
 * names of those that left are returned.
 */
export function syncGroups(conn: MailAccount, session: Session): string[] {
  if (!state.groupMailboxes) return []
  const wanted = conn.connected ? groupsIn(session) : []
  const had = state.accounts.filter((a) => a.group?.conn === conn.id)
  const gone = had.filter((a) => !wanted.some((w) => w.accountId === a.group!.accountId))
  for (const a of gone) {
    runtimes.delete(a.id)
    dropAccountRows(a.id)
  }
  const groups = wanted.map((w): MailAccount => {
    const id = groupId(conn.id, w.accountId)
    const old = had.find((a) => a.id === id)
    if (old && runtimes.has(id)) {
      runtimes.get(id)!.client.adopt(session)
      old.username = w.name
      return old
    }
    runtimes.set(id, { client: clientFor(conn.id, session, w.accountId), emailState: null })
    return {
      id, group: { conn: conn.id, accountId: w.accountId }, kind: conn.kind, server: conn.server, auth: conn.auth, provider: conn.provider,
      username: w.name, connected: true, error: '', needsSignIn: false, colour: colourFor(w.name, conn.colour), native: false, owned: false,
      mailboxes: old?.mailboxes ?? [], identities: old?.identities ?? [], unread: 0,
    }
  })
  const rest = state.accounts.filter((a) => a.group?.conn !== conn.id)
  const at = rest.findIndex((a) => a.id === conn.id)
  state.accounts = at === -1 ? rest : [...rest.slice(0, at + 1), ...groups, ...rest.slice(at + 1)]
  return gone.map((a) => a.username)
}

const refreshing = new Map<string, Promise<void>>()

/**
 * Read a connection's session again and bring its group mailboxes in
 * line. One at a time per connection; a mailbox that went says so once,
 * and the screen goes home if it was the one open.
 */
export function refreshSession(conn: string): Promise<void> {
  let running = refreshing.get(conn)
  if (!running) {
    running = (async () => {
      const a = account(conn)
      const rt = runtimes.get(conn)
      if (!a || !rt) return
      try {
        const session = await nc.fetchSession(conn)
        rt.client.adopt(session)
        const wasOpen = viewAccount()
        const gone = syncGroups(a, session)
        for (const name of gone) showNotice(`${name} is no longer available`)
        if (wasOpen && !account(wasOpen)) await openHome()
        // Not awaited: a client's refresh awaits this one, and a refusal
        // met while loading a group's folders asks for a refresh itself
        // (client.ts), which would wait on this one for ever.
        void loadGroups()
      } catch (e) {
        handleError(e, conn, true)
      }
    })().finally(() => refreshing.delete(conn))
    refreshing.set(conn, running)
  }
  return running
}

let loader: ((a: MailAccount) => Promise<void>) | null = null
/** How a mailbox's folders and identities are loaded (accounts.ts loadAccount; set there, so this module need not import it). */
export function setLoader(fn: (a: MailAccount) => Promise<void>) { loader = fn }

/** Group mailboxes whose folders are being loaded now. */
const loading = new Set<string>()

/**
 * Load the folders, counts and identities of the group mailboxes that
 * have none yet. One load per mailbox at a time, and none for a mailbox
 * whose load was refused (its error shows): a refusal reads the session
 * again (client.ts), which calls this, which would load it again, and so
 * on for ever while the server lists the mailbox but refuses its folders.
 */
export async function loadGroups(): Promise<void> {
  const todo = state.accounts.filter((a) => a.group && a.connected && a.mailboxes.length === 0 && !a.error && !loading.has(a.id))
  await Promise.all(todo.map(async (a) => {
    loading.add(a.id)
    try {
      await loader?.(a)
    } finally {
      loading.delete(a.id)
    }
  }))
}

/** A group mailbox's folders, before it is opened (a press on its row can come before the background load). */
export async function ensureLoaded(acct: string): Promise<void> {
  const a = account(acct)
  if (a?.group && a.connected && a.mailboxes.length === 0) await loader?.(a)
}
