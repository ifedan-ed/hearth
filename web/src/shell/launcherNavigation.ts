// Search and keyboard navigation run only inside the launcher. Keep
// these rules with the menus so the header loads only recent-app tracking.
import type { IconName } from '../ui/icons'
import type { HearthModule, SearchResult } from './modules'

export const RECENT_SHOWN = 3

/**
 * recentApps are the apps opened last, newest first: only apps the
 * person still has and shows, and never the one that is open (it is
 * where they already are).
 */
export function recentApps<T extends { id: string }>(apps: T[], ids: string[], openId?: string): T[] {
  const byId = new Map(apps.map((a) => [a.id, a]))
  return ids.filter((id) => id !== openId && byId.has(id)).map((id) => byId.get(id)!).slice(0, RECENT_SHOWN)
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
