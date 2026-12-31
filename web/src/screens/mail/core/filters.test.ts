import { describe, expect, it } from 'vitest'
import { applyToInbox, saveVacation } from './filters'
import { newAccount, runtimes, state, type Runtime } from './state'
import type { AccountInfo } from './api'
import type { Invocation, Mailbox } from './types'

const info: AccountInfo = { id: 1, kind: 'jmap', auth: 'password', server: 'https://mail.example.org', username: 'ann@example.org', error: '', needsSignIn: false, colour: 'blue', native: true }
const box = (id: string, role: string): Mailbox => ({ id, name: role, role, parentId: null, sortOrder: 0, totalEmails: 0, unreadEmails: 0, totalThreads: 0, unreadThreads: 0 })

describe('out of office', () => {
  it('keeps a script of the person\'s own running', async () => {
    // As the mail server does it (RFC 9661 and RFC 8621, 8): one script is
    // active, and out of office is one of them.
    const scripts = [{ id: 's1', name: 'mine', blobId: 'b1', isActive: true }]
    const only = (id: string) => scripts.forEach((s) => { s.isActive = s.id === id })
    let sent = ''
    const request = async (calls: Invocation[]) => {
      const out: Record<string, { name: string, args: Record<string, unknown> }> = {}
      for (const [name, , id] of calls) {
        out[id] = { name, args: {} }
        if (name === 'SieveScript/get') out[id].args.list = structuredClone(scripts)
        if (name === 'VacationResponse/get') out[id].args.list = [{ isEnabled: scripts.some((s) => s.name === 'vacation' && s.isActive) }]
        if (name === 'VacationResponse/set') {
          scripts.push({ id: 'v', name: 'vacation', blobId: 'b2', isActive: false })
          only('v')
        }
      }
      return out
    }
    state.accounts = [{ ...newAccount(info), connected: true, mailboxes: [box('in', 'inbox')] }]
    const upload = async (b: Blob) => { sent = await b.text(); return { blobId: 'b3' } }
    runtimes.set('1', { client: { accountId: 'a', request, upload, supports: () => true }, emailState: null } as unknown as Runtime)
    await saveVacation('1', { isEnabled: true, fromDate: null, toDate: null, subject: null, textBody: 'Away' })
    expect(sent).toContain('include :personal "vacation";')
    expect(sent).toContain('include :personal "mine";')
  })
})

describe('a new rule on the mail already in the Inbox', () => {
  it('moves all of it, and only what the rule itself would move', async () => {
    // The server finds a word in a sender's name as well as in the address.
    let inbox = Array.from({ length: 700 }, (_, i) => ({ id: `m${i}`, from: [i % 7 ? { name: null, email: `news${i}@bank.example` } : { name: 'Blood Bank', email: `ward${i}@hospital.example` }] }))
    const kept = inbox.filter((m) => m.from[0].name).length
    const request = async (calls: Invocation[]) => {
      const out: Record<string, { name: string, args: Record<string, unknown> }> = {}
      for (const [name, args, id] of calls) {
        if (name === 'Email/set') inbox = inbox.filter((m) => !(m.id in (args.update as object)))
        const at = (args.position as number) ?? 0
        if (name === 'Email/query') out.g = { name: 'Email/get', args: { list: inbox.slice(at, at + (args.limit as number)) } }
        else if (id !== 'g') out[id] = { name, args: {} }
      }
      return out
    }
    state.accounts = [{ ...newAccount(info), connected: true, mailboxes: [box('in', 'inbox'), box('fo', '')] }]
    runtimes.set('1', { client: { accountId: 'a', request, supports: () => false }, emailState: null } as unknown as Runtime)
    const rule = { field: 'from' as const, value: 'Bank', folderId: 'fo', folderName: 'Money', markRead: false }
    expect(await applyToInbox('1', rule)).toBe(700 - kept)
    expect(inbox).toHaveLength(kept)
  })
})
