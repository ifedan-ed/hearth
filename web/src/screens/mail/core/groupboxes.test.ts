import { beforeEach, describe, expect, it } from 'vitest'
import { setCurrentBoot } from '../../../lib/boot'
import type { Boot } from '../../../api/client'
import { JmapClient } from './client'
import { COLOURS } from './colours'
import { toEmailCreate, emptyDraft } from './compose'
import { defaultAccount, defaultMailbox } from './composer'
import { colourFor, groupId, groupsIn, loadGroups, setLoader, syncGroups } from './groupboxes'
import { allIdentities, senderFor } from './outgoing'
import { account, connOf, isGroup, newAccount, ownAccounts, runtimes, sharedOf, state } from './state'
import { selectedScope } from './store'
import type { AccountInfo } from './api'
import type { Identity, Session } from './types'

const MAIL = 'urn:ietf:params:jmap:mail'
const info = (id: number): AccountInfo => ({
  id, kind: 'jmap', auth: 'password', server: 'https://mail.example.org', username: 'ann@example.org', error: '', needsSignIn: false, colour: 'blue', native: true,
})
const identity = (id: string, name: string, email: string): Identity => ({ id, name, email, replyTo: null })

/** A member's session: her own account "a", and the group mailboxes named. */
function session(groups: Record<string, string>, state = 's1'): Session {
  const accounts: Session['accounts'] = { a: { name: 'ann@example.org', isPersonal: true, isReadOnly: false, accountCapabilities: { [MAIL]: {} } } }
  for (const [id, name] of Object.entries(groups)) accounts[id] = { name, isPersonal: false, isReadOnly: false, accountCapabilities: { [MAIL]: {} } }
  return { capabilities: {}, accounts, primaryAccounts: { [MAIL]: 'a' }, username: 'ann@example.org', apiUrl: '/jmap', downloadUrl: '', uploadUrl: '/up/{accountId}', eventSourceUrl: '', state }
}

/** Ann's own mailbox, connected, with the session's group mailboxes taken in. */
function connect(s: Session) {
  const own = { ...newAccount(info(7)), connected: true }
  state.accounts = [own]
  runtimes.set('7', { client: new JmapClient(s), emailState: null })
  syncGroups(account('7')!, s)
}

describe('group mailboxes', () => {
  beforeEach(() => {
    state.view = null
    state.accounts = []
    state.groupMailboxes = true
    runtimes.clear()
  })

  it('are the session\'s other accounts with mail, by name; the person\'s own is not one', () => {
    const s = session({ g2: 'sales@example.org', g1: 'desk@example.org' })
    // An account without mail (another kind of data shared with the person) is no mailbox.
    s.accounts.x = { name: 'files', isPersonal: false, isReadOnly: false, accountCapabilities: {} }
    expect(groupsIn(s)).toEqual([{ accountId: 'g1', name: 'desk@example.org' }, { accountId: 'g2', name: 'sales@example.org' }])
    expect(groupsIn(session({}))).toEqual([])
  })

  it('join the list after their member\'s own mailbox, each with a client bound to its account', () => {
    connect(session({ g1: 'desk@example.org' }))
    expect(state.accounts.map((a) => a.id)).toEqual(['7', '7.g1'])
    const g = account('7.g1')!
    expect(g.username).toBe('desk@example.org')
    expect(g.connected).toBe(true)
    expect(g.group).toEqual({ conn: '7', accountId: 'g1' })
    // One connection, two accounts: the same session, another account id.
    expect(runtimes.get('7.g1')!.client.accountId).toBe('g1')
    expect(runtimes.get('7')!.client.accountId).toBe('a')
    expect(runtimes.get('7.g1')!.client.session).toBe(runtimes.get('7')!.client.session)
    // What Hearth's own API is asked: the connection, and the group's account.
    expect([connOf('7.g1'), sharedOf('7.g1'), connOf('7'), sharedOf('7')]).toEqual(['7', 'g1', '7', undefined])
    expect(groupId('7', 'g1')).toBe('7.g1')
  })

  it('are not shown when the server has them switched off', () => {
    state.groupMailboxes = false
    connect(session({ g1: 'desk@example.org' }))
    expect(state.accounts.map((a) => a.id)).toEqual(['7'])
  })

  it('leave when the session no longer lists them, and come when it does', () => {
    connect(session({ g1: 'desk@example.org' }))
    expect(syncGroups(account('7')!, session({}, 's2'))).toEqual(['desk@example.org'])
    expect(state.accounts.map((a) => a.id)).toEqual(['7'])
    expect(runtimes.has('7.g1')).toBe(false)
    expect(syncGroups(account('7')!, session({ g1: 'desk@example.org', g2: 'sales@example.org' }, 's3'))).toEqual([])
    expect(state.accounts.map((a) => a.id)).toEqual(['7', '7.g1', '7.g2'])
  })

  it('stay out of All mailboxes and of the default sender, and are the sender when open', () => {
    connect(session({ g1: 'desk@example.org' }))
    expect(ownAccounts().map((a) => a.id)).toEqual(['7'])
    expect(isGroup('7.g1')).toBe(true)
    expect(defaultMailbox()).toBe('7')
    state.view = { kind: 'mailbox', account: '7.g1', mailboxId: 'inbox' }
    expect(selectedScope()).toBe('7.g1')
    expect(defaultAccount()).toBe('7.g1')
  })

  it('offer their address in From once, under the group mailbox', () => {
    connect(session({ g1: 'desk@example.org' }))
    // The mail server lists the group's address among the member's own identities too.
    account('7')!.identities = [identity('i1', 'Ann Example', 'ann@example.org'), identity('i2', 'Ann Example', 'desk@example.org')]
    account('7.g1')!.identities = [identity('i9', 'Front desk', 'desk@example.org')]
    expect(allIdentities().map((x) => `${x.acct} ${x.identity.email}`)).toEqual(['7 ann@example.org', '7.g1 desk@example.org'])
  })

  it('name the member who sends in Sender, as Hearth knows her; the person\'s own mail has none', () => {
    connect(session({ g1: 'desk@example.org' }))
    // Her mail identity's name is not what counts: her name in Hearth is.
    account('7')!.identities = [identity('i1', 'Ann at home', 'ann@example.org')]
    setCurrentBoot({ user: { displayName: 'Ann Example', username: 'ann' } } as Boot)
    const desk = identity('i9', 'Front desk', 'desk@example.org')
    expect(senderFor('7')).toBeNull()
    expect(senderFor('7.g1')).toEqual({ name: 'Ann Example', email: 'ann@example.org' })
    const sent = toEmailCreate(emptyDraft('7.g1', desk), desk, 'drafts', {}, senderFor('7.g1'))
    expect(sent.from).toEqual([{ name: 'Front desk', email: 'desk@example.org' }])
    expect(sent.sender).toEqual([{ name: 'Ann Example', email: 'ann@example.org' }])
    const own = identity('i1', 'Ann Example', 'ann@example.org')
    expect(toEmailCreate(emptyDraft('7', own), own, 'drafts', {}, senderFor('7')).sender).toBeUndefined()
    // No name in Hearth: her username, as the server takes it.
    setCurrentBoot({ user: { displayName: '', username: 'ann' } } as Boot)
    expect(senderFor('7.g1')).toEqual({ name: 'ann', email: 'ann@example.org' })
  })

  it('load a group mailbox\'s folders once at a time, and not again once refused', async () => {
    connect(session({ g1: 'desk@example.org' }))
    let loads = 0
    // A load the server refuses reads the session again, which asks for
    // the folders again (client.ts): this must not go round for ever.
    setLoader(async (a) => {
      loads++
      await loadGroups()
      a.error = 'forbidden'
    })
    await loadGroups()
    expect(loads).toBe(1)
    await loadGroups()
    expect(loads).toBe(1)
  })

  it('have a colour of the mailbox colours, the same each time', () => {
    expect(COLOURS).toContain(colourFor('desk@example.org'))
    expect(colourFor('Desk@Example.org')).toBe(colourFor('desk@example.org'))
    // Not its member's own mailbox's colour.
    const plain = colourFor('desk@example.org')
    expect(colourFor('desk@example.org', plain)).not.toBe(plain)
    expect(COLOURS).toContain(colourFor('desk@example.org', plain))
  })
})

describe('a client told of a changed session', () => {
  const respond = (body: unknown) => { globalThis.fetch = (async () => new Response(JSON.stringify(body), { status: 200 })) as typeof fetch }

  it('says so once per change, from the answer\'s sessionState', async () => {
    let told = 0
    const c = new JmapClient(session({}), null, async () => { told++; return true })
    respond({ methodResponses: [], sessionState: 's1' })
    await c.request([])
    expect(told).toBe(0)
    respond({ methodResponses: [], sessionState: 's2' })
    await c.request([])
    await c.request([])
    expect(told).toBe(1)
    c.adopt(session({}, 's2'))
    await c.request([])
    expect(told).toBe(1)
  })

  it('a group mailbox refused and no longer listed is gone; still listed, the refusal is shown', async () => {
    let told = 0
    let listed = false
    const c = new JmapClient(session({ g1: 'desk@example.org' }), 'g1', async () => { told++; return listed })
    respond({ methodResponses: [['error', { type: 'forbidden' }, 'm']], sessionState: 's1' })
    await expect(c.request([['Mailbox/get', { accountId: 'g1' }, 'm']], ['m'])).rejects.toThrow('no longer available')
    expect(told).toBe(1)
    // Still listed after the refresh: an error of the call, not "gone".
    listed = true
    await expect(c.request([['Mailbox/get', { accountId: 'g1' }, 'm']])).rejects.toThrow('forbidden')
    expect(told).toBe(2)
    // Tolerated, it is the call's answer.
    const r = await c.request([['Mailbox/get', { accountId: 'g1' }, 'm']], ['m'])
    expect(r.m.name).toBe('error')
    // The same refusal in the person's own mailbox stays an error of the call.
    const own = new JmapClient(session({}))
    await expect(own.request([['Mailbox/get', { accountId: 'a' }, 'm']])).rejects.toThrow('forbidden')
  })
})
