// A list that may grow long is shown a page at a time (docs/design.md,
// "Lists: pages and search"): Previous, Next and what of the whole is on
// screen, under the list; and the field that searches the whole list on the
// server. The page is in the address (?page=), so Back goes to the page
// before; a list with no address of its own (Mail's folders) keeps its page
// itself. A list that fits one page shows no pager. With a
// search field: ui/find.tsx.
import { useCallback, useEffect, useState } from 'react'
import { useData } from '../lib/data'
import { navigate, useSearch } from '../lib/router'
import { see, seen } from '../lib/seen'
import { Icon } from './icons'
import { Button } from './ui'
import './pager.css'

/** PAGE is how many rows a page has, unless a screen has its reason for another number. */
export const PAGE = 50

/** The page's range as said under a list: "51-100 of 1,240". */
export const rangeOf = (page: number, size: number, shown: number, total?: number | null) =>
  `${((page - 1) * size + 1).toLocaleString()}-${((page - 1) * size + shown).toLocaleString()}${total == null ? '' : ` of ${total.toLocaleString()}`}`

/**
 * Pager is the row under a list. shown is how many rows are on screen
 * (undefined while they load); total the whole list's, or, where that is
 * not known cheaply, more says that another page follows.
 */
export function Pager({ page, size = PAGE, shown, total, more, busy, onPage, uneven }: {
  page: number; size?: number; shown?: number; total?: number | null; more?: boolean; busy?: boolean; onPage: (page: number, replace?: boolean) => void
  /** The pages are not all of one length: which page it is is said, not the rows. */
  uneven?: boolean
}) {
  const next = total == null ? !!more : page * size < total
  // The page's rows were deleted, or the address names one past the end:
  // the last there is.
  const past = page > 1 && shown === 0 && !busy
  useEffect(() => {
    if (past) onPage(Math.max(1, Math.min(page - 1, Math.ceil((total ?? page * size) / size))), true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [past, page])
  if (page === 1 && !next) return null
  return (
    <nav className="pager" aria-label="Pages">
      <Button kind="ghost" disabled={busy || page === 1} onClick={() => onPage(page - 1)}><Icon name="chevronLeft" size={18} />Previous</Button>
      <span className="pager-range" aria-live="polite">{uneven ? `Page ${page}` : shown ? rangeOf(page, size, shown, total) : ''}</span>
      <Button kind="ghost" disabled={busy || !next} onClick={() => onPage(page + 1)}>Next<Icon name="chevron" size={18} /></Button>
    </nav>
  )
}

/** usePage is the page the address names, and the way to another; replace
 *  takes the page's place in the history (new words were searched for). */
export function usePage(name = 'page'): [number, (page: number, replace?: boolean) => void] {
  const page = Math.max(1, Math.floor(Number(new URLSearchParams(useSearch()).get(name))) || 1)
  const go = useCallback((to: number, replace = false) => {
    const q = new URLSearchParams(location.search)
    if (String(to) === (q.get(name) ?? '1')) return
    if (to > 1) q.set(name, String(to))
    else q.delete(name)
    const rest = String(q)
    navigate(location.pathname + (rest ? `?${rest}` : ''), replace, replace)
  }, [name])
  return [page, go]
}

/**
 * useSteps is a list the server gives a page at a time by a cursor (each
 * page says where the next begins). key names the list with its words and
 * filters; the cursors met are kept with it, so a page gone back to is asked
 * for at once, and one opened by its address is found from the first on. It
 * is read again when version changes.
 */
export function useSteps<T, X = object>(key: string, load: (cursor: string) => Promise<{ rows: T[]; next?: string | null } & X>, { name = 'page', own = false, version }: { name?: string; own?: boolean; version?: unknown } = {}) {
  const inAddress = usePage(name)
  // Another list starts at its first page.
  const [at, setAt] = useState({ key, page: 1 })
  const turn = useCallback((page: number, _replace?: boolean) => setAt({ key, page }), [key])
  const [page, go] = own ? [at.key === key ? at.page : 1, turn] : inAddress
  const { data, error, reload } = useData(async () => {
    const starts = [...seen<string[]>(`${key}:starts`) ?? ['']]
    for (let p = Math.min(page, starts.length); ; p++) {
      const got = await load(starts[p - 1])
      starts.length = p
      if (got.next) starts[p] = got.next
      see(`${key}:starts`, starts)
      // The page before ended the list, just full.
      if (!got.rows.length && p > 1) return { ...await load(starts[p - 2]), next: null, page: p - 1 }
      if (p === page || !got.next) return { ...got, page: p }
    }
  }, [key, page, version], `${key}:${page}`)
  // Fewer pages than the address asks for: the last.
  useEffect(() => { if (data && data.page < page) go(data.page, true) }, [data, page, go])
  return {
    page, go, rows: data?.rows ?? null, data, error, reload,
    pager: <Pager uneven page={page} more={!!data?.next} onPage={go} />,
  }
}
