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

type Win = { rows: Row[]; next?: string }

export type RowStore = {
  /** The first window's answer: the table, columns, views (null while it loads). */
  page: Page | null
  error: unknown
  total: number
  names: Names
  /** Row i, if its window has come. */
  at: (i: number) => Row | undefined
  /** Fetch the windows rows first to last fall in (what the grid draws). */
  want: (first: number, last: number) => void
  /** A row saved: shown at once in its place (optimistic, then the server's). */
  put: (i: number, row: Row) => void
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
  const loading = useRef(new Set<number>())
  const total = useRef(0)
  const names = useRef<Names>({ people: {}, lookups: {} })
  const key = JSON.stringify(ask)
  const live = useRef({ table, ask, gen: 0 })
  live.current = { table, ask, gen: generation }

  const merge = (p: Page) => {
    Object.assign(names.current.people, p.people)
    for (const [k, m] of Object.entries(p.lookups ?? {})) names.current.lookups[k] = { ...names.current.lookups[k], ...m }
  }

  // A new table, view or filter starts again from the first window. The
  // answer of an older ask is dropped (only the latest is shown).
  useEffect(() => {
    let gone = false
    loading.current = new Set([0])
    setError(null)
    tapi.rows(table, ask, { limit: WINDOW }).then((p) => {
      if (gone) return
      // Swapped in at once: a reload (a live one too) never shows a blank
      // grid between the old rows and the new.
      wins.current = new Map()
      names.current = { people: {}, lookups: {} }
      total.current = p.total
      merge(p)
      wins.current.set(0, { rows: p.rows, next: p.next })
      loading.current.delete(0)
      setPage(p)
      setVersion((v) => v + 1)
    }, (e) => { if (!gone) setError(e) })
    return () => { gone = true }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [table, key, generation])

  const fetchWin = useCallback((w: number) => {
    // While the first window of a reload is on its way, the windows held
    // are the old ones: none is fetched after them.
    if (wins.current.has(w) || loading.current.has(w) || loading.current.has(0)) return
    loading.current.add(w)
    const { table, ask, gen } = live.current
    const before = wins.current.get(w - 1)
    const at = before?.next ? { after: before.next, limit: WINDOW } : { offset: w * WINDOW, limit: WINDOW }
    tapi.rows(table, ask, at).then((p) => {
      if (live.current.gen !== gen || live.current.table !== table) return
      merge(p)
      wins.current.set(w, { rows: p.rows, next: p.next })
      loading.current.delete(w)
      setVersion((v) => v + 1)
    }, () => loading.current.delete(w))
  }, [])

  const want = useCallback((first: number, last: number) => {
    if (!total.current) return
    const a = Math.max(0, Math.floor(first / WINDOW))
    const b = Math.min(Math.floor((total.current - 1) / WINDOW), Math.floor(last / WINDOW))
    for (let w = a; w <= b; w++) fetchWin(w)
  }, [fetchWin])

  const at = useCallback((i: number) => wins.current.get(Math.floor(i / WINDOW))?.rows[i % WINDOW], [])

  // A row goes to its place only if it is still there: a reload since the
  // save that answers it began may have moved it (and the save's own
  // live event brings it where it is now). Another row is never
  // overwritten.
  const put = useCallback((i: number, row: Row) => {
    const w = wins.current.get(Math.floor(i / WINDOW))
    if (w?.rows[i % WINDOW]?.id !== row.id) return
    const rows = w.rows.slice()
    rows[i % WINDOW] = row
    wins.current.set(Math.floor(i / WINDOW), { ...w, rows })
    setVersion((v) => v + 1)
  }, [])

  const reload = useCallback(() => setGeneration((g) => g + 1), [])

  return { page, error, total: total.current, names: names.current, at, want, put, reload, version }
}
