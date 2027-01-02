// The grid's rows: a sparse cache of windows of 200, fetched only when
// the grid draws near them, so a table of 50,000 rows is reachable end to
// end by scrolling while the page holds only what was seen. The window
// after a loaded one is asked for by key (its Next: as fast at row 40,000
// as at row 1); a window reached by a jump (the scrollbar dragged) by
// position. The first window carries the total, the columns and the views
// (docs/performance.md, "Tables at scale").
import { useCallback, useEffect, useRef, useState } from 'react'
import { tapi, type Ask, type Page, type Row } from './tapi'
import type { Names } from './columns'

export const WINDOW = 200

// The pause before a window that could not be fetched is asked for again.
export const RETRY = 5000

type Win = { rows: Row[]; next?: string }

export type RowStore = {
  /** The first window's answer: the table, columns, views (null while it loads). */
  page: Page | null
  error: unknown
  total: number
  /** The total at this moment, for work that waited (load) and not for drawing. */
  count: () => number
  names: Names
  /** Row i, if its window has come. */
  at: (i: number) => Row | undefined
  /** Where the row with this id stands now, or -1 when its window has not come or it left. */
  indexOf: (id: number) => number
  /** The row with this id, if its window has come. */
  find: (id: number) => Row | undefined
  /** Whether some rows have not been fetched. */
  partial: boolean
  /** Fetch the windows rows first to last fall in (what the grid draws). */
  want: (first: number, last: number) => void
  /**
   * Fetches every window rows first to last fall in, for what works on
   * rows not seen yet (a range, a paste): undefined when all are held
   * already. It rejects when one cannot be fetched.
   */
  load: (first: number, last: number) => Promise<void> | undefined
  /** A row saved: shown at once where it stands (optimistic, then the server's). */
  put: (row: Row) => void
  /** Rows added or gone, or moved by a change (another person's too): every window is fetched again, the rows shown staying until the first comes. */
  reload: () => void
  /** Redraws when a window arrives. */
  version: number
}

export function useRows(table: number, ask: Ask): RowStore {
  const [page, setPage] = useState<Page | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [version, setVersion] = useState(0)
  const [generation, setGeneration] = useState(0)
  const wins = useRef(new Map<number, Win>())
  // Where each row held stands, by id.
  const places = useRef(new Map<number, number>())
  const loading = useRef(new Map<number, Promise<void>>())
  const total = useRef(0)
  const names = useRef<Names>({ people: {}, lookups: {} })
  const key = JSON.stringify(ask)
  const live = useRef({ table, ask })
  live.current = { table, ask }
  const closed = useRef(false)
  useEffect(() => { closed.current = false; return () => { closed.current = true } }, [])

  const hold = (w: number, p: Page) => {
    wins.current.set(w, { rows: p.rows, next: p.next })
    p.rows.forEach((r, k) => places.current.set(r.id, w * WINDOW + k))
  }
  const merge = (p: Page) => {
    Object.assign(names.current.people, p.people)
    for (const [k, m] of Object.entries(p.lookups ?? {})) names.current.lookups[k] = { ...names.current.lookups[k], ...m }
  }

  // A new table, view or filter starts again from the first window. The
  // answer of an older ask is dropped (only the latest is shown).
  useEffect(() => {
    let gone = false
    setError(null)
    const first = tapi.rows(table, ask, { limit: WINDOW }).then((p) => {
      if (gone) return
      // Swapped in at once: a reload (a live one too) never shows a blank
      // grid between the old rows and the new.
      wins.current = new Map()
      places.current = new Map()
      names.current = { people: {}, lookups: {} }
      total.current = p.total
      merge(p)
      hold(0, p)
      loading.current.delete(0)
      setPage(p)
      setVersion((v) => v + 1)
    })
    loading.current = new Map([[0, first]])
    first.catch((e) => { if (!gone) setError(e) })
    return () => { gone = true }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [table, key, generation])

  const fetchWin = useCallback((w: number): Promise<void> | undefined => {
    // While the first window of a reload is on its way, the windows held
    // are the old ones: none is fetched after them.
    if (wins.current.has(w) || loading.current.has(w) || loading.current.has(0)) return
    // An answer belongs with the windows held when it was asked for: once
    // others took their place (a reload, another filter, sort or view) it
    // is dropped.
    const mine = wins.current, asked = loading.current
    const { table, ask } = live.current
    const before = mine.get(w - 1)
    const at = before?.next ? { after: before.next, limit: WINDOW } : { offset: w * WINDOW, limit: WINDOW }
    const come = tapi.rows(table, ask, at).then((p) => {
      if (wins.current !== mine) return
      merge(p)
      hold(w, p)
      asked.delete(w)
      setVersion((v) => v + 1)
    })
    asked.set(w, come)
    come.catch(() => {
      asked.delete(w)
      // Drawn again after a pause, which asks for it again while it is in view.
      setTimeout(() => { if (wins.current === mine && !closed.current) setVersion((v) => v + 1) }, RETRY)
    })
    return come
  }, [])

  const spans = (first: number, last: number): [number, number] =>
    [Math.max(0, Math.floor(first / WINDOW)), Math.min(Math.floor((total.current - 1) / WINDOW), Math.floor(last / WINDOW))]

  const want = useCallback((first: number, last: number) => {
    const [a, b] = spans(first, last)
    for (let w = a; w <= b; w++) void fetchWin(w)
  }, [fetchWin])

  const load = useCallback((first: number, last: number) => {
    const lacking = () => {
      const [a, b] = spans(first, last)
      for (let w = a; w <= b; w++) if (!wins.current.has(w)) return w
      return -1
    }
    if (lacking() < 0) return undefined
    // One after the other, each from where the one before ended, which
    // costs the same at any depth. A reload meanwhile begins again.
    return (async () => {
      for (let w = lacking(); w >= 0; w = lacking()) {
        if (closed.current) throw new Error('The table was closed')
        await (loading.current.get(0) ?? loading.current.get(w) ?? fetchWin(w))
      }
    })()
  }, [fetchWin])

  const at = useCallback((i: number) => wins.current.get(Math.floor(i / WINDOW))?.rows[i % WINDOW], [])

  const indexOf = useCallback((id: number) => {
    const i = places.current.get(id)
    return i !== undefined && at(i)?.id === id ? i : -1
  }, [at])
  const find = useCallback((id: number) => at(indexOf(id)), [at, indexOf])

  // By the row's id: a reload since the save that answers it began may
  // have moved it, and another row is never overwritten.
  const put = useCallback((row: Row) => {
    const i = indexOf(row.id)
    if (i < 0) return
    const n = Math.floor(i / WINDOW), w = wins.current.get(n)!
    const rows = w.rows.slice()
    rows[i % WINDOW] = row
    wins.current.set(n, { ...w, rows })
    setVersion((v) => v + 1)
  }, [indexOf])

  const count = useCallback(() => total.current, [])
  const reload = useCallback(() => setGeneration((g) => g + 1), [])

  return { page, error, total: total.current, count, names: names.current, at, indexOf, find, partial: places.current.size < total.current, want, load, put, reload, version }
}
