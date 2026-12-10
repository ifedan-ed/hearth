import { beforeEach, describe, expect, it } from 'vitest'
import { isDraft } from './open'
import { emails, newAccount, state } from './state'
import { mergeEmail } from './store'
import type { AccountInfo } from './api'
import type { Email, Mailbox } from './types'

const info: AccountInfo = { id: 1, kind: 'jmap', auth: 'password', server: 'https://mail.example.org', username: 'u@example.org', error: '', needsSignIn: false, colour: 'blue', native: false }
const box = (id: string, role: string): Mailbox => ({ id, name: role, role, parentId: null, sortOrder: 0, totalEmails: 0, unreadEmails: 0, totalThreads: 0, unreadThreads: 0 })
// An email as the mail server lists it; a message with no words comes without a preview.
const listed = (id: string, mailbox: string, more: Record<string, unknown> = {}) => ({
  id, threadId: `t${id}`, mailboxIds: { [mailbox]: true }, keywords: { $draft: true }, from: null, to: null, subject: 's',
  receivedAt: '2026-12-10T00:00:00Z', hasAttachment: false, size: 1, ...more,
}) as unknown as Email

describe('opening a message', () => {
  beforeEach(() => {
    state.accounts = [{ ...newAccount(info), connected: true, mailboxes: [box('d', 'drafts'), box('s', 'scheduled'), box('i', 'inbox')] }]
  })
  it('a message with no words has an empty preview, never a missing one', () => {
    mergeEmail('1', listed('a', 'd'))
    expect(emails.get('1:a')?.preview).toBe('')
    // A preview already known stays when a copy without one arrives, and a new one replaces it.
    mergeEmail('1', listed('b', 'i', { preview: 'Hello' }))
    mergeEmail('1', listed('b', 'i'))
    expect(emails.get('1:b')?.preview).toBe('Hello')
    mergeEmail('1', listed('b', 'i', { preview: 'Hello again' }))
    expect(emails.get('1:b')?.preview).toBe('Hello again')
  })
  it('a draft is what lies in Drafts: a scheduled message carries $draft and is read', () => {
    expect(isDraft({ ...listed('a', 'd'), acct: '1' })).toBe(true)
    expect(isDraft({ ...listed('b', 's'), acct: '1' })).toBe(false)
    expect(isDraft({ ...listed('c', 'i', { keywords: {} }), acct: '1' })).toBe(false)
  })
})
