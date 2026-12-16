import { describe, expect, it } from 'vitest'
import { flagTargets, threadFlagged } from './actions'
import type { Email } from './types'

// A message of a conversation: its id, when it came and its keywords.
const mail = (id: string, minute: number, keywords: Record<string, boolean> = {}): Email => ({
  acct: '1', id, threadId: 't', mailboxIds: { inbox: true }, keywords, from: null, to: null, subject: 'Re: Clinic',
  receivedAt: new Date(Date.UTC(2026, 11, 16, 9, minute)).toISOString(), preview: '', hasAttachment: false, size: 1,
})
const ids = (list: Email[]) => list.map((e) => e.id)

describe('the star of a conversation', () => {
  it('is on when any message is flagged, not only the newest or the first', () => {
    expect(threadFlagged([mail('a', 1), mail('b', 2), mail('c', 3)])).toBe(false)
    expect(threadFlagged([mail('a', 1), mail('b', 2), mail('c', 3, { $flagged: true })])).toBe(true)
    expect(threadFlagged([mail('a', 1), mail('b', 2, { $flagged: true }), mail('c', 3)])).toBe(true)
    expect(threadFlagged([mail('a', 1, { $flagged: true }), mail('b', 2)])).toBe(true)
  })
  it('Star flags the newest message, whatever order the list is in', () => {
    expect(ids(flagTargets([mail('a', 1), mail('c', 9), mail('b', 5)], true))).toEqual(['c'])
  })
  it('Star skips a draft being written, unless only drafts are left', () => {
    expect(ids(flagTargets([mail('a', 1), mail('d', 9, { $draft: true })], true))).toEqual(['a'])
    expect(ids(flagTargets([mail('d', 9, { $draft: true })], true))).toEqual(['d'])
  })
  it('Star changes nothing on a conversation starred already', () => {
    expect(flagTargets([mail('a', 1, { $flagged: true }), mail('b', 2)], true)).toEqual([])
  })
  it('Unstar takes the flag off every flagged message', () => {
    const list = [mail('a', 1, { $flagged: true }), mail('b', 2), mail('c', 3, { $flagged: true })]
    expect(ids(flagTargets(list, false))).toEqual(['a', 'c'])
    expect(flagTargets([mail('a', 1)], false)).toEqual([])
  })
})
