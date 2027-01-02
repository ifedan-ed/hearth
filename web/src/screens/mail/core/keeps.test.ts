import { beforeEach, describe, expect, it, vi } from 'vitest'
import * as nc from './api'
import { boot } from './accounts'
import { emptyDraft } from './compose'
import { MethodError } from './errors'
import { saveDraft, send, sendLater } from './outgoing'
import { emails, newAccount, runtimes, state, threads, type Runtime } from './state'
import { destroyThreads, listFrom, moveThreads, refreshAccount, reloadList, runSearch } from './store'
import type { AccountInfo } from './api'
import type { Email, Invocation, Mailbox } from './types'

// What the mail screen asks the server to do, answered by a stand-in
// client: these are the changes that lose or strand mail when they name
// one message too many.

const info: AccountInfo = { id: 1, kind: 'jmap', auth: 'password', server: 'https://mail.example.org', username: 'ann@example.org', error: '', needsSignIn: false, colour: 'blue', native: true }
const box = (id: string, role: string): Mailbox => ({ id, name: role, role, parentId: null, sortOrder: 0, totalEmails: 0, unreadEmails: 0, totalThreads: 0, unreadThreads: 0 })
type Answer = (calls: Invocation[]) => Record<string, { name: string, args: Record<string, unknown> }>
let asked: Invocation[][] = []

/** One connected mailbox whose server answers with `answer`. */
function connect(answer: Answer) {
  asked = []
  state.accounts = [{ ...newAccount(info), connected: true, identities: [{ id: 'i1', name: 'Ann', email: 'ann@example.org', replyTo: null }],
    mailboxes: [box('in', 'inbox'), box('se', 'sent'), box('tr', 'trash'), box('ar', 'archive'), box('dr', 'drafts'), box('sc', 'scheduled')] }]
  runtimes.set('1', { client: { accountId: 'a', request: async (calls: Invocation[]) => { asked.push(calls); return answer(calls) } }, emailState: null } as unknown as Runtime)
}
const ok: Answer = (calls) => Object.fromEntries(calls.map(([name, , id]) => [id, { name, args: { created: {}, list: [] } }]))

/** Put a conversation into the cache: message id to the folders it is in. */
function conversation(thread: string, messages: Record<string, string[]>) {
  const refs = Object.entries(messages).map(([id, folders]) => {
    emails.set(`1:${id}`, { acct: '1', id, threadId: thread, mailboxIds: Object.fromEntries(folders.map((f) => [f, true])), keywords: { $seen: true }, from: null, to: null,
      subject: 'Clinic', receivedAt: '2026-12-25T00:00:00Z', preview: '', hasAttachment: false, size: 1 } as Email)
    return `1:${id}`
  })
  threads.set(`1:${thread}`, refs)
}
const change = () => asked.flat().find(([name]) => name === 'Email/set')![1] as { update?: Record<string, unknown>, destroy?: string[] }

describe('a conversation over several folders', () => {
  beforeEach(() => { emails.clear(); threads.clear(); state.list = []; state.selectedThread = null })

  it('deleted for good from Trash loses only what is in Trash', async () => {
    connect(ok)
    conversation('t', { old: ['tr'], reply: ['in'], mine: ['se'] })
    state.view = { kind: 'mailbox', account: '1', mailboxId: 'tr' }
    await destroyThreads(['1:t'])
    expect(change().destroy).toEqual(['old'])
  })

  it('moved out of the Inbox leaves the Sent copies alone', async () => {
    connect(ok)
    conversation('t', { theirs: ['in'], mine: ['se'] })
    state.view = { kind: 'mailbox', account: '1', mailboxId: 'in' }
    await moveThreads(['1:t'], 'tr')
    expect(change().update).toEqual({ theirs: { 'mailboxIds/tr': true, 'mailboxIds/in': null } })
    expect(emails.get('1:mine')!.mailboxIds).toEqual({ se: true })
  })

  it('moved from a search result goes whole', async () => {
    connect(ok)
    conversation('t', { theirs: ['in'], mine: ['se'] })
    state.view = { kind: 'search', query: 'clinic', scope: 'all' }
    await moveThreads(['1:t'], 'ar')
    expect(Object.keys(change().update!)).toEqual(['theirs', 'mine'])
  })
})

describe('a reply that joins the open conversation', () => {
  it('has its text without the conversation being opened again', async () => {
    emails.clear(); threads.clear()
    connect((calls) => Object.fromEntries(calls.map(([name, args, id]) => {
      if (id === 'm') return [id, { name, args: { list: state.accounts[0]!.mailboxes } }]
      if (id === 'c') return [id, { name, args: { created: ['mine'], updated: [], destroyed: [], newState: 's2' } }]
      if (id === 'n') return [id, { name, args: { list: [{ id: 'mine', threadId: 't', mailboxIds: { se: true }, keywords: { $seen: true } }] } }]
      if (id === 'b') return [id, { name, args: { list: (args.ids as string[]).map((m) => ({ id: m, threadId: 't', bodyValues: { 1: { value: 'Thank you' } } })) } }]
      return [id, { name, args: { list: [], ids: [], total: 0 } }]
    })))
    conversation('t', { theirs: ['in'] })
    emails.set('1:theirs', { ...emails.get('1:theirs')!, bodyValues: {} })
    runtimes.get('1')!.emailState = 's1'
    state.view = null
    state.selectedThread = '1:t'
    await refreshAccount('1')
    expect(emails.get('1:mine')!.bodyValues).toEqual({ 1: { value: 'Thank you' } })
    expect(asked.flat().filter(([, , id]) => id === 'b').map(([, args]) => args.ids)).toEqual([['mine']])
    state.selectedThread = null
  })
})

describe('a message the server would not send', () => {
  const draft = () => ({ ...emptyDraft('1', null), to: [{ name: null, email: 'bob@example.net' }], subject: 'Hi', savedId: 'd1', savedAccount: '1' })

  it('stays one draft: the copy made for sending is the one saved over next', async () => {
    connect(() => ({ e: { name: 'Email/set', args: { created: { draft: { id: 'd2' } }, destroyed: ['d1'] } },
      s: { name: 'EmailSubmission/set', args: { notCreated: { sub: { type: 'overQuota', description: 'Daily sending limit reached' } } } } }))
    const d = draft()
    await expect(send(d, null)).rejects.toThrow('Daily sending limit')
    expect([d.savedId, d.savedAccount]).toEqual(['d2', '1'])
  })

  it('is not left in Scheduled with nothing to send it', async () => {
    connect(() => ({ s: { name: 'Email/set', args: { created: { d: { id: 's2' } }, destroyed: ['d1'] } } }))
    vi.spyOn(nc, 'addSendLater').mockRejectedValue(new Error('Choose a time in the future, within a year'))
    const d = draft()
    await expect(sendLater(d, null, new Date(), null)).rejects.toThrow('Choose a time')
    expect([d.savedId, d.savedAccount, d.unsaved]).toEqual(['s2', '1', true])
  })
})

describe('a saved draft', () => {
  const draft = () => ({ ...emptyDraft('1', null), to: [{ name: null, email: 'bob@example.net' }], subject: 'Hi', savedId: 'd1', savedAccount: '1' })
  const destroyed = () => asked.flat().flatMap(([name, args]) => (name === 'Email/set' ? (args.destroy as string[] | undefined) ?? [] : []))
  const refused = { type: 'forbidden', description: 'The mailbox is full' }

  it('stays when the next save, or the send, is refused', async () => {
    connect((calls) => Object.fromEntries(calls.map(([name, , id]) => [id, { name, args: { notCreated: { d: refused, draft: refused, sub: refused } } }])))
    await expect(saveDraft(draft())).rejects.toThrow('mailbox is full')
    await expect(send(draft(), null)).rejects.toThrow('mailbox is full')
    await expect(sendLater(draft(), null, new Date(), null)).rejects.toThrow('mailbox is full')
    expect(destroyed()).toEqual([])
  })

  it('goes once the new one is there, after it was asked for', async () => {
    connect(() => ({ s: { name: 'Email/set', args: { created: { d: { id: 'd2' } }, destroyed: ['d1'] } } }))
    expect(await saveDraft(draft())).toEqual({ id: 'd2', acct: '1' })
    expect(asked.map(([[, args]]) => Object.keys(args).filter((k) => k !== 'accountId'))).toEqual([['create'], ['destroy']])
    expect(destroyed()).toEqual(['d1'])
  })
})

describe('a reminder on a message sent from an IMAP mailbox', () => {
  it('has its Message-ID, as it gets another id in Sent', async () => {
    connect(() => ({ e: { name: 'Email/set', args: { created: { draft: { id: 'd2', messageId: ['m@example.org'] } } } },
      s: { name: 'EmailSubmission/set', args: { created: { sub: { id: 's1' } } } } }))
    const sent = await send({ ...emptyDraft('1', null), to: [{ name: null, email: 'bob@example.net' }] }, null)
    expect(sent).toEqual({ emailId: 'd2', submissionId: 's1', messageId: 'm@example.org' })
  })
})

describe('starting', () => {
  it('reads a mailbox again whose server was too slow for the page', async () => {
    runtimes.clear()
    vi.spyOn(nc, 'fetchAccounts').mockResolvedValue([info])
    const session = vi.spyOn(nc, 'fetchSession').mockRejectedValue(new Error('still slow'))
    await boot({ accounts: [info], sessions: {}, firstScreens: {}, view: '', semantic: false, semanticAvailable: false, linkThreshold: 1, imap: false, google: false, microsoft: false,
      plain: false, signatures: [], composeFont: 'sans', composeSize: 11 }, new URLSearchParams())
    await vi.waitFor(() => expect(session).toHaveBeenCalledWith('1'))
  })
})

describe('a list with more messages than the server gives at once', () => {
  it('is read in parts', async () => {
    const ids = Array.from({ length: 700 }, (_, i) => `m${i}`)
    connect((calls) => {
      const out: ReturnType<Answer> = {}
      for (const [name, args, id] of calls) {
        const want = args.ids as string[] | undefined
        const many = id === 'e' && !want ? ids : want ?? []
        if (many.length > 500) throw new MethodError('requestTooLarge')
        if (name === 'Email/query') out[id] = { name, args: { ids: ['m0'], total: 1 } }
        else if (name === 'Thread/get') out[id] = { name, args: { list: [{ id: 't', emailIds: ids }] } }
        else out[id] = { name, args: { state: 's', list: many.map((m) => ({ id: m, threadId: 't' })) } }
      }
      return out
    })
    const r = await listFrom('1', { inMailbox: 'in' }, 0, 50)
    expect((r.e.args.list as unknown[]).length).toBe(700)
  })
})

describe('several mailboxes together', () => {
  // Two mailboxes, whose servers answer when their promise does.
  const two = (answers: Record<string, Promise<void>>) => {
    emails.clear(); threads.clear()
    state.accounts = ['1', '2'].map((id) => ({ ...newAccount({ ...info, id: Number(id) }), connected: true, mailboxes: [box('in', 'inbox')] }))
    for (const id of ['1', '2']) {
      runtimes.set(id, { client: { accountId: 'a', request: async () => {
        await answers[id]
        const email = { id: `m${id}`, threadId: 't', mailboxIds: { in: true }, keywords: {}, receivedAt: `2026-12-25T00:00:0${id}Z` }
        return { q: { name: '', args: { ids: [email.id], total: 1 } }, s: { name: '', args: { ids: [] } }, t: { name: '', args: { list: [{ id: 't', emailIds: [email.id] }] } }, e: { name: '', args: { list: [email] } } }
      } }, emailState: 's' } as unknown as Runtime)
    }
  }

  it('show the news of each, though another was asked after it', async () => {
    let answer = () => {}
    two({ 1: new Promise((done) => { answer = done }) })
    state.view = { kind: 'unified', role: 'inbox' }
    state.page = 1
    const slow = reloadList(true, '1')
    await reloadList(true, '2')
    expect(state.list).toEqual(['2:m2'])
    answer()
    await slow
    expect(state.list).toEqual(['2:m2', '1:m1'])
  })

  it('say when one could not be searched, above what the others had', async () => {
    const down = Promise.reject(new Error('The mailbox does not answer'))
    down.catch(() => {})
    two({ 1: down })
    state.view = null
    await runSearch('clinic')
    expect(state.list).toEqual(['2:m2'])
    expect(state.listError).toBe('The mailbox does not answer')
  })
})
