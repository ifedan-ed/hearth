/**
 * Rules, blocked senders and out-of-office for one account, over JMAP
 * (SieveScript, RFC 9661, and VacationResponse, RFC 8621 8).
 *
 * See sieve.ts for why rules and out-of-office share one active script:
 * this module keeps that true whenever either is changed.
 */
import { client, handleError, isGroup } from './state'
import { buildScript, emptyFilters, hasOwnFilters, LIST_ID, readScript, ruleMatches, ruleQuery, SCRIPT_NAME, type Filters, type Rule } from './sieve'
import type { Email } from './types'
import { ensureRoleMailbox, refreshAccount, roleMailbox, setOrThrow } from './store'

const SIEVE = 'urn:ietf:params:jmap:sieve'
const VACATION = 'urn:ietf:params:jmap:vacationresponse'

export interface Vacation {
  isEnabled: boolean
  fromDate: string | null
  toDate: string | null
  subject: string | null
  textBody: string | null
}

interface Script { id: string, name: string, blobId: string, isActive: boolean }

interface Loaded {
  filters: Filters
  ours: Script | null
  /** Another active script, not ours and not out-of-office. */
  foreign: string | null
  vacation: Vacation | null
}

// Rules and out of office are a person's own mailbox's: a group mailbox's
// would be every member's, which nobody has decided.
export const canFilter = (acct: string) => !isGroup(acct) && client(acct).supports(SIEVE)
export const canVacation = (acct: string) => !isGroup(acct) && client(acct).supports(VACATION)

async function load(acct: string): Promise<Loaded> {
  const c = client(acct)
  const calls: [string, Record<string, unknown>, string][] = []
  if (canFilter(acct)) calls.push(['SieveScript/get', { accountId: c.accountId }, 's'])
  if (canVacation(acct)) calls.push(['VacationResponse/get', { accountId: c.accountId, ids: ['singleton'] }, 'v'])
  const r = calls.length ? await c.request(calls) : {}
  const scripts = (r.s?.args.list ?? []) as Script[]
  const ours = scripts.find((s) => s.name === SCRIPT_NAME) ?? null
  const filters = (ours ? readScript(await c.blobText(ours.blobId, 'application/sieve')) : null) ?? emptyFilters()
  const active = scripts.find((s) => s.isActive)
  const foreign = active && active.name !== SCRIPT_NAME && active.name !== 'vacation' ? active.name : filters.include
  const v = r.v?.args.list?.[0] as Vacation | undefined
  // While our script is active the server reports out-of-office as off
  // (its own script is not the active one); ours records the truth.
  const vacation = v ? { ...v, isEnabled: v.isEnabled || (!!ours?.isActive && filters.vacation) } : null
  return { filters, ours, foreign, vacation }
}

/** Write our script (or remove it when it has nothing left to do) and activate the right one. */
async function write(acct: string, filters: Filters, loaded: Loaded) {
  const c = client(acct)
  // Our script is needed for rules, and to run out-of-office next to a
  // script of the user's own (the server would switch that one off).
  const needed = hasOwnFilters(filters) || (filters.vacation && !!loaded.foreign)
  if (!needed) {
    const foreignId = loaded.foreign ? (await c.request([['SieveScript/get', { accountId: c.accountId }, 'g']])).g.args.list.find((s: Script) => s.name === loaded.foreign)?.id : null
    // Switch scripts first: an active script cannot be deleted, and the
    // server applies (de)activation only after the deletions of a request.
    if (loaded.ours?.isActive || foreignId) {
      await checked(c.request([['SieveScript/set', { accountId: c.accountId, ...(foreignId ? { onSuccessActivateScript: foreignId } : { onSuccessDeactivateScript: true }) }, 'a']]))
    }
    if (loaded.ours) await checked(c.request([['SieveScript/set', { accountId: c.accountId, destroy: [loaded.ours.id] }, 'd']]))
    // Out-of-office runs as its own script again.
    if (filters.vacation && canVacation(acct)) {
      await checked(c.request([['VacationResponse/set', { accountId: c.accountId, update: { singleton: { isEnabled: true } } }, 'v']]))
    }
    return
  }
  const junk = roleMailbox(acct, 'junk') ?? (filters.blocked.length ? { id: await ensureRoleMailbox(acct, 'junk', 'Junk'), name: 'Junk' } : null)
  const text = buildScript({ ...filters, include: loaded.foreign }, junk ? { id: junk.id, name: junk.name } : null)
  const blob = await c.upload(new Blob([text], { type: 'application/sieve' }), 'application/sieve')
  await checked(c.request([['SieveScript/set', {
    accountId: c.accountId,
    ...(loaded.ours ? { update: { [loaded.ours.id]: { blobId: blob.blobId } } } : { create: { t: { name: SCRIPT_NAME, blobId: blob.blobId } } }),
    onSuccessActivateScript: loaded.ours ? loaded.ours.id : '#t',
  }, 's']]))
}

async function checked(p: Promise<Record<string, { args: Record<string, any> }>>) {
  const r = await p
  for (const { args } of Object.values(r)) {
    const failed = Object.values({ ...(args.notCreated ?? {}), ...(args.notUpdated ?? {}), ...(args.notDestroyed ?? {}) })[0] as { description?: string, type?: string } | undefined
    if (failed) throw new Error(failed.description || failed.type || 'The mail server refused the filter.')
  }
}

export async function readFilters(acct: string): Promise<{ filters: Filters, vacation: Vacation | null }> {
  const l = await load(acct)
  return { filters: l.filters, vacation: l.vacation }
}

/** Save the rules and blocked senders as given. */
export async function saveFilters(acct: string, change: (f: Filters) => Filters) {
  const loaded = await load(acct)
  const next = change(structuredClone(loaded.filters))
  await write(acct, { ...next, vacation: !!loaded.vacation?.isEnabled }, loaded)
}

/** Out-of-office, kept running next to any rules. */
export async function saveVacation(acct: string, v: Vacation) {
  const c = client(acct)
  // Read first: turning it on switches the person's own script off.
  const loaded = await load(acct)
  await checked(c.request([['VacationResponse/set', { accountId: c.accountId, update: { singleton: v } }, 'v']]))
  if (loaded.ours || hasOwnFilters(loaded.filters) || (v.isEnabled && loaded.foreign)) await write(acct, { ...loaded.filters, vacation: v.isEnabled }, loaded)
}

/**
 * Move the Inbox's mail from or for a new rule, some hundred messages at a
 * time until none is left. The mail server's search is wider than a rule
 * (it finds a word in a sender's name too), so what it finds is moved only
 * when `is` agrees: mail the rule would not have moved stays.
 */
async function moveFound(acct: string, inbox: string, found: Record<string, unknown>, is: (e: Email) => boolean, patch: Record<string, unknown>, more: string[] = []): Promise<number> {
  const c = client(acct)
  let moved = 0
  for (let stay = 0; ;) {
    const r = await c.request([
      ['Email/query', { accountId: c.accountId, filter: { operator: 'AND', conditions: [{ inMailbox: inbox }, found] }, sort: [{ property: 'receivedAt', isAscending: false }], position: stay, limit: 250 }, 'q'],
      ['Email/get', { accountId: c.accountId, '#ids': { resultOf: 'q', name: 'Email/query', path: '/ids' }, properties: ['id', 'from', 'to', 'cc', 'subject', ...more] }, 'g'],
    ])
    const list = r.g.args.list as Email[]
    if (list.length === 0) return moved
    const ids = list.filter(is).map((e) => e.id)
    // Those moved leave the search: the next page starts after those that stay.
    stay += list.length - ids.length
    if (ids.length) await setOrThrow(acct, { update: Object.fromEntries(ids.map((id) => [id, patch])) })
    moved += ids.length
  }
}

/** Move what is already in the Inbox and matches a new rule. */
export async function applyToInbox(acct: string, rule: Rule): Promise<number> {
  const inbox = roleMailbox(acct, 'inbox')
  if (!inbox) return 0
  if (rule.folderId === inbox.id) return 0
  const moved = await moveFound(acct, inbox.id, ruleQuery(rule), (e) => ruleMatches(rule, e),
    { [`mailboxIds/${inbox.id}`]: null, [`mailboxIds/${rule.folderId}`]: true, ...(rule.markRead ? { 'keywords/$seen': true } : {}) },
    // A header of its own makes an IMAP server read the whole message: asked for only by such a rule.
    rule.field === 'list' ? [LIST_ID] : [])
  if (moved) void refreshAccount(acct)
  return moved
}

/**
 * Block a sender: their mail goes to Junk from now on, and what they sent
 * is moved there now.
 */
export async function blockSender(acct: string, address: string) {
  const email = address.trim().toLowerCase()
  await saveFilters(acct, (f) => ({ ...f, blocked: f.blocked.includes(email) ? f.blocked : [...f.blocked, email] }))
  try {
    const junk = await ensureRoleMailbox(acct, 'junk', 'Junk')
    const inbox = roleMailbox(acct, 'inbox')
    if (!inbox) return
    await moveFound(acct, inbox.id, { from: email }, (e) => (e.from ?? []).some((a) => a.email.toLowerCase() === email),
      { [`mailboxIds/${inbox.id}`]: null, [`mailboxIds/${junk}`]: true })
    void refreshAccount(acct)
  } catch (e) {
    handleError(e, acct)
  }
}
