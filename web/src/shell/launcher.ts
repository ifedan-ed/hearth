// The launcher's rules, apart from its drawing (shell/Launcher.tsx), so
// they can be tested on their own: which apps count as recent, what the
// find field matches, and how the arrow keys move through what is shown.
import type { IconName } from '../ui/icons'
import type { HearthModule, SearchResult } from './modules'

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

// One thing the find field found: somewhere to go.
export type Found = { key: string; href: string; title: string; sub: string; icon: IconName }

/**
 * find is what the find field shows for a term: the apps whose names
 * hold it (those that start with it first), then files (the recent ones
 * that match and what the files search answered, each once). Apps come
 * first so that two letters and Enter open an app.
 */
export function find(term: string, apps: HearthModule[], files: SearchResult[]): Found[] {
  const t = term.trim().toLowerCase()
  if (!t) return []
  const has = (s: string) => s.toLowerCase().includes(t)
  const starts = (s: string) => s.toLowerCase().startsWith(t)
  const named = apps.filter((a) => a.route && has(a.name))
  const out: Found[] = [...named.filter((a) => starts(a.name)), ...named.filter((a) => !starts(a.name))]
    .map((a) => ({ key: `app-${a.id}`, href: a.route!, title: a.name, sub: 'App', icon: a.icon }))
  const seen = new Set<string>()
  for (const f of files) {
    if (!has(f.title) || seen.has(f.href)) continue
    seen.add(f.href)
    // Where it is; a file at the top of one's files says what it is.
    out.push({ key: `file-${f.href}`, href: f.href, title: f.title, sub: f.sub && f.sub !== '/' ? f.sub : 'File', icon: f.icon })
  }
  return out
}

/**
 * step moves the selection for an arrow key over `count` items laid out
 * `cols` to a row (1 for a list): left and right by one, up and down by
 * a row, never past either end. From nothing selected (-1) any arrow
 * takes the first item.
 */
export function step(sel: number, key: string, count: number, cols: number): number {
  if (count === 0) return -1
  if (sel < 0) return 0
  const by = key === 'ArrowDown' ? cols : key === 'ArrowUp' ? -cols : key === 'ArrowRight' ? 1 : key === 'ArrowLeft' ? -1 : 0
  const to = sel + by
  // A row that does not exist below a short last row: stay.
  return to < 0 || to >= count ? sel : to
}
