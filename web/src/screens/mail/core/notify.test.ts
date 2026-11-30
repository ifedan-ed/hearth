import { describe, expect, it } from 'vitest'
import { planNotifications, shouldNotify, type NotifyRules } from './notify'
import type { Email } from './types'

const mail = (over: Partial<Email> = {}): Email => ({
  acct: 'a1', id: 'e1', threadId: 't1', mailboxIds: { inbox: true }, keywords: {}, preview: 'p', hasAttachment: false, size: 1,
  from: [{ name: 'Ann', email: 'ann@y.org' }], to: [{ name: null, email: 'me@x.org' }], subject: 'Hi', receivedAt: '2026-11-23T10:00:00Z', ...over,
})
const rules: NotifyRules = { own: new Set(['me@x.org']), quiet: new Set(['junk', 'trash', 'sent', 'drafts']), inView: null }

describe('which new mail is notified', () => {
  it('new unread mail in the inbox or another folder', () => {
    expect(shouldNotify(mail(), rules)).toBe(true)
    expect(shouldNotify(mail({ mailboxIds: { receipts: true } }), rules)).toBe(true)
  })
  it('not mail I sent, nor mail read elsewhere, nor drafts', () => {
    expect(shouldNotify(mail({ from: [{ name: 'Me', email: 'ME@x.org' }] }), rules)).toBe(false)
    expect(shouldNotify(mail({ keywords: { $seen: true } }), rules)).toBe(false)
    expect(shouldNotify(mail({ keywords: { $draft: true } }), rules)).toBe(false)
  })
  it('not Junk, Trash, Sent or Drafts', () => {
    for (const box of ['junk', 'trash', 'sent', 'drafts']) expect(shouldNotify(mail({ mailboxIds: { [box]: true } }), rules)).toBe(false)
  })
  it('not when the tab is in front showing that folder', () => {
    expect(shouldNotify(mail(), { ...rules, inView: 'inbox' })).toBe(false)
    expect(shouldNotify(mail(), { ...rules, inView: 'archive' })).toBe(true)
  })
  it('one each for a few, one for many', () => {
    expect(planNotifications([])).toBeNull()
    expect(planNotifications([mail(), mail()])!.kind).toBe('each')
    expect(planNotifications([mail(), mail(), mail(), mail()])!.kind).toBe('group')
  })
})
