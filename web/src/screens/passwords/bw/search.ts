// Search over the unlocked vault, in memory: every word typed must appear
// in the item's name, user name, web addresses, notes, card or identity
// (case and accents ignored). Nothing is sent anywhere.
import type { Item } from './model'

const fold = (s: string) => s.normalize('NFD').replace(/\p{Diacritic}/gu, '').toLowerCase()

function haystack(it: Item): string {
  const parts = [it.name, it.notes]
  if (it.login) parts.push(it.login.username, ...it.login.uris.map((u) => u.uri))
  if (it.card) parts.push(it.card.cardholderName, it.card.brand, it.card.number.slice(-4))
  if (it.identity) parts.push(...Object.values(it.identity))
  for (const f of it.fields) if (f.type !== 1) parts.push(f.name, f.value)
  return fold(parts.join('\n'))
}

// search keeps the items matching every word, the best first: a name that
// starts with the term, then a name that holds it, then the rest.
export function search(items: Item[], term: string): Item[] {
  const words = fold(term).split(/\s+/).filter(Boolean)
  if (!words.length) return items
  const q = fold(term.trim())
  const scored: [number, Item][] = []
  for (const it of items) {
    const h = haystack(it)
    if (!words.every((w) => h.includes(w))) continue
    const n = fold(it.name)
    scored.push([n.startsWith(q) ? 0 : n.includes(q) ? 1 : 2, it])
  }
  return scored.sort((a, b) => a[0] - b[0]).map((x) => x[1])
}
