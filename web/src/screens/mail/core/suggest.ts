/**
 * Recipient suggestions: the server's (the directory, Hearth Contacts,
 * Other contacts, in that order), then people seen in mail
 * already loaded on this page (so a frequent correspondent who is not a
 * contact still comes up). Pure ranking lives here for tests.
 */
import type { EmailAddress } from './types'
import { emails } from './state'

/** The server's kind (person, group: the organisation; contact: in Contacts; other: Other contacts, written to before), or recent: mail on this page. */
export interface Suggestion { name: string, email: string, source: 'person' | 'group' | 'contact' | 'other' | 'recent' }

/** People in loaded mail matching the term, most recent first. */
export function recentPeople(term: string, limit = 5): Suggestion[] {
  const needle = term.trim().toLowerCase()
  if (!needle) return []
  const seen = new Map<string, { a: EmailAddress, at: number }>()
  for (const e of emails.values()) {
    const at = Date.parse(e.receivedAt)
    for (const a of [...(e.from ?? []), ...(e.to ?? [])]) {
      const key = a.email.toLowerCase()
      if (!key.includes(needle) && !(a.name ?? '').toLowerCase().includes(needle)) continue
      const prev = seen.get(key)
      if (!prev || prev.at < at) seen.set(key, { a, at })
    }
  }
  return [...seen.values()].sort((x, y) => y.at - x.at).slice(0, limit)
    .map(({ a }) => ({ name: a.name ?? '', email: a.email, source: 'recent' as const }))
}

/** Contacts first (the server's order: the directory, Contacts, Other contacts), then recent people not already listed, without already chosen addresses. */
export function mergeSuggestions(contacts: Suggestion[], recent: Suggestion[], chosen: string[], limit = 8): Suggestion[] {
  const skip = new Set(chosen.map((c) => c.toLowerCase()))
  const out: Suggestion[] = []
  for (const s of [...contacts, ...recent]) {
    const key = s.email.toLowerCase()
    if (skip.has(key)) continue
    skip.add(key)
    out.push(s)
    if (out.length >= limit) break
  }
  return out
}
