// Words the Mail flow screens share: a time as people read it, and a list
// of addresses in one line.

/** A day and time ("26 Dec 2026, 14:05"), in the person's own way. */
export function when(at: string) {
  return new Date(at).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' })
}

/** The first address, and how many more there are. */
export function firstOf(addresses: string[]) {
  return addresses.length > 1 ? `${addresses[0]} and ${addresses.length - 1} more` : addresses[0] ?? ''
}

/** The day `date` (as a date field holds it), from its first moment to the next day's, where the person is. */
export function dayOf(date: string): { from: string; until: string } {
  const [y, m, d] = date.split('-').map(Number)
  return { from: new Date(y!, m! - 1, d!).toISOString(), until: new Date(y!, m! - 1, d! + 1).toISOString() }
}

/** Today as a date field holds it. */
export function today(now = new Date()) {
  const two = (n: number) => String(n).padStart(2, '0')
  return `${now.getFullYear()}-${two(now.getMonth() + 1)}-${two(now.getDate())}`
}
