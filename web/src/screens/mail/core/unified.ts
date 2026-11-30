/**
 * The unified inbox: several accounts' inboxes as one list, newest first.
 *
 * Each account's inbox is loaded a page at a time, so the merged list can
 * only be shown down to the point where every account is known to be
 * complete. Below the oldest loaded mail of an account that has more,
 * a newer mail of that account could still be missing. The merge therefore
 * cuts the list at the newest "last loaded" date among accounts with more
 * to load, and the next page is fetched for exactly those accounts.
 *
 * Pure functions, so the paging rules are covered by unit tests.
 */

export interface Part {
  account: string
  /** Loaded rows, newest first: an email reference and its date (ms). */
  items: { ref: string, at: number }[]
  /** Whether the account has more rows beyond those loaded. */
  hasMore: boolean
}

export interface Merged {
  refs: string[]
  /** Accounts whose next page would extend the list. */
  loadNext: string[]
}

export function mergeParts(parts: Part[]): Merged {
  let cutoff = -Infinity
  for (const p of parts) {
    if (!p.hasMore) continue
    const last = p.items[p.items.length - 1]
    // An account with more but nothing loaded yet holds the whole list back.
    const at = last ? last.at : Infinity
    if (at > cutoff) cutoff = at
  }
  const all = parts.flatMap((p) => p.items)
  all.sort((a, b) => b.at - a.at || (a.ref < b.ref ? -1 : a.ref > b.ref ? 1 : 0))
  const refs = all.filter((i) => i.at >= cutoff).map((i) => i.ref)
  const loadNext = parts.filter((p) => p.hasMore && (p.items.length === 0 || p.items[p.items.length - 1].at === cutoff)).map((p) => p.account)
  return { refs, loadNext }
}
