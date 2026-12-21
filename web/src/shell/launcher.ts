// The header remembers each app as it opens. The launcher's find field
// and keyboard controls live in launcherNavigation.ts with the lazy menu.

// Remember more than one row in case some apps are hidden.
const RECENT_KEPT = 8

/** remember puts an app at the front of the recent list, once. */
export function remember(ids: string[], id: string): string[] {
  return [id, ...ids.filter((x) => x !== id)].slice(0, RECENT_KEPT)
}

// The recent list is kept in this browser, per person: it is a
// convenience of this device, not something to store with the account.
const key = (userId: number) => `hearth-recent-apps:${userId}`
export function readRecent(userId: number): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(key(userId)) ?? '[]')
    return Array.isArray(v) ? v.filter((x) => typeof x === 'string') : []
  } catch {
    return [] // storage refused, or not a list: nothing recent
  }
}
export function writeRecent(userId: number, ids: string[]) {
  try {
    localStorage.setItem(key(userId), JSON.stringify(ids))
  } catch {
    // Storage refused (a private window): the list lasts for the page.
  }
}
