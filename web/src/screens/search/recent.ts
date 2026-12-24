// The searches made last, kept in this browser only, for this account:
// they never go to the server. The header's box offers them before one
// types, with a way to clear them.
const MOST = 6
const nameOf = (user: number) => `hearth.search.recent.${user}`

export function recentSearches(user: number): string[] {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(nameOf(user)) ?? '[]')
    return Array.isArray(v) ? v.filter((x) => typeof x === 'string') : []
  } catch {
    return []
  }
}

/** remember puts a search first; with none given, all are forgotten. */
export function remember(user: number, term?: string) {
  try {
    if (term === undefined) localStorage.removeItem(nameOf(user))
    else if (term.trim().length > 1) localStorage.setItem(nameOf(user), JSON.stringify([term.trim(), ...recentSearches(user).filter((x) => x.toLowerCase() !== term.trim().toLowerCase())].slice(0, MOST)))
  } catch { /* no storage: nothing is kept */ }
}
