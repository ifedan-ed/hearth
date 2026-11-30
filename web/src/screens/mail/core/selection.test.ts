import { beforeEach, describe, expect, it } from 'vitest'
import { defaultAccount, defaultMailbox } from './composer'
import { newAccount, state } from './state'
import { selectedScope } from './store'
import type { AccountInfo } from './api'

const info = (id: number, native = false): AccountInfo => ({
  id, kind: 'jmap', auth: 'password', server: 'https://mail.example.org', username: `u${id}@example.org`, error: '', needsSignIn: false, colour: 'blue', native,
})
const live = (i: AccountInfo) => ({ ...newAccount(i), connected: true })

describe('which mailbox', () => {
  beforeEach(() => {
    state.view = null
    state.accounts = []
  })
  it('follows the view: one mailbox, Starred of one, or all', () => {
    state.accounts = [live(info(1)), live(info(2))]
    expect(selectedScope({ kind: 'mailbox', account: '2', mailboxId: 'x' })).toBe('2')
    expect(selectedScope({ kind: 'unified', role: 'starred', account: '1' })).toBe('1')
    expect(selectedScope({ kind: 'unified', role: 'inbox' })).toBe('all')
    expect(selectedScope({ kind: 'search', query: 'q', scope: 'all' })).toBe('all')
    expect(selectedScope({ kind: 'search', query: 'q', scope: '1' })).toBe('1')
  })
  it('new mail: the selected mailbox, else the native one, else the first', () => {
    state.accounts = [live(info(1)), live(info(2, true)), live(info(3))]
    expect(defaultMailbox()).toBe('2')
    state.view = { kind: 'unified', role: 'inbox' }
    expect(defaultAccount()).toBe('2')
    state.view = { kind: 'mailbox', account: '3', mailboxId: 'x' }
    expect(defaultAccount()).toBe('3')
    // No native mailbox (no Hearth Mail on this server): the first.
    state.accounts = [live(info(1)), live(info(3))]
    state.view = { kind: 'unified', role: 'inbox' }
    expect(defaultAccount()).toBe('1')
    // A native mailbox that is signed out is passed over.
    state.accounts = [{ ...newAccount(info(2, true)), connected: false }, live(info(4))]
    expect(defaultAccount()).toBe('4')
  })
})
