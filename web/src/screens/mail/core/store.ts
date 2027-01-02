/**
 * Lists, conversations and the actions on them, across accounts.
 *
 * Components read from `state` (mail/state.ts) and call the functions here;
 * nothing else asks the mail servers for mail.
 *
 * Speed decisions:
 * - A list is one HTTP request per account: the query, the threads behind
 *   it and their emails, chained with JMAP back-references.
 * - After a list arrives, the bodies of the top conversations are fetched
 *   in the background, so opening one of them needs no network at all.
 * - Flags, moves and deletes change the screen first and the server
 *   second, and roll back with a message if the server says no.
 * - New mail (push or poll, see mail/accounts.ts) is applied in place:
 *   Email/changes updates the cache and the visible list is re-queried
 *   silently, keeping scroll position and selection.
 * - A list is shown a page of 50 at a time (goPage), and only the page on
 *   screen is asked for: a folder of thousands costs what a short one does.
 */
import { LIST_PROPERTIES, READ_PROPERTIES } from './types'
import type { Email, FilterCondition, Invocation, Mailbox } from './types'
import type { Responses } from './client'
import { MethodError } from './errors'
import { byRole, OWN_FOLDERS, withLocalRoles } from './mailboxes'
import { mergeParts, type Part } from './unified'
import { fuse, strongHits, type RankedList } from './merge'
import { subjectWords } from './words'
import * as nc from './api'
import { showNotice } from './toast'
import {
  account, client, connectedAccounts, emails, errorText, handleError, isGroup, ownAccounts, refOf, remember, runtimes, splitRef,
  state, threadRefOf, threads, type View,
} from './state'

/** Conversations on a page. */
export const PAGE = 50
const PREFETCH_THREADS = 8
const PREFETCH_MAX_EMAILS = 24
/** How long a newly arrived row stays highlighted. */
const FRESH_MS = 4000

let viewToken = 0
/** The view to return to when the search box is cleared, and its page. */
let beforeSearch: { view: View | null, page: number } | null = null
/** A search's rows found so far, every page of them, best first. */
let found: string[] = []
/** The mailboxes whose own search has more: what they are asked, and from where on. */
let goOn = new Map<string, { filter: FilterCondition | Record<string, unknown>, at: number }>()
/**
 * Combined views: each account's loaded rows and total, keyed by
 * "<role>:<account>". The page's preloaded inboxes land under "inbox:".
 */
const parts = new Map<string, { refs: string[], total: number | null }>()
const partKey = (role: string, acct: string) => `${role}:${acct}`

// ---------------------------------------------------------------------------
// Mailboxes

export function mailboxById(acct: string, id: string): Mailbox | undefined {
  return account(acct)?.mailboxes.find((m) => m.id === id)
}

export function roleMailbox(acct: string, role: string): Mailbox | undefined {
  return byRole(account(acct)?.mailboxes ?? [], role)
}

/** The account a view belongs to, or null for views over several accounts. */
export function viewAccount(view: View | null = state.view): string | null {
  if (!view) return null
  if (view.kind === 'mailbox') return view.account
  if (view.kind === 'unified') return view.account ?? null
  if (view.kind === 'search' && view.scope !== 'all') return view.scope
  return null
}

/**
 * The selection the sidebar's folders apply to: one mailbox's id, or
 * 'all' (every mailbox together). It follows the view, so a search or a
 * link into a message keeps the folders of where it was opened from.
 */
export function selectedScope(view: View | null = state.view): string | 'all' {
  return viewAccount(view) ?? 'all'
}

/** The folder whose role the current view shows, per account (unified = inbox). */
export function viewMailboxFor(acct: string): string | null {
  const view = state.view
  if (view?.kind === 'mailbox') return view.account === acct ? view.mailboxId : null
  if (view?.kind === 'unified') return roleMailbox(acct, view.role)?.id ?? null
  return null
}

export function currentRole(): string | null {
  const view = state.view
  if (view?.kind === 'unified') return view.role
  if (view?.kind !== 'mailbox') return null
  return mailboxById(view.account, view.mailboxId)?.role ?? null
}

/**
 * The mailbox with a role, created when the account has none yet (new
 * accounts often lack Archive). Better than an Archive button that does
 * nothing.
 */
export async function ensureRoleMailbox(acct: string, role: string, name: string): Promise<string> {
  const existing = roleMailbox(acct, role)
  if (existing) return existing.id
  const c = client(acct)
  const create = (withRole: boolean) => c.request([['Mailbox/set', { accountId: c.accountId, create: { n: { name, ...(withRole ? { role } : {}), parentId: null } } }, 'c']])
  let r = await create(true)
  // A server that does not know the role (Snoozed and Scheduled are not
  // in every server's list) gets a plain folder; withLocalRoles finds it
  // again by its name.
  if (!r.c.args.created?.n && role in OWN_FOLDERS) r = await create(false)
  const created = r.c.args.created?.n
  if (!created) {
    const err = r.c.args.notCreated?.n
    throw new Error(err?.description || `Could not create the ${name} folder.`)
  }
  const mailbox: Mailbox = { id: created.id, name, role, parentId: null, sortOrder: 0, totalEmails: 0, unreadEmails: 0, totalThreads: 0, unreadThreads: 0 }
  const a = account(acct)
  if (a) a.mailboxes = [...a.mailboxes, mailbox]
  return created.id
}

// ---------------------------------------------------------------------------
// The cache

/** The list query plus threads and their emails, as back-referenced calls. */
export function listCalls(acct: string, filter: FilterCondition | Record<string, unknown>, position: number, limit: number): Invocation[] {
  const accountId = client(acct).accountId
  return [
    ['Email/query', { accountId, filter, sort: [{ property: 'receivedAt', isAscending: false }], collapseThreads: true, position, limit, calculateTotal: true }, 'q'],
    ['Email/get', { accountId, '#ids': { resultOf: 'q', name: 'Email/query', path: '/ids' }, properties: ['threadId'] }, 't0'],
    ['Thread/get', { accountId, '#ids': { resultOf: 't0', name: 'Email/get', path: '/list/*/threadId' } }, 't'],
    ['Email/get', { accountId, '#ids': { resultOf: 't', name: 'Thread/get', path: '/list/*/emailIds' }, properties: [...LIST_PROPERTIES] }, 'e'],
  ]
}

/** The most objects one call names when the server says it was asked for too many (RFC 8620 asks servers to take 500). */
const OBJECTS = 250

/**
 * A page of a list. In one request, as listCalls has it; when its
 * conversations hold more messages than the server gives at once (one
 * long conversation is enough, or a long list brought up to date), the
 * server refuses the whole request, and the same is read in parts: the
 * page, then its conversations and messages some hundred at a time.
 */
export async function listFrom(acct: string, filter: FilterCondition | Record<string, unknown>, position: number, limit: number, extra: Invocation[] = [], tolerate: string[] = []): Promise<Responses> {
  const c = client(acct)
  const calls = listCalls(acct, filter, position, limit)
  try {
    return await c.request([...calls, ...extra], tolerate)
  } catch (e) {
    if (!(e instanceof MethodError) || e.type !== 'requestTooLarge') throw e
  }
  const accountId = c.accountId
  const inParts = async (name: string, ids: string[], more: Record<string, unknown> = {}) => {
    const list: Record<string, any>[] = []
    let args: Record<string, any> = {}
    for (let i = 0; i < ids.length; i += OBJECTS) {
      args = (await c.request([[name, { accountId, ids: ids.slice(i, i + OBJECTS), ...more }, 'p']])).p.args
      list.push(...args.list)
    }
    return { name, args: { ...args, list } }
  }
  const r = await c.request([calls[0], ...extra], tolerate)
  const rows = await inParts('Email/get', r.q.args.ids as string[], { properties: ['threadId'] })
  const t = await inParts('Thread/get', [...new Set(rows.args.list.map((e) => e.threadId as string))])
  const e = await inParts('Email/get', t.args.list.flatMap((x) => x.emailIds as string[]), { properties: [...LIST_PROPERTIES] })
  return { ...r, t, e }
}

/** Put threads and emails of a list response into the cache. */
export function absorb(acct: string, r: Responses) {
  for (const t of r.t.args.list as { id: string, emailIds: string[] }[]) threads.set(`${acct}:${t.id}`, t.emailIds.map((id) => `${acct}:${id}`))
  for (const e of r.e.args.list as Email[]) mergeEmail(acct, e)
  const rt = runtimes.get(acct)
  if (rt && r.e.args.state && !rt.emailState) rt.emailState = r.e.args.state
}

/**
 * Keep body properties already loaded when a lighter copy arrives. A
 * message with no words has no preview at all from Hearth Mail (left out,
 * not ""): it is "" here, where every email enters the cache, so nothing
 * that reads one meets a missing one (the reader's page fell over on a
 * draft with a subject and no text, 2026-12-10).
 */
export function mergeEmail(acct: string, e: Omit<Email, 'acct'> | Email) {
  const ref = `${acct}:${e.id}`
  const old = emails.get(ref)
  const merged = (old ? { ...old, ...e, acct } : { ...e, acct }) as Email
  merged.preview ??= ''
  emails.set(ref, merged)
}

const refsOf = (acct: string, ids: string[]) => ids.map((id) => `${acct}:${id}`)

/** Emails of a thread to show: all but those in Trash or Junk, unless that is where we are. */
export function threadEmails(threadRef: string): Email[] {
  const { acct } = splitRef(threadRef)
  const refs = threads.get(threadRef) ?? []
  const trash = roleMailbox(acct, 'trash')?.id
  const junk = roleMailbox(acct, 'junk')?.id
  const here = viewMailboxFor(acct)
  const list = refs.map((r) => emails.get(r)).filter((e): e is Email => !!e)
  const visible = list.filter((e) => {
    const inBin = (trash && e.mailboxIds[trash]) || (junk && e.mailboxIds[junk])
    return !inBin || (here !== null && e.mailboxIds[here])
  })
  return visible.length ? visible : list
}

export function hasBody(e: Email | undefined): boolean {
  return !!e && e.bodyValues !== undefined
}

/** Fetch full bodies, one request per account involved. */
async function fetchBodies(refs: string[]) {
  const byAccount = new Map<string, string[]>()
  for (const ref of refs) {
    if (hasBody(emails.get(ref))) continue
    const { acct, id } = splitRef(ref)
    byAccount.set(acct, [...(byAccount.get(acct) ?? []), id])
  }
  await Promise.all([...byAccount].map(async ([acct, ids]) => {
    const c = client(acct)
    const r = await c.request([['Email/get', {
      accountId: c.accountId, ids, properties: [...READ_PROPERTIES],
      fetchHTMLBodyValues: true, fetchTextBodyValues: true, maxBodyValueBytes: 2_000_000,
    }, 'b']])
    for (const e of r.b.args.list as Email[]) mergeEmail(acct, e)
    // Deleted since it was listed (in another window, on a phone): it
    // leaves the list now rather than open as an empty card.
    for (const id of (r.b.args.notFound ?? []) as string[]) forgetEmail(acct, id)
  }))
}

/** Make sure these emails have their bodies (before editing a draft, say). */
export async function loadBodies(refs: string[]) {
  await fetchBodies(refs)
}

/** Load the top conversations' bodies while the user looks at the list. */
async function prefetchBodies() {
  const refs: string[] = []
  for (const ref of state.list.slice(0, PREFETCH_THREADS)) {
    const e = emails.get(ref)
    for (const member of e ? threadEmails(threadRefOf(e)) : []) {
      if (!hasBody(member) && refs.length < PREFETCH_MAX_EMAILS) refs.push(refOf(member))
    }
  }
  try {
    await fetchBodies(refs)
  } catch {
    // Prefetch is an optimisation; opening the thread will try again
    // and report any error then.
  }
}

// ---------------------------------------------------------------------------
// Views and lists

/** Draw an account's inbox from data the page arrived with: no request at all. */
export function useFirstScreen(acct: string, first: { inboxId: string, q: Record<string, any>, t: Record<string, any>, e: Record<string, any> }) {
  remember(acct, 'inbox', first.inboxId)
  absorb(acct, { t: { name: 'Thread/get', args: first.t }, e: { name: 'Email/get', args: first.e } })
  parts.set(partKey('inbox', acct), { refs: refsOf(acct, first.q.ids), total: first.q.total ?? null })
}

/** Show what useFirstScreen loaded, for the given view, without a request. */
export function showPreloaded(view: View) {
  state.view = view
  if (view.kind === 'mailbox') {
    const p = parts.get(partKey('inbox', view.account))
    state.list = p?.refs ?? []
    state.total = p?.total ?? null
  } else if (view.kind === 'unified') {
    showUnified(view.role, view.account)
  }
  void prefetchBodies()
}

export async function openMailbox(acct: string, mailboxId: string, page = 1) {
  state.view = { kind: 'mailbox', account: acct, mailboxId }
  state.page = page
  state.selectedThread = null
  // Mail opens on the person's own mail: a group mailbox is never the
  // remembered view, so it is never fetched while the page is made.
  if (!isGroup(acct)) nc.rememberView(acct)
  await reloadList(false)
}

/**
 * A role across every mailbox (Inbox, Starred, Sent... of All mailboxes),
 * or Starred of one mailbox (`acct`): Starred is a search for the star,
 * not a folder, so it has no mailbox view of its own.
 */
export async function openUnified(role = 'inbox', acct?: string, page = 1) {
  state.view = acct ? { kind: 'unified', role, account: acct } : { kind: 'unified', role }
  state.page = page
  state.selectedThread = null
  // Only the combined Inbox is preloaded with the page, so only it is remembered.
  if (role === 'inbox' && !acct) nc.rememberView('all')
  await reloadList(false)
}

/** The inbox of an account, or the unified inbox when there are several. */
export async function openHome(preferred: string | null = null) {
  const live = ownAccounts()
  const pick = live.find((a) => a.id === preferred) ?? (live.length > 1 ? null : live[0])
  if (!pick) {
    if (live.length > 1) await openUnified('inbox')
    return
  }
  const inbox = roleMailbox(pick.id, 'inbox') ?? pick.mailboxes[0]
  if (inbox) await openMailbox(pick.id, inbox.id)
}

/** The accounts a combined view reads: the person's own connected ones, or its one (which may be a group mailbox: its Starred). */
function unifiedTargets(only: string | undefined) {
  return only ? connectedAccounts().filter((a) => a.id === only) : ownAccounts()
}

function mergedUnified(role: string, only?: string) {
  const list: Part[] = []
  for (const a of unifiedTargets(only)) {
    const p = parts.get(partKey(role, a.id))
    if (!p) continue
    list.push({
      account: a.id,
      items: p.refs.map((ref) => ({ ref, at: Date.parse(emails.get(ref)?.receivedAt ?? '') || 0 })),
      hasMore: p.total === null ? false : p.refs.length < p.total,
    })
  }
  return mergeParts(list)
}

/** What a combined view asks one account for: its folder with the role, or the starred mail outside Trash and Junk. */
function partFilter(role: string, acct: string): FilterCondition | Record<string, unknown> | null {
  if (role === 'starred') {
    const exclude = excludedOf(acct)
    return exclude.length ? { operator: 'AND', conditions: [{ hasKeyword: '$flagged' }, { inMailboxOtherThan: exclude }] } : { hasKeyword: '$flagged' }
  }
  const box = roleMailbox(acct, role)
  return box ? { inMailbox: box.id } : null
}

/** Query one account's part of a combined view. Accounts without the folder are skipped. */
async function loadPart(role: string, acct: string, position: number, limit: number) {
  const filter = partFilter(role, acct)
  if (!filter) return
  const r = await listFrom(acct, filter, position, limit)
  absorb(acct, r)
  const ids = refsOf(acct, r.q.args.ids as string[])
  const key = partKey(role, acct)
  const before = position === 0 ? [] : (parts.get(key)?.refs ?? [])
  const seen = new Set(before)
  const refs = [...before, ...ids.filter((x) => !seen.has(x))]
  // Nothing new past what is loaded: that is all it has.
  parts.set(key, { refs, total: position > 0 && refs.length === before.length ? refs.length : r.q.args.total ?? null })
}

/** Load on until the combined list reaches the end of its page `page`. */
async function fillUnified(role: string, only: string | undefined, page: number) {
  for (;;) {
    const { refs, loadNext } = mergedUnified(role, only)
    if (refs.length >= page * PAGE || loadNext.length === 0) return
    await Promise.all(loadNext.map((acct) => loadPart(role, acct, parts.get(partKey(role, acct))?.refs.length ?? 0, PAGE)))
  }
}

const pageOf = (refs: string[]) => refs.slice((state.page - 1) * PAGE, state.page * PAGE)

/** Put a combined view's page on screen; its total is its mailboxes' together. */
function showUnified(role: string, only?: string) {
  state.list = pageOf(mergedUnified(role, only).refs)
  const totals = unifiedTargets(only).flatMap((a) => parts.get(partKey(role, a.id)) ?? []).map((p) => p.total)
  state.total = totals.reduce<number | null>((n, t) => (n === null || t === null ? null : n + t), 0)
}

/** Whether the list ended before the page asked for (its rows were deleted): the last page is shown instead. */
function pastEnd(): boolean {
  if (state.list.length > 0 || state.page === 1) return false
  state.page = Math.min(state.page - 1, Math.max(1, Math.ceil((state.total ?? 0) / PAGE)))
  return true
}

/**
 * Re-run the current list, at its page. `silent` keeps the old list on
 * screen (push updates), and so does `turn`, for another page of it, which
 * also takes what a combined view or a search has loaded already as it is.
 */
export async function reloadList(silent: boolean, onlyAccount: string | null = null, turn = false): Promise<void> {
  const view = state.view
  if (!view) return
  if (view.kind === 'search' && !turn) return view.similar ? showSimilar(view.similar, silent) : runSearch(view.query, silent)
  const token = ++viewToken
  if (!silent) state.listLoading = true
  if (!silent && !turn) {
    state.list = []
    state.total = null
  }
  state.listError = ''
  try {
    if (view.kind === 'search') {
      if (!await findUpTo(state.page * PAGE + 1, token)) return
      showFound()
    } else if (view.kind === 'mailbox') {
      const r = await listFrom(view.account, { inMailbox: view.mailboxId }, (state.page - 1) * PAGE, PAGE)
      if (token !== viewToken) return
      absorb(view.account, r)
      state.list = refsOf(view.account, r.q.args.ids)
      state.total = r.q.args.total ?? null
      if (pastEnd()) return reloadList(silent)
    } else {
      const role = view.role
      const targets = turn ? [] : unifiedTargets(view.account).filter((a) => !onlyAccount || a.id === onlyAccount)
      const results = await Promise.allSettled(targets.map((a) => loadPart(role, a.id, 0, Math.max(PAGE, silent ? parts.get(partKey(role, a.id))?.refs.length ?? 0 : 0))))
      if (token !== viewToken) {
        // Another mailbox's news came in meanwhile, drawn without this one's.
        if (state.view === view) showUnified(role, view.account)
        return
      }
      results.forEach((res, i) => { if (res.status === 'rejected') handleError(res.reason, targets[i].id, true) })
      const failed = results.find((res) => res.status === 'rejected')
      if (failed && failed.status === 'rejected' && !silent) state.listError = errorText(failed.reason)
      await fillUnified(role, view.account, state.page)
      if (token !== viewToken) return
      showUnified(role, view.account)
      if (pastEnd()) showUnified(role, view.account)
    }
    if (!silent) void prefetchBodies()
  } catch (e) {
    if (token === viewToken) state.listError = errorText(e)
    handleError(e, viewAccount(view), true)
  } finally {
    if (token === viewToken) state.listLoading = false
  }
}

/** Whether a page follows the one on screen. */
export const hasNext = () => (state.total === null ? state.more : state.page * PAGE < state.total)

/** Show another page of the list. */
export async function goPage(page: number) {
  const was = state.page
  state.page = page
  await reloadList(false, null, true)
  if (state.listError && state.page === page) state.page = was
}

// ---------------------------------------------------------------------------
// Search

/**
 * Whether searches also ask by meaning: the server has it set up
 * (semanticAvailable) and the person has it on, which a new person has by
 * default. Where it is not set up nothing is asked and nothing is said
 * about it: every search used to be answered 409 and showed "Search by
 * meaning is not set up on this server".
 */
const meaningOn = () => state.semanticAvailable && state.semanticEnabled

/** Trash and Junk of an account: left out of searches. */
const excludedOf = (acct: string) => ['trash', 'junk'].map((r) => roleMailbox(acct, r)?.id).filter((x): x is string => !!x)

/** Cached refs that are not in Trash or Junk. */
function usableOf(refs: string[]): string[] {
  return refs.filter((ref) => {
    const e = emails.get(ref)
    if (!e) return false
    const excluded = new Set(excludedOf(e.acct))
    return !Object.keys(e.mailboxIds).some((m) => excluded.has(m))
  })
}

/**
 * Take on fused results: one row per conversation, at the rank of its best
 * hit; rows found only by meaning get the small marker. `skip` leaves a
 * conversation out (the message similar mail is shown for).
 */
function rank(lists: RankedList[], info: { meaningError: string | null, meaningUsed: boolean }, skip: string | null = null) {
  const seenThreads = new Set<string>(skip ? [skip] : [])
  const rows: string[] = []
  const viaMeaning = new Set<string>()
  for (const hit of fuse(lists)) {
    const e = emails.get(hit.id)
    if (!e || seenThreads.has(threadRefOf(e))) continue
    seenThreads.add(threadRefOf(e))
    rows.push(hit.id)
    if (hit.via.meaning && !hit.via.text) viaMeaning.add(hit.id)
  }
  found = rows
  state.search = { meaning: viaMeaning, meaningError: info.meaningError, meaningUsed: info.meaningUsed }
}

/**
 * Search on until `n` conversations are found, or there are no more: past
 * the first, ranked ones, the mail with the words in it by date. False when
 * another list was asked for meanwhile.
 */
async function findUpTo(n: number, token: number): Promise<boolean> {
  while (found.length < n && goOn.size > 0) {
    const refs = (await Promise.all([...goOn].map(async ([acct, s]) => {
      const r = await listFrom(acct, s.filter, s.at, FIND)
      if (token !== viewToken) return []
      absorb(acct, r)
      searched(acct, s.filter, s.at, r)
      return refsOf(acct, r.q.args.ids)
    }))).flat()
    if (token !== viewToken) return false
    const have = new Set(found.map(threadOf))
    for (const ref of newestFirst(refs)) {
      if (have.has(threadOf(ref))) continue
      have.add(threadOf(ref))
      found.push(ref)
    }
  }
  return true
}

/** One more than a page: whether another follows is known with it. */
const FIND = PAGE + 1

/** Note where a mailbox's search goes on, or that it is at its end. */
function searched(acct: string, filter: FilterCondition | Record<string, unknown>, from: number, r: Responses) {
  const at = from + r.q.args.ids.length
  if (r.q.args.ids.length > 0 && at < (r.q.args.total ?? 0)) goOn.set(acct, { filter, at })
  else goOn.delete(acct)
}

const threadOf = (ref: string) => {
  const e = emails.get(ref)
  return e ? threadRefOf(e) : ref
}

const newestFirst = (refs: string[]) => {
  const at = (ref: string) => Date.parse(emails.get(ref)?.receivedAt ?? '') || 0
  return refs.sort((x, y) => at(y) - at(x))
}

/** Put the found rows' page on screen. */
function showFound() {
  state.total = goOn.size > 0 ? null : found.length
  state.list = pageOf(found)
  if (state.list.length === 0 && state.page > 1) {
    state.page = Math.max(1, Math.ceil(found.length / PAGE))
    state.list = pageOf(found)
  }
  state.more = found.length > state.page * PAGE
}

/**
 * Mail like an open message, across every account. By meaning when it is
 * on (the message's own vectors); before the message is indexed, or with
 * search by meaning off, by the words of its subject.
 */
export async function findSimilar(ref: string) {
  const e = emails.get(ref)
  if (!e) return
  if (state.view?.kind !== 'search') beforeSearch = { view: state.view, page: state.page }
  state.page = 1
  // In a group mailbox, mail like this one in that mailbox; else across the person's own.
  state.view = { kind: 'search', query: '', scope: isGroup(e.acct) ? e.acct : 'all', similar: ref, label: e.subject ?? '' }
  await showSimilar(ref, false)
}

async function showSimilar(ref: string, silent: boolean) {
  const e = emails.get(ref)
  if (!e) return
  const token = ++viewToken
  if (!silent) {
    state.selectedThread = null
    state.listLoading = true
    state.list = []
  }
  state.listError = ''
  // Search by meaning covers the person's own mail only: in a group
  // mailbox it is the subject's words, in that mailbox.
  const byMeaning = meaningOn() && !isGroup(e.acct)
  const targets = isGroup(e.acct) ? connectedAccounts().filter((a) => a.id === e.acct) : ownAccounts()
  try {
    let meaning: string[] = []
    let note: string | null = null
    if (byMeaning) {
      try {
        // The head of the list only: past it, "similar" is just "also mail".
        const hits = strongHits(await nc.semanticSimilar(e.acct, e.id, targets.map((a) => a.id)), 0.07, 1)
        meaning = hits.map((h) => `${h.account}:${h.emailId}`)
        await loadUnknown(meaning.filter((r) => !emails.has(r)))
      } catch (err) {
        note = nc.messageOf(err)
      }
    }
    // Words of the subject: the fallback, and a second signal with meaning.
    const words = subjectWords(e.subject ?? '')
    const text: string[] = []
    if (words.length && (meaning.length === 0 || words.length >= 2)) {
      const results = await Promise.allSettled(targets.map(async (a) => {
        const exclude = excludedOf(a.id)
        const any = { operator: 'OR', conditions: words.map((w) => ({ subject: w })) }
        const filter = exclude.length ? { operator: 'AND', conditions: [any, { inMailboxOtherThan: exclude }] } : any
        const r = await listFrom(a.id, filter, 0, 30)
        return { acct: a.id, r }
      }))
      for (const res of results) {
        if (res.status !== 'fulfilled') continue
        absorb(res.value.acct, res.value.r)
        text.push(...refsOf(res.value.acct, res.value.r.q.args.ids))
      }
    }
    if (token !== viewToken) return
    goOn = new Map()
    rank([{ ids: usableOf(meaning), source: 'meaning', weight: 2 }, { ids: text, source: 'text' }],
      { meaningError: note, meaningUsed: byMeaning }, threadRefOf(e))
    showFound()
    if (!silent) void prefetchBodies()
  } catch (err) {
    if (token === viewToken) state.listError = errorText(err)
    handleError(err, null, true)
  } finally {
    if (token === viewToken) state.listLoading = false
  }
}

/**
 * Search: each account's full-text search and, when switched on, search
 * by meaning, run in parallel and merged by rank. In an account's folder
 * the search covers that account; anywhere else, every account. If search
 * by meaning fails, the text results still show and the failure is stated
 * above them.
 */
export async function runSearch(query: string, silent = false) {
  const q = query.trim()
  if (!q) {
    // Nothing to clear: the box was emptied and then Enter pressed, and
    // the first of the two already went back. (Going home here would
    // leave a group mailbox for the person's own Inbox.)
    if (state.view && state.view.kind !== 'search') return
    const back = beforeSearch?.view
    const page = beforeSearch?.page
    beforeSearch = null
    if (back?.kind === 'mailbox' && account(back.account)?.connected) await openMailbox(back.account, back.mailboxId, page)
    else if (back?.kind === 'unified' && (!back.account || account(back.account)?.connected)) await openUnified(back.role, back.account, page)
    else await openHome()
    return
  }
  if (state.view?.kind !== 'search') beforeSearch = { view: state.view, page: state.page }
  const scope = state.view?.kind === 'search' ? state.view.scope : (viewAccount() ?? 'all')
  state.view = { kind: 'search', query: q, scope }
  const token = ++viewToken
  if (!silent) {
    state.page = 1
    state.selectedThread = null
    state.listLoading = true
    state.list = []
  }
  state.listError = ''
  // All mailboxes are the person's own; a group mailbox is searched when
  // it is the one open, by the mail server's own search only (search by
  // meaning reads Hearth's index, which holds the person's own mail).
  const targets = scope === 'all' ? ownAccounts() : connectedAccounts().filter((a) => a.id === scope)
  const byMeaning = meaningOn() && !(scope !== 'all' && isGroup(scope))
  const meaning = byMeaning
    ? nc.semanticSearch(q, targets.map((a) => a.id)).then((hits) => ({ hits, error: null as string | null }), (e) => ({ hits: [] as nc.SemanticHit[], error: nc.messageOf(e) }))
    : Promise.resolve({ hits: [] as nc.SemanticHit[], error: null })
  try {
    const text = await Promise.allSettled(targets.map(async (a) => {
      const exclude = excludedOf(a.id)
      const filter = exclude.length ? { operator: 'AND', conditions: [{ text: q }, { inMailboxOtherThan: exclude }] } : { text: q }
      const subject = exclude.length ? { operator: 'AND', conditions: [{ subject: q }, { inMailboxOtherThan: exclude }] } : { subject: q }
      const c = client(a.id)
      const r = await listFrom(a.id, filter, 0, FIND,
        [['Email/query', { accountId: c.accountId, filter: subject, sort: [{ property: 'receivedAt', isAscending: false }], limit: PAGE }, 's']], ['s'])
      return { acct: a.id, filter, r }
    }))
    const sem = await meaning
    if (token !== viewToken) return
    goOn = new Map()
    const textRefs: string[] = []
    for (const res of text) {
      if (res.status === 'rejected') continue
      absorb(res.value.acct, res.value.r)
      searched(res.value.acct, res.value.filter, 0, res.value.r)
      textRefs.push(...refsOf(res.value.acct, res.value.r.q.args.ids))
    }
    const failed = text.find((res) => res.status === 'rejected')
    if (failed && failed.status === 'rejected' && textRefs.length === 0) throw failed.reason
    // Each server ranks by date; across accounts, newest first again.
    if (targets.length > 1) newestFirst(textRefs)

    // When the words already found mail, only close meaning matches join
    // them; on their own, the best few always show.
    const meaningRefs = strongHits(sem.hits, 0.07, textRefs.length ? 1 : 3).map((h) => `${h.account}:${h.emailId}`)
    await loadUnknown(meaningRefs.filter((ref) => !emails.has(ref)))
    if (token !== viewToken) return
    const subjectRefs: string[] = []
    for (const res of text) if (res.status === 'fulfilled') subjectRefs.push(...refsOf(res.value.acct, res.value.r.s.args.ids ?? []))
    if (targets.length > 1) newestFirst(subjectRefs)
    // One ranking: the words anywhere, the words in the subject (a strong
    // sign the mail is about them) and the meaning, fused by rank.
    rank([
      { ids: textRefs, source: 'text' },
      { ids: subjectRefs, source: 'text' },
      { ids: usableOf(meaningRefs), source: 'meaning' },
    ], { meaningError: sem.error, meaningUsed: byMeaning })
    if (!await findUpTo(state.page * PAGE + 1, token)) return
    showFound()
    // A mailbox that could not be searched is said above what the others had.
    if (failed && failed.status === 'rejected') state.listError = errorText(failed.reason)
    if (!silent) void prefetchBodies()
  } catch (e) {
    if (token === viewToken) state.listError = errorText(e)
    handleError(e, scope === 'all' ? null : scope, true)
  } finally {
    if (token === viewToken) state.listLoading = false
  }
}

/**
 * Mails not cached yet (found only by meaning, or named by a link from
 * Hearth's search or a notification): load them and their threads. One
 * that is no longer on the server stays unknown.
 */
export async function loadUnknown(refs: string[]) {
  const byAccount = new Map<string, string[]>()
  for (const ref of refs) {
    const { acct, id } = splitRef(ref)
    if (account(acct)?.connected) byAccount.set(acct, [...(byAccount.get(acct) ?? []), id])
  }
  await Promise.all([...byAccount].map(async ([acct, ids]) => {
    const c = client(acct)
    const r = await c.request([
      ['Email/get', { accountId: c.accountId, ids, properties: [...LIST_PROPERTIES] }, 'e0'],
      ['Thread/get', { accountId: c.accountId, '#ids': { resultOf: 'e0', name: 'Email/get', path: '/list/*/threadId' } }, 't'],
      ['Email/get', { accountId: c.accountId, '#ids': { resultOf: 't', name: 'Thread/get', path: '/list/*/emailIds' }, properties: [...LIST_PROPERTIES] }, 'e'],
    ])
    absorb(acct, r)
  }))
}

// ---------------------------------------------------------------------------
// Conversations

export async function openThread(threadRef: string) {
  state.selectedThread = threadRef
  const members = threadEmails(threadRef)
  if (members.some((e) => !hasBody(e))) {
    state.threadLoading = true
    try {
      await fetchBodies(members.map(refOf))
    } catch (e) {
      handleError(e, splitRef(threadRef).acct)
    } finally {
      state.threadLoading = false
    }
  }
  // Every message of it was deleted since the list was drawn.
  if (threadEmails(threadRef).length === 0) {
    if (state.selectedThread === threadRef) state.selectedThread = null
    showNotice(GONE)
    return
  }
  const unread = threadEmails(threadRef).filter((e) => !e.keywords.$seen).map(refOf)
  if (unread.length) void setKeyword(unread, '$seen', true)
}

export function closeThread() {
  state.selectedThread = null
}

/** Adjust local unread counters so the sidebar is right before the server confirms. */
function bumpUnread(acct: string, affected: Email[], delta: (e: Email) => number) {
  const a = account(acct)
  if (!a) return
  const next = a.mailboxes.map((m) => ({ ...m }))
  for (const e of affected) {
    const d = delta(e)
    if (!d) continue
    for (const id of Object.keys(e.mailboxIds)) {
      const m = next.find((x) => x.id === id)
      if (m) m.unreadEmails = Math.max(0, m.unreadEmails + d)
    }
  }
  a.mailboxes = next
}

function groupByAccount(refs: string[]): Map<string, string[]> {
  const out = new Map<string, string[]>()
  for (const ref of refs) {
    const { acct } = splitRef(ref)
    out.set(acct, [...(out.get(acct) ?? []), ref])
  }
  return out
}

export async function setKeyword(refs: string[], keyword: string, value: boolean) {
  await Promise.all([...groupByAccount(refs)].map(async ([acct, group]) => {
    const before = group.map((r) => emails.get(r)).filter((e): e is Email => !!e)
    if (keyword === '$seen') bumpUnread(acct, before, (e) => (!!e.keywords.$seen === value ? 0 : value ? -1 : 1))
    for (const e of before) {
      const keywords = { ...e.keywords }
      if (value) keywords[keyword] = true
      else delete keywords[keyword]
      emails.set(refOf(e), { ...e, keywords })
    }
    const update = Object.fromEntries(before.map((e) => [e.id, { [`keywords/${keyword}`]: value ? true : null }]))
    try {
      await setOrThrow(acct, { update })
    } catch (e) {
      for (const old of before) emails.set(refOf(old), old)
      if (keyword === '$seen') bumpUnread(acct, before, (x) => (!!x.keywords.$seen === value ? 0 : value ? 1 : -1))
      handleError(e, acct)
    }
  }))
}

/**
 * Move threads of one account to one of its mailboxes (archive, trash,
 * junk, any folder). From a folder only the messages in it move: the
 * sent replies stay in Sent. Moved too, they were in Sent and Trash at
 * once and went for good when Trash was emptied, or were copied there on
 * an IMAP server. In a search, which is no folder, the whole conversation
 * goes.
 */
export async function moveThreads(threadRefs: string[], toMailboxId: string) {
  if (threadRefs.length === 0) return
  const acct = splitRef(threadRefs[0]).acct
  const from = viewMailboxFor(acct)
  const affected = threadRefs.flatMap((t) => threadEmails(t)).filter((e) => from === null || e.mailboxIds[from])
  const before = affected.map((e) => ({ ...e }))
  const listBefore = [...state.list]
  const view = state.view
  const update: Record<string, Record<string, unknown>> = {}
  for (const e of affected) {
    const patch: Record<string, unknown> = { [`mailboxIds/${toMailboxId}`]: true }
    // Leave the current folder; in a search, leave every other folder.
    for (const id of Object.keys(e.mailboxIds)) {
      if (id !== toMailboxId && (from === null || id === from)) patch[`mailboxIds/${id}`] = null
    }
    update[e.id] = patch
    const mailboxIds: Record<string, boolean> = { ...e.mailboxIds, [toMailboxId]: true }
    for (const key of Object.keys(patch)) if (patch[key] === null) delete mailboxIds[key.slice('mailboxIds/'.length)]
    emails.set(refOf(e), { ...e, mailboxIds })
  }
  const gone = new Set(threadRefs)
  removeRows(gone)
  try {
    await setOrThrow(acct, { update })
    refill()
  } catch (e) {
    for (const old of before) emails.set(refOf(old), old)
    // In another folder by now, its rows stay.
    if (state.view === view) state.list = listBefore
    handleError(e, acct)
  }
}

/**
 * Delete threads for good (from Trash): their messages in Trash, never the
 * rest of the conversation, such as a reply that arrived in the Inbox
 * since.
 */
export async function destroyThreads(threadRefs: string[]) {
  if (threadRefs.length === 0) return
  const acct = splitRef(threadRefs[0]).acct
  const trash = roleMailbox(acct, 'trash')?.id ?? ''
  const ids = threadRefs.flatMap((t) => threadEmails(t)).filter((e) => e.mailboxIds[trash]).map((e) => e.id)
  if (ids.length === 0) return
  const listBefore = [...state.list]
  const view = state.view
  removeRows(new Set(threadRefs))
  try {
    await setOrThrow(acct, { destroy: ids })
    refill()
  } catch (e) {
    // In another folder by now, its rows stay.
    if (state.view === view) state.list = listBefore
    handleError(e, acct)
  }
}

/** The whole page was moved or deleted: what follows it comes up at once, not with the server's next event. */
function refill() {
  if (state.list.length === 0 && state.total !== 0) void reloadList(true)
}

/** What a person is told when what they opened was deleted meanwhile. */
export const GONE = 'This message is gone'

/**
 * An email that is no longer there (a draft sent or discarded, a message
 * deleted elsewhere since it was listed) leaves the cache and the list at
 * once, before the server's change arrives.
 */
export function forgetEmail(acct: string, id: string) {
  const ref = `${acct}:${id}`
  const e = emails.get(ref)
  if (!e) return
  const threadRef = threadRefOf(e)
  const members = (threads.get(threadRef) ?? []).filter((r) => r !== ref)
  emails.delete(ref)
  if (members.length) {
    threads.set(threadRef, members)
    return
  }
  threads.delete(threadRef)
  const before = state.list.length
  state.list = state.list.filter((r) => r !== ref)
  found = found.filter((r) => r !== ref)
  for (const [key, p] of parts) if (p.refs.includes(ref)) parts.set(key, { refs: p.refs.filter((r) => r !== ref), total: p.total === null ? null : Math.max(0, p.total - 1) })
  if (state.total !== null && state.list.length < before) state.total = Math.max(0, state.total - 1)
}

/** Take rows out of the list (and the unified parts); select the next row, as mail apps do. */
function removeRows(gone: Set<string>) {
  const rowThread = (ref: string) => {
    const e = emails.get(ref)
    return e ? threadRefOf(e) : ''
  }
  const index = state.list.findIndex((ref) => rowThread(ref) === state.selectedThread)
  const rows = state.list.length
  state.list = state.list.filter((ref) => !gone.has(rowThread(ref)))
  if (state.total !== null) state.total = Math.max(0, state.total - rows + state.list.length)
  found = found.filter((ref) => !gone.has(rowThread(ref)))
  for (const [key, p] of parts) {
    const refs = p.refs.filter((ref) => !gone.has(rowThread(ref)))
    const removed = p.refs.length - refs.length
    if (removed) parts.set(key, { refs, total: p.total === null ? null : Math.max(0, p.total - removed) })
  }
  if (state.selectedThread && gone.has(state.selectedThread)) {
    const next = state.list[Math.min(Math.max(index, 0), state.list.length - 1)]
    state.selectedThread = null
    if (next && autoAdvance) void openThread(rowThread(next))
  }
}

/** After archive or delete, open the next conversation (desktop); the phone goes back to the list. */
let autoAdvance = true
export function setAutoAdvance(on: boolean) { autoAdvance = on }

/**
 * One Email/set, refused changes thrown. An email that is no longer on the
 * server (deleted elsewhere; a draft saved anew, which is a new email)
 * cannot be changed and need not be: it leaves the cache, and the rest of
 * the change stands. A conversation marked unread or archived just after
 * its reply's draft was saved again answered "notFound" for the old copy.
 */
export async function setOrThrow(acct: string, args: Record<string, unknown>) {
  const c = client(acct)
  const r = await c.request([['Email/set', { accountId: c.accountId, ...args }, 's']])
  const stale: Record<string, { type?: string, description?: string }> = { ...(r.s.args.notUpdated ?? {}), ...(r.s.args.notDestroyed ?? {}) }
  for (const [id, why] of Object.entries(stale)) {
    if (why.type !== 'notFound') continue
    forgetEmail(acct, id)
    delete stale[id]
  }
  const failed = { ...stale, ...(r.s.args.notCreated ?? {}) }
  const first = Object.values(failed)[0] as { type?: string, description?: string } | undefined
  if (first) throw new Error(first.description || first.type || 'The mail server refused the change.')
  return r
}

// ---------------------------------------------------------------------------
// New mail

/**
 * Bring one account up to date after a push event, a poll tick or a nudge:
 * folder counts, changed and removed emails, then the visible list.
 */
export async function refreshAccount(acct: string) {
  const rt = runtimes.get(acct)
  const a = account(acct)
  if (!rt || !a) return
  try {
    const c = rt.client
    const accountId = c.accountId
    const calls: Invocation[] = [['Mailbox/get', { accountId }, 'm']]
    if (rt.emailState) {
      calls.push(['Email/changes', { accountId, sinceState: rt.emailState, maxChanges: 500 }, 'c'])
      calls.push(['Email/get', { accountId, '#ids': { resultOf: 'c', name: 'Email/changes', path: '/created' }, properties: [...LIST_PROPERTIES] }, 'n'])
      calls.push(['Email/get', { accountId, '#ids': { resultOf: 'c', name: 'Email/changes', path: '/updated' }, properties: [...LIST_PROPERTIES] }, 'u'])
    }
    const r = await c.request(calls, ['c', 'n', 'u'])
    let more = false
    a.mailboxes = withLocalRoles(r.m.args.list as Mailbox[])
    let created: Email[] = []
    if (r.c && r.c.name !== 'error') {
      for (const id of r.c.args.destroyed as string[]) emails.delete(`${acct}:${id}`)
      if (r.u && r.u.name !== 'error') for (const e of r.u.args.list as Email[]) mergeEmail(acct, e)
      if (r.n && r.n.name !== 'error') {
        created = r.n.args.list as Email[]
        for (const e of created) {
          mergeEmail(acct, e)
          // Replies join their conversation at once.
          const tref = `${acct}:${e.threadId}`
          const members = threads.get(tref) ?? []
          if (!members.includes(`${acct}:${e.id}`)) threads.set(tref, [...members, `${acct}:${e.id}`])
        }
      }
      more = !!r.c.args.hasMoreChanges && r.c.args.newState !== rt.emailState
      rt.emailState = r.c.args.newState
    } else if (r.c) {
      // cannotCalculateChanges: start from the server's current state.
      rt.emailState = null
    }
    // More changed than one answer holds: the rest now, not at the next event.
    if (more) return await refreshAccount(acct)
    if (involves(acct)) {
      const before = new Set(state.list)
      await reloadList(true, acct)
      markFresh(created.map((e) => `${acct}:${e.id}`).filter((ref) => !before.has(ref) && state.list.includes(ref)))
    }
    // A reply just sent, or one that arrived, in the open conversation: its text too.
    if (state.selectedThread?.startsWith(`${acct}:`)) await fetchBodies(threadEmails(state.selectedThread).map(refOf))
  } catch (e) {
    handleError(e, acct, true)
  }
}

/** Whether the visible list shows mail of the account. */
function involves(acct: string): boolean {
  const view = state.view
  if (!view) return false
  if (view.kind === 'mailbox') return view.account === acct
  if (view.kind === 'search') return view.scope === 'all' || view.scope === acct
  return !view.account || view.account === acct
}

function markFresh(refs: string[]) {
  if (refs.length === 0) return
  state.fresh = new Set([...state.fresh, ...refs])
  setTimeout(() => {
    const next = new Set(state.fresh)
    for (const ref of refs) next.delete(ref)
    state.fresh = next
  }, FRESH_MS)
}

/** Refresh every account now (the refresh button). */
export async function refreshAll() {
  await Promise.all(connectedAccounts().map((a) => refreshAccount(a.id)))
  if (state.view?.kind === 'search') await reloadList(true)
}

/** Forget an account's rows when it is removed. */
export function dropAccountRows(acct: string) {
  for (const key of [...parts.keys()]) if (key.endsWith(`:${acct}`)) parts.delete(key)
  const prefix = `${acct}:`
  state.list = state.list.filter((ref) => !ref.startsWith(prefix))
  if (state.selectedThread?.startsWith(prefix)) state.selectedThread = null
  for (const key of [...emails.keys()]) if (key.startsWith(prefix)) emails.delete(key)
  for (const key of [...threads.keys()]) if (key.startsWith(prefix)) threads.delete(key)
}
