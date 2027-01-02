import { describe, expect, it } from 'vitest'
import { displayName, hueOf, initials, isEmail, namesOf, parseAddressList } from './address'
import { baseSubject, fileSize, shortDate } from './format'
import { reciprocalRankFusion, strongHits } from './merge'
import { orderMailboxes, mailboxLabel } from './mailboxes'
import { bucketOf } from './groups'
import { attachCap, attachedBytes, chooseMode, limitBroken } from './attachments'
import { linkedIds } from './linked'
import type { Mailbox } from './types'

describe('addresses', () => {
  it('parses typed and pasted lists', () => {
    const { addresses, rest } = parseAddressList('ann@x.org, "Bob B" <bob@y.org>; not an address, carl@z.org')
    expect(addresses).toEqual([
      { name: null, email: 'ann@x.org' },
      { name: 'Bob B', email: 'bob@y.org' },
      { name: null, email: 'carl@z.org' },
    ])
    expect(rest).toBe('not an address')
  })
  it('takes a pasted column', () => {
    expect(parseAddressList('ann@x.org\r\nBob <bob@y.org>\ncarl@z.org\n')).toEqual({ rest: '', addresses: [
      { name: null, email: 'ann@x.org' }, { name: 'Bob', email: 'bob@y.org' }, { name: null, email: 'carl@z.org' }] })
  })
  it('keeps commas inside quoted names', () => {
    expect(parseAddressList('"Smith, Ann" <ann@x.org>').addresses).toEqual([{ name: 'Smith, Ann', email: 'ann@x.org' }])
  })
  it('validates addresses', () => {
    expect(isEmail('a@b.co')).toBe(true)
    expect(isEmail('a@b')).toBe(false)
    expect(isEmail('a b@c.de')).toBe(false)
  })
  it('formats names', () => {
    expect(displayName({ name: '"Ann"', email: 'a@x.org' })).toBe('Ann')
    expect(displayName({ name: null, email: 'a@x.org' })).toBe('a@x.org')
    expect(namesOf([{ name: 'Ann Smith', email: 'a@x' }, { name: 'Bob', email: 'b@x' }, { name: 'Cy', email: 'c@x' }])).toBe('Ann, Bob +1')
    expect(initials({ name: 'Ada Nwosu', email: 'a@x' })).toBe('AN')
    expect(initials({ name: null, email: 'zed@x.org' })).toBe('Z')
  })
  it('gives a stable hue per address, case-insensitive', () => {
    expect(hueOf('Ann@X.org')).toBe(hueOf('ann@x.org'))
    expect(hueOf('a@x.org')).toBeGreaterThanOrEqual(0)
    expect(hueOf('a@x.org')).toBeLessThan(360)
  })
})

describe('formatting', () => {
  it('strips reply prefixes', () => {
    expect(baseSubject('Re: RE: Fwd: Hello')).toBe('Hello')
    expect(baseSubject('AW: Status')).toBe('Status')
    expect(baseSubject(null)).toBe('')
  })
  it('sizes', () => {
    expect(fileSize(512)).toBe('512 B')
    expect(fileSize(1536)).toBe('1.5 KB')
    expect(fileSize(12 * 1024 * 1024)).toBe('12 MB')
  })
  it('short dates by distance', () => {
    const now = new Date(2026, 10, 22, 15, 0)
    expect(shortDate(new Date(2026, 10, 22, 9, 5).toISOString(), now)).toMatch(/09|9/)
    expect(shortDate(new Date(2025, 1, 2).toISOString(), now)).toMatch(/2025/)
  })
  it('buckets', () => {
    const now = new Date(2026, 10, 22, 15, 0)
    expect(bucketOf(new Date(2026, 10, 22, 1).toISOString(), now)).toBe('Today')
    expect(bucketOf(new Date(2026, 10, 21, 23).toISOString(), now)).toBe('Yesterday')
    expect(bucketOf(new Date(2026, 10, 18).toISOString(), now)).toBe('This week')
    expect(bucketOf(new Date(2026, 10, 2).toISOString(), now)).toBe('This month')
    expect(bucketOf(new Date(2026, 5, 2).toISOString(), now)).toBe('Earlier')
  })
})

describe('search merge', () => {
  it('ranks mail found by both searches first', () => {
    const merged = reciprocalRankFusion(['a', 'b', 'c'], ['c', 'd'])
    expect(merged[0].id).toBe('c')
    expect(merged[0].via).toEqual({ text: true, meaning: true })
    expect(merged.map((m) => m.id).sort()).toEqual(['a', 'b', 'c', 'd'])
    expect(merged.find((m) => m.id === 'd')!.via).toEqual({ text: false, meaning: true })
  })
  it('ignores duplicates within one list', () => {
    const merged = reciprocalRankFusion(['a', 'a'], [])
    expect(merged).toHaveLength(1)
    expect(merged[0].score).toBeCloseTo(1 / 61)
  })
  it('drops the weak tail of meaning hits but keeps a minimum', () => {
    const hits = [0.52, 0.49, 0.417, 0.416, 0.41].map((score, i) => ({ id: String(i), score }))
    expect(strongHits(hits).map((h) => h.id)).toEqual(['0', '1', '2'])
    expect(strongHits(hits, 0.2).length).toBe(5)
    expect(strongHits([])).toEqual([])
  })
})

describe('mailboxes', () => {
  const mb = (id: string, name: string, role: string | null, parentId: string | null = null, sortOrder = 0): Mailbox =>
    ({ id, name, role, parentId, sortOrder, totalEmails: 0, unreadEmails: 0, totalThreads: 0, unreadThreads: 0 })
  it('orders role folders first, then a tree', () => {
    const order = orderMailboxes([
      mb('t', 'Deleted Items', 'trash'), mb('w', 'Work', null), mb('i', 'INBOX', 'inbox'),
      mb('p', 'Projects', null, 'w'), mb('s', 'Sent Items', 'sent'), mb('a', 'Alpha', null),
    ])
    expect(order.map((n) => `${n.mailbox.id}${n.depth}`)).toEqual(['i0', 's0', 't0', 'a0', 'w0', 'p1'])
  })
  it('labels role folders the same everywhere', () => {
    expect(mailboxLabel(mb('t', 'Deleted Items', 'trash'))).toBe('Trash')
    expect(mailboxLabel(mb('x', 'Receipts', null))).toBe('Receipts')
  })
})

describe('attach or link', () => {
  const mb = 1024 * 1024
  const limits = (perMessage: number, upload = Infinity, wire = Infinity) => ({ perMessage, upload, wire })
  const ready = (size: number) => ({ key: 'a', name: 'a', type: 'x', size, mode: 'attach' as const, state: 'ready' as const })
  it('links files over the threshold', () => {
    expect(chooseMode(12 * mb, [], 10 * mb, limits(50 * mb))).toBe('link')
    expect(chooseMode(2 * mb, [], 10 * mb, limits(50 * mb))).toBe('attach')
  })
  it('links when attaching would exceed the per-message limit (decoded size)', () => {
    expect(chooseMode(9 * mb, [ready(45 * mb)], 10 * mb, limits(50 * mb))).toBe('link')
    expect(chooseMode(5 * mb, [ready(45 * mb)], 10 * mb, limits(50 * mb))).toBe('attach')
  })
  it('respects the upload limit and the SMTP SIZE on the wire', () => {
    expect(limitBroken(130 * mb, [], limits(500 * mb, 120 * mb))).toBe(120 * mb)
    // 30 MB of attachments is about 41 MB in base64: over a 40 MB SIZE.
    expect(limitBroken(30 * mb, [], limits(50 * mb, Infinity, 40 * mb))).not.toBeNull()
    expect(limitBroken(20 * mb, [], limits(50 * mb, Infinity, 40 * mb))).toBeNull()
  })
  it('files waiting as too big do not count as attached', () => {
    const waiting = { ...ready(80 * mb), state: 'tooBig' as const }
    expect(attachedBytes([waiting, ready(1 * mb)])).toBe(1 * mb)
    expect(attachCap(limits(50 * mb, 120 * mb))).toBe(50 * mb)
  })
})

import { withLocalRoles } from './mailboxes'

describe('folders on servers without the Snoozed and Scheduled roles', () => {
  const box = (id: string, name: string, role: string | null = null, parentId: string | null = null) => ({ id, name, role, parentId, sortOrder: 0, totalEmails: 0, unreadEmails: 0, totalThreads: 0, unreadThreads: 0 })
  it('a top-level folder of that name takes the role, in the app only', () => {
    const out = withLocalRoles([box('a', 'Inbox', 'inbox'), box('b', 'Snoozed'), box('c', 'Scheduled', null, 'x')])
    expect(out.map((m) => m.role)).toEqual(['inbox', 'snoozed', null])
  })
  it('one under the Inbox takes it where there is none at the top', () => {
    const inbox = box('a', 'Inbox', 'inbox')
    expect(withLocalRoles([inbox, box('b', 'Snoozed', null, 'a')]).map((m) => m.role)).toEqual(['inbox', 'snoozed'])
    expect(withLocalRoles([inbox, box('b', 'Snoozed', null, 'a'), box('c', 'Snoozed')]).map((m) => m.role)).toEqual(['inbox', null, 'snoozed'])
  })
  it('a real role is never overridden', () => {
    expect(withLocalRoles([box('a', 'Snoozed'), box('b', 'Later', 'snoozed')]).map((m) => m.role)).toEqual([null, 'snoozed'])
  })
})

describe('links to Hearth files', () => {
  it('finds internal links on this Hearth once each, nothing else', () => {
    const html = '<p><a href="https://cloud.example.org/files/id/42">plan</a> https://cloud.example.org/files/id/42 and https://cloud.example.org/files/id/7</p>' +
      '<p>https://other.example.org/files/id/9 https://cloud.example.org/s/abc https://cloud.example.org/files/id/x https://cloudXexample.org/files/id/5</p>'
    expect(linkedIds(html, 'https://cloud.example.org')).toEqual([42, 7])
    expect(linkedIds('<p>no links</p>', 'https://cloud.example.org')).toEqual([])
  })
})
