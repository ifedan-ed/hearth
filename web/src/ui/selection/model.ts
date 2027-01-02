// The selection model every list with bulk actions shares (Files, Photos,
// Mail, Notes, Spaces, the pickers): which rows are selected, the anchor a
// range starts from, and whether selection mode was entered on purpose.
//
// It works on keys and indexes, never on rendered rows, so a range or
// "select all" covers rows a virtualised list has not drawn: the list
// only says how many rows it has, the key at an index and the index of a
// key. Every function is pure and returns a new state, so React sees a
// change by identity and a test needs no DOM.

/** The rows of a list, in reading order (a grid's left to right, top to bottom). */
export type ListSource<K> = {
  count: number
  /** The key of row i; undefined for a row whose key is not known yet. */
  keyAt: (i: number) => K | undefined
  /** The index of a key, or -1 when it is no longer in the list. */
  indexOf: (k: K) => number
  /** Some rows have not been fetched (a table's windows): a key not found may be one of theirs. */
  partial?: boolean
  /** Fetches rows a to b, for a range or "all" over rows not fetched yet; undefined when they are all held. */
  fetch?: (a: number, b: number) => Promise<void> | undefined
}

export type Selection<K> = {
  keys: ReadonlySet<K>
  /** Where Shift extends from: the row last chosen on its own. */
  anchor: K | null
  /**
   * What was selected when the anchor was set. A range replaces the last
   * range from the same anchor but keeps what was chosen before it, as
   * file managers do (Shift-click further, then back, shrinks it again).
   */
  base: ReadonlySet<K>
  /**
   * Selection mode entered on purpose (the list menu's Select), so it
   * stays on with nothing selected and a click toggles instead of
   * opening. A long press or a box needs no mode: selecting is simply
   * having something selected.
   */
  explicit: boolean
}

export function empty<K>(): Selection<K> {
  return { keys: new Set(), anchor: null, base: new Set(), explicit: false }
}

/** Whether the list is selecting: something selected, or the mode entered. */
export const selecting = <K>(s: Selection<K>) => s.explicit || s.keys.size > 0

/** toggle flips one key and makes it the anchor. */
export function toggle<K>(s: Selection<K>, k: K): Selection<K> {
  const keys = new Set(s.keys)
  if (keys.has(k)) keys.delete(k)
  else keys.add(k)
  return { ...s, keys, anchor: k, base: keys }
}

/** add selects one key (a long press: never unselects) and makes it the anchor. */
export function add<K>(s: Selection<K>, k: K): Selection<K> {
  if (s.keys.has(k)) return { ...s, anchor: k, base: s.keys }
  const keys = new Set(s.keys).add(k)
  return { ...s, keys, anchor: k, base: keys }
}

/**
 * extend selects from the anchor to row `to`, on top of what was selected
 * when the anchor was set. With no anchor, or one no longer in the list,
 * it selects row `to` alone and anchors there.
 */
export function extend<K>(s: Selection<K>, src: ListSource<K>, to: number): Selection<K> {
  const from = s.anchor === null ? -1 : src.indexOf(s.anchor)
  if (from < 0) {
    const k = src.keyAt(to)
    return k === undefined ? s : add(s, k)
  }
  const keys = new Set(s.base)
  const [a, b] = from < to ? [from, to] : [to, from]
  for (let i = a; i <= b; i++) {
    const key = src.keyAt(i)
    if (key !== undefined) keys.add(key)
  }
  return { ...s, keys }
}

/** many selects or unselects a group of keys at once (a day in Photos). */
export function many<K>(s: Selection<K>, list: readonly K[], on: boolean): Selection<K> {
  const keys = new Set(s.keys)
  for (const k of list) {
    if (on) keys.add(k)
    else keys.delete(k)
  }
  return { ...s, keys, base: keys }
}

/** all selects every row the list has (for a paged list, every row loaded). */
export function all<K>(s: Selection<K>, src: ListSource<K>): Selection<K> {
  const keys = new Set<K>()
  for (let i = 0; i < src.count; i++) {
    const k = src.keyAt(i)
    if (k !== undefined) keys.add(k)
  }
  return { ...s, keys, base: keys }
}

/** clear leaves selection entirely: nothing selected, mode off. */
export function clear<K>(): Selection<K> {
  return empty()
}

/** enter starts selection mode with nothing selected (the list menu's Select). */
export function enter<K>(s: Selection<K>): Selection<K> {
  return s.explicit ? s : { ...s, explicit: true }
}

/**
 * prune drops keys that left the list (deleted, moved, filtered out) and
 * the anchor with them. It returns the same state when nothing left, so a
 * list refreshing its rows does not re-render every row. While rows are
 * still to be fetched nothing is dropped: the key may be one of theirs.
 */
export function prune<K>(s: Selection<K>, src: ListSource<K>): Selection<K> {
  if (src.partial) return s
  let gone = false
  for (const k of s.keys) if (src.indexOf(k) < 0) { gone = true; break }
  const anchorGone = s.anchor !== null && src.indexOf(s.anchor) < 0
  if (!gone && !anchorGone) return s
  const keep = (set: ReadonlySet<K>) => new Set([...set].filter((k) => src.indexOf(k) >= 0))
  return { ...s, keys: gone ? keep(s.keys) : s.keys, base: keep(s.base), anchor: anchorGone ? null : s.anchor }
}

/** The selected keys in the list's order (what an action works on). */
export function ordered<K>(s: Selection<K>, src: ListSource<K>): K[] {
  return [...s.keys].map((k) => [k, src.indexOf(k)] as const).filter(([, i]) => i >= 0).sort((a, b) => a[1] - b[1]).map(([k]) => k)
}

/**
 * arraySource is the source for a list held as an array, with a key map
 * built once per array, so indexOf is constant time on a folder of
 * thousands.
 */
export function arraySource<T, K>(rows: readonly T[], key: (row: T) => K): ListSource<K> {
  let index: Map<K, number> | null = null
  return {
    count: rows.length,
    keyAt: (i) => (i >= 0 && i < rows.length ? key(rows[i]) : undefined),
    indexOf: (k) => {
      if (!index) {
        index = new Map()
        rows.forEach((r, i) => index!.set(key(r), i))
      }
      return index.get(k) ?? -1
    },
  }
}

/** rangeSource is the source for a list whose keys are its indexes (Photos' timeline). */
export function rangeSource(count: number): ListSource<number> {
  return { count, keyAt: (i) => (i >= 0 && i < count ? i : undefined), indexOf: (k) => (k >= 0 && k < count ? k : -1) }
}
