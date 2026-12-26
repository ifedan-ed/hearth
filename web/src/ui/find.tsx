// A list's search field, and the lists by pages that have one (ui/pager.tsx):
// usePages, where the server gives any page; useRows, where the browser has
// the whole list.
import { useEffect, useLayoutEffect, useMemo, useState } from 'react'
import { useKept } from '../lib/kept'
import { Icon } from './icons'
import { PAGE, Pager, usePage } from './pager'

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
    find: (all?.length ?? 0) > FEW || typed ? <div className="toolbar"><FindField label={label} value={typed} onChange={(v) => { setField({ of, typed: v }); if (page > 1) go(1, true) }} /></div> : null,
    pager: <>
      {all && needle && found.length === 0 && <p className="muted" role="status">Nothing found</p>}
      <Pager page={page} size={size} shown={all ? rows.length : undefined} total={found.length} onPage={go} />
    </>,
  }
}

/** Pages is what a list drawn elsewhere is given of its pages. */
export type Pages = ReturnType<typeof usePages>
