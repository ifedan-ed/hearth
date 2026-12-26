// A list that may grow long is shown a page at a time (docs/design.md,
// "Lists: pages and search"): Previous, Next and what of the whole is on
// screen, under the list; and the field that searches the whole list on the
// server. The page is in the address (?page=), so Back goes to the page
// before; a list with no address of its own (Mail's folders) keeps its page
// itself. A list that fits one page shows no pager.
import { useCallback, useEffect, useLayoutEffect, useMemo, useState } from 'react'
import { useData } from '../lib/data'
import { useKept } from '../lib/kept'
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
    if (past) onPage(total == null ? page - 1 : Math.min(page - 1, Math.max(1, Math.ceil(total / size))), true)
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

/** FindField is a list's search field. */
export function FindField({ label, value, onChange }: { label: string; value: string; onChange: (v: string) => void }) {
  return (
    <div className="search-field" role="search">
      <Icon name="search" size={18} />
      <input type="search" placeholder={label} aria-label={label} value={value} maxLength={200} enterKeyHint="search" onChange={(e) => onChange(e.target.value)} />
    </div>
  )
}

/** useWords is a search field and the words in it, once the person stops
 *  typing: new words start at the first page. */
export function useWords(label: string, name = 'page') {
  const [page, go] = usePage(name)
  const [typed, setTyped] = useKept(`find-${name}`, '')
  const [words, setWords] = useState(typed.trim())
  useEffect(() => {
    if (typed.trim() === words) return
    const t = setTimeout(() => {
      setWords(typed.trim())
      if (page > 1) go(1, true)
    }, typed ? 250 : 0)
    return () => clearTimeout(t)
  }, [typed, words, page, go])
  return { words, find: <FindField label={label} value={typed} onChange={setTyped} /> }
}

/**
 * usePages is a list the server gives page by page: query is what to ask it
 * (limit, offset and the words searched for), find the search field, pager
 * what stands under the rows. name keeps two lists of one screen apart.
 */
export function usePages(label: string, { name = 'page', size = PAGE } = {}) {
  const [page, go] = usePage(name)
  const { words, find } = useWords(label, name)
  return {
    page, go, words,
    query: `limit=${size}&offset=${(page - 1) * size}${words ? `&q=${encodeURIComponent(words)}` : ''}`,
    find,
    /** shown is null until the page's rows are here. */
    pager: (shown: number | null | undefined, total?: number | null, more?: boolean) => (
      <Pager page={page} size={size} shown={shown ?? undefined} total={total} more={more} onPage={go} />
    ),
  }
}

/**
 * useSteps is a list the server gives a page at a time by a cursor (each
 * page says where the next begins). key names the list with its words and
 * filters; the cursors met are kept with it, so a page gone back to is asked
 * for at once, and one opened by its address is found from the first on.
 */
export function useSteps<T, X = object>(key: string, load: (cursor: string) => Promise<{ rows: T[]; next?: string | null } & X>, { name = 'page', own = false } = {}) {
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
  }, [key, page], `${key}:${page}`)
  // Fewer pages than the address asks for: the last.
  useEffect(() => { if (data && data.page < page) go(data.page, true) }, [data, page, go])
  return {
    page, go, rows: data?.rows ?? null, data, error, reload,
    pager: <Pager uneven page={page} more={!!data?.next} onPage={go} />,
  }
}

const NONE: readonly never[] = []
// FEW is how many rows are seen at a glance: a list of no more has no field.
const FEW = 10

/**
 * useRows is a list the browser has whole (all; null until it is here):
 * rows are the page's, of those with the words typed in what text says of
 * them. own keeps the page out of the address, for a dialog or a panel.
 * of is what the list is of: the words typed for one folder are not looked
 * for in the next. open is the key of the row open beside the list, or asked for by the
 * address, and which row that is: the page it is on is turned to.
 */
export function useRows<T>(all: T[] | null | undefined, text: (row: T) => string, label: string,
  { name = 'page', size = PAGE, own = false, of = '', open = '', is }: { name?: string; size?: number; own?: boolean; of?: string | number; open?: string | number; is?: (row: T) => boolean } = {}) {
  const inAddress = usePage(name)
  const inState = useState(1) as [number, (page: number, replace?: boolean) => void]
  const [page, go] = own ? inState : inAddress
  const [field, setField] = useKept(own ? `find-${label}` : `find-${name}`, { of, typed: '' })
  const typed = field.of === of ? field.typed : ''
  const needle = typed.trim().toLowerCase()
  const found = useMemo(() => (needle ? (all ?? NONE).filter((r) => text(r).toLowerCase().includes(needle)) : all ?? NONE) as T[],
    // The words of a row go with the row.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [all, needle])
  const rows = useMemo(() => found.slice((page - 1) * size, page * size), [found, page, size])
  /** turnTo shows the page that has a row; true when it was another. */
  const turnTo = (which: (row: T) => boolean) => {
    const to = Math.floor(found.findIndex(which) / size) + 1
    if (to < 1 || to === page) return false
    go(to, true)
    return true
  }
  // Before it is painted, so another page is never seen first.
  useLayoutEffect(() => {
    if (open && is) turnTo(is)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, !all])
  return {
    page, go, rows, found, turnTo,
    /** For useSelection: rows are counted over the whole list, first being the page's own. */
    paged: { first: (page - 1) * size, size, turn: (i: number) => go(Math.floor(i / size) + 1, true) },
    find: (all?.length ?? 0) > FEW || typed ? <FindField label={label} value={typed} onChange={(v) => { setField({ of, typed: v }); if (page > 1) go(1, true) }} /> : null,
    pager: <>
      {all && needle && found.length === 0 && <p className="muted" role="status">Nothing found</p>}
      <Pager page={page} size={size} shown={all ? rows.length : undefined} total={found.length} onPage={go} />
    </>,
  }
}

/** Pages is what a list drawn elsewhere is given of its pages. */
export type Pages = ReturnType<typeof usePages>
