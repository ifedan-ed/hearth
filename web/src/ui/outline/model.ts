// The model behind an outline tree (OutlineTree.tsx): a PDF's bookmarks
// or a book's contents, which can run to thousands of entries in a long
// book. The tree is flattened once into arrays in reading order (each
// entry's depth, parent and the end of its subtree), so what is shown,
// what a filter keeps and which entry one is reading are each one pass
// over plain arrays, never a walk of nested objects per keystroke or per
// page turned. Nothing here touches the page: it is tested on its own
// (model.test.ts).

// Item is what a tree is made from: a title and the entries under it.
export type Item = { title: string; children?: Item[] }

// Flat is a tree flattened in reading order (preorder). For entry i:
// depth[i] (0 at the top), parent[i] (-1 at the top), end[i] (the index
// after its last descendant: its subtree is i+1 .. end[i]-1), and its
// place among its siblings, pos[i] of size[i] (from 1, for aria-posinset
// and aria-setsize).
export type Flat<T extends Item> = {
  items: T[]
  titles: string[]
  depth: Int32Array
  parent: Int32Array
  end: Int32Array
  pos: Int32Array
  size: Int32Array
}

// flatten makes a Flat of the top-level entries, without recursion (an
// outline nested hundreds deep must not exhaust the stack).
export function flatten<T extends Item>(roots: readonly T[]): Flat<T> {
  const items: T[] = []
  const depthL: number[] = [], parentL: number[] = [], posL: number[] = [], sizeL: number[] = []
  // A stack of [siblings, next index among them, parent's flat index].
  const stack: [readonly T[], number, number][] = [[roots, 0, -1]]
  const endL: number[] = []
  while (stack.length) {
    const top = stack[stack.length - 1]
    const [list, at, par] = top
    if (at >= list.length) {
      stack.pop()
      // The parent's subtree ends here.
      if (par >= 0) endL[par] = items.length
      continue
    }
    top[1] = at + 1
    const it = list[at]
    const i = items.length
    items.push(it)
    depthL.push(stack.length - 1)
    parentL.push(par)
    posL.push(at + 1)
    sizeL.push(list.length)
    endL.push(i + 1)
    const kids = it.children as T[] | undefined
    if (kids && kids.length) {
      stack.push([kids, 0, i])
    }
  }
  return {
    items,
    titles: items.map((it) => it.title || 'Untitled'),
    depth: Int32Array.from(depthL),
    parent: Int32Array.from(parentL),
    end: Int32Array.from(endL),
    pos: Int32Array.from(posL),
    size: Int32Array.from(sizeL),
  }
}

// hasKids says whether entry i has entries under it.
export const hasKids = (f: Flat<Item>, i: number) => f.end[i] > i + 1

// visible lists the entries shown when the entries in open are expanded:
// a closed entry's subtree is skipped in one step.
export function visible(f: Flat<Item>, open: ReadonlySet<number>): number[] {
  const out: number[] = []
  const n = f.items.length
  let i = 0
  while (i < n) {
    out.push(i)
    i = hasKids(f, i) && !open.has(i) ? f.end[i] : i + 1
  }
  return out
}

// firstOpen is what a tree opens with: every top-level entry expanded,
// so the second level shows and the deeper ones are folded.
export function firstOpen(f: Flat<Item>): Set<number> {
  const s = new Set<number>()
  for (let i = 0; i < f.items.length; i++) if (f.depth[i] === 0 && hasKids(f, i)) s.add(i)
  return s
}

// allOpen expands every entry that has entries under it.
export function allOpen(f: Flat<Item>): Set<number> {
  const s = new Set<number>()
  for (let i = 0; i < f.items.length; i++) if (hasKids(f, i)) s.add(i)
  return s
}

// withPath is open with entry i's ancestors expanded too, so i is shown;
// the same set when they already are.
export function withPath(f: Flat<Item>, open: ReadonlySet<number>, i: number): ReadonlySet<number> {
  let s: Set<number> | null = null
  for (let p = i >= 0 ? f.parent[i] : -1; p >= 0; p = f.parent[p]) {
    if (open.has(p)) continue
    s ??= new Set(open)
    s.add(p)
  }
  return s ?? open
}

// Folded is a title as matched: lower case, without accents and with runs
// of white space as one space; at[k] is the index in the title of folded
// character k, and to[k] the index after it (one title character can
// fold to two, or to none).
export type Folded = { text: string; at: number[]; to: number[] }

const MARKS = /\p{M}/gu

// fold folds a text for matching (case- and accent-insensitive).
export function fold(s: string): Folded {
  let text = ''
  const at: number[] = [], to: number[] = []
  let space = true
  for (let i = 0; i < s.length;) {
    const cp = s.codePointAt(i)!
    const w = cp > 0xffff ? 2 : 1
    const ch = s.slice(i, i + w)
    if (/\s/.test(ch)) {
      // Leading space and runs of it fold to nothing or one space.
      if (!space) { text += ' '; at.push(i); to.push(i + w) }
      else if (at.length) to[to.length - 1] = i + w
      space = true
    } else {
      const f = ch.normalize('NFD').replace(MARKS, '').toLowerCase()
      for (let k = 0; k < f.length; k++) { text += f[k]; at.push(i); to.push(i + w) }
      space = false
    }
    i += w
  }
  // No trailing space.
  if (text.endsWith(' ')) { text = text.slice(0, -1); at.pop(); to.pop() }
  return { text, at, to }
}

// Hits is what a filter found: the entries to show (the matches and
// their ancestors, in reading order), the matches' count, and per match
// the ranges of its title to mark ([start, end) in the title).
export type Hits = { rows: number[]; count: number; marks: Map<number, [number, number][]> }

// filter keeps the entries whose title holds the query, folded as fold
// does, and the path down to each. folded caches each title's fold (the
// first filter of a big outline folds every title once; later keystrokes
// reuse them).
export function filter(f: Flat<Item>, query: string, folded: (Folded | undefined)[]): Hits {
  const q = fold(query).text
  const n = f.items.length
  const marks = new Map<number, [number, number][]>()
  if (!q) return { rows: [], count: 0, marks }
  const keep = new Uint8Array(n)
  for (let i = 0; i < n; i++) {
    const t = (folded[i] ??= fold(f.titles[i]))
    let from = t.text.indexOf(q)
    if (from < 0) continue
    const ranges: [number, number][] = []
    while (from >= 0) {
      ranges.push([t.at[from], t.to[from + q.length - 1]])
      from = t.text.indexOf(q, from + q.length)
    }
    marks.set(i, ranges)
    keep[i] = 1
  }
  // Ancestors of a match are kept too: from the end, each kept entry keeps
  // its parent (a parent always comes before its children).
  for (let i = n - 1; i >= 0; i--) if (keep[i] && f.parent[i] >= 0) keep[f.parent[i]] = 1
  const rows: number[] = []
  for (let i = 0; i < n; i++) if (keep[i]) rows.push(i)
  return { rows, count: marks.size, marks }
}

// current is the entry one is reading: of the entries whose place (a
// page, a chapter) is known and not past where one is, the one furthest
// on; of several at the same place, the last in reading order (the most
// particular). -1 when none is.
export function current(places: ArrayLike<number | null>, at: number | null | undefined): number {
  if (at === null || at === undefined) return -1
  let best = -1, bestAt = -Infinity
  for (let i = 0; i < places.length; i++) {
    const p = places[i]
    if (p === null || p === undefined || p > at) continue
    if (p >= bestAt) { best = i; bestAt = p }
  }
  return best
}

// Step is a key's move in the tree (the ARIA tree pattern): the entry to
// make active, and the set of expanded entries after it.
export type Step = { active: number; open: ReadonlySet<number> }

// step answers a key pressed with entry active among rows (the entries
// shown, in order). Up and Down move; Right expands a folded entry or
// goes to its first child; Left folds an expanded one or goes to its
// parent; Home and End go to the ends. canFold is false while a filter
// shows its matches (everything on the way to them is open). null: the
// key is not the tree's.
export function step(f: Flat<Item>, rows: readonly number[], open: ReadonlySet<number>, active: number, key: string, canFold: boolean): Step | null {
  const k = rows.indexOf(active)
  const at = (r: number) => ({ active: rows[Math.max(0, Math.min(rows.length - 1, r))], open })
  if (!rows.length) return null
  switch (key) {
    case 'ArrowDown': return at(k < 0 ? 0 : k + 1)
    case 'ArrowUp': return at(k < 0 ? 0 : k - 1)
    case 'Home': return at(0)
    case 'End': return at(rows.length - 1)
    case 'PageDown': return at(k + 10)
    case 'PageUp': return at(k - 10)
    case 'ArrowRight': {
      if (k < 0 || !hasKids(f, active)) return { active, open }
      if (canFold && !open.has(active)) return { active, open: new Set(open).add(active) }
      return rows[k + 1] === active + 1 ? { active: active + 1, open } : { active, open }
    }
    case 'ArrowLeft': {
      if (k < 0) return { active, open }
      if (canFold && hasKids(f, active) && open.has(active)) {
        const s = new Set(open)
        s.delete(active)
        return { active, open: s }
      }
      const p = f.parent[active]
      return { active: p >= 0 ? p : active, open }
    }
  }
  return null
}
