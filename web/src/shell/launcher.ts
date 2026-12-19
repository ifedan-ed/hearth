// The header remembers each app as it opens. The launcher's find field
// and keyboard controls live in launcherNavigation.ts with the lazy menu.

// How many recent apps the launcher shows, and how many are remembered
// (more than shown: the open app and hidden ones are left out).
export const RECENT_SHOWN = 3
const RECENT_KEPT = 8

/** remember puts an app at the front of the recent list, once. */
export function remember(ids: string[], id: string): string[] {
  return [id, ...ids.filter((x) => x !== id)].slice(0, RECENT_KEPT)
}

/**
 * recentApps are the apps opened last, newest first: only apps the
 * person still has and shows, and never the one that is open (it is
 * where they already are).
 */
export function recentApps<T extends { id: string }>(apps: T[], ids: string[], openId?: string): T[] {
  const byId = new Map(apps.map((a) => [a.id, a]))
  return ids.filter((id) => id !== openId && byId.has(id)).map((id) => byId.get(id)!).slice(0, RECENT_SHOWN)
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
