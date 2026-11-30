import { describe, expect, it } from 'vitest'
import { mergeSuggestions, recentPeople } from './suggest'
import { emails } from './state'

describe('recipient suggestions', () => {
  it('puts contacts first, drops chosen and duplicate addresses', () => {
    const contacts = [{ name: 'Ann', email: 'ann@x.org', source: 'contacts' as const }]
    const recent = [
      { name: 'Ann S', email: 'ANN@x.org', source: 'recent' as const },
      { name: 'Annette', email: 'annette@y.org', source: 'recent' as const },
      { name: 'Anna', email: 'anna@z.org', source: 'recent' as const },
    ]
    expect(mergeSuggestions(contacts, recent, ['anna@z.org']).map((s) => s.email)).toEqual(['ann@x.org', 'annette@y.org'])
  })
  it('finds people in loaded mail, newest first', () => {
    emails.clear()
    const base = { acct: 'a1', threadId: 't', mailboxIds: {}, keywords: {}, subject: '', preview: '', hasAttachment: false, size: 0, to: [] }
    emails.set('a1:1', { ...base, id: '1', from: [{ name: 'Kemi Old', email: 'kemi@x.org' }], receivedAt: '2026-01-01T00:00:00Z' })
    emails.set('a1:2', { ...base, id: '2', from: [{ name: 'Kemi A', email: 'kemi@x.org' }], receivedAt: '2026-06-01T00:00:00Z' })
    emails.set('a1:3', { ...base, id: '3', from: [{ name: 'Bola', email: 'bola@x.org' }], receivedAt: '2026-07-01T00:00:00Z' })
    expect(recentPeople('kem')).toEqual([{ name: 'Kemi A', email: 'kemi@x.org', source: 'recent' }])
    expect(recentPeople('')).toEqual([])
  })
})
