// OutlineTree is a document's outline as a tree one can fold and filter:
// a PDF's bookmarks (the reader's Contents, the PDF workspace's Bookmarks)
// and a book's contents. It opens with the top level expanded and the
// deeper levels folded, the entry one is reading marked and scrolled to;
// a field at the top filters the titles as one types (case and accents
// ignored), showing each match with the path to it and the words marked;
// Expand all and Collapse all beside it. Keys follow the ARIA tree
// pattern (Up, Down, Left, Right, Home, End, Enter).
//
// A long book's outline runs to thousands of entries, so the rows are
// windowed (ui/scrollwindow.ts: one height each, only those in view
// drawn) and the work per keystroke or page turned is one pass over the
// flattened arrays of model.ts. Loaded as a chunk of its own by the
// screens that show it.
import { useCallback, useDeferredValue, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { useMedia } from '../../lib/media'
import { Icon } from '../icons'
import { useScrollWindow } from '../scrollwindow'
import { IconButton } from '../ui'
import { allOpen, current, filter, firstOpen, flatten, hasKids, step, visible, withPath, type Folded, type Item } from './model'
import './outline.css'

type Props<T extends Item> = {
  items: readonly T[]
  // label names the tree ("Contents", "Bookmarks").
  label: string
  // placesOf finds each entry's place (a page, a chapter; null when it
  // has none), given the entries in reading order; at is where one is in
  // the same terms. Together they mark the entry one is reading.
  placesOf?: (items: readonly T[], signal: AbortSignal) => Promise<(number | null)[]>
  at?: number | null
  // showPlace shows each entry's place at the row's end (a PDF's page).
  showPlace?: boolean
  onPick: (item: T) => void
}

// A row's height: 44 px on touch screens and phones, 32 on a computer;
// outline.css sets the same under the same query.
const TOUCH = '(pointer: coarse), (max-width: 720px)'

export default function OutlineTree<T extends Item>({ items, label, placesOf, at, showPlace, onPick }: Props<T>) {
  const flat = useMemo(() => flatten(items), [items])
  const nested = useMemo(() => flat.items.some((_, i) => hasKids(flat, i)), [flat])
  // Each title's folded form, made on the first filter and kept.
  const folded = useMemo<(Folded | undefined)[]>(() => [], [flat])
  const rowH = useMedia(TOUCH) ? 44 : 32
  const id = useId()
  const scroller = useRef<HTMLDivElement>(null)
  const input = useRef<HTMLInputElement>(null)

  const [places, setPlaces] = useState<(number | null)[] | null>(null)
  useEffect(() => {
    setPlaces(null)
    if (!placesOf) return
    const ac = new AbortController()
    placesOf(flat.items, ac.signal).then((p) => { if (!ac.signal.aborted) setPlaces(p) }, () => {})
    return () => ac.abort()
  }, [flat, placesOf])
  const cur = useMemo(() => (places ? current(places, at) : -1), [places, at])

  // What is expanded, kept with the tree it belongs to (a new outline
  // starts again from the top level).
  const [state, setState] = useState(() => ({ flat, open: firstOpen(flat) as ReadonlySet<number> }))
  const open = state.flat === flat ? state.open : firstOpen(flat)
  const setOpen = useCallback((f: (o: ReadonlySet<number>) => ReadonlySet<number>) => {
    setState((s) => ({ flat, open: f(s.flat === flat ? s.open : firstOpen(flat)) }))
  }, [flat])

  const [query, setQuery] = useState('')
  // Typing stays quick: the filter of a big outline follows a beat behind.
  const shownQuery = useDeferredValue(query)
  const hits = useMemo(() => (shownQuery.trim() ? filter(flat, shownQuery, folded) : null), [flat, shownQuery, folded])
  const rows = useMemo(() => (hits ? hits.rows : visible(flat, open)), [hits, flat, open])

  // The entry the keys act on, and a row to bring into view once the rows
  // are drawn ('center' when the panel opens on it).
  const [active, setActive] = useState(-1)
  const reveal = useRef<{ i: number; center: boolean } | null>(null)
  const win = useScrollWindow(scroller, rows.length, rowH)

  // The entry one is reading: its path expanded and its row in view, when
  // the panel opens and as one reads on (not while filtering).
  const opened = useRef(false)
  useEffect(() => {
    if (cur < 0 || hits) return
    setOpen((o) => withPath(flat, o, cur))
    reveal.current = { i: cur, center: !opened.current }
    opened.current = true
    setActive((a) => (a < 0 ? cur : a))
  }, [cur, flat, hits, setOpen])
  // Leaving a filter shows the entry last picked or moved to, in its place
  // in the whole tree.
  const filtering = !!hits
  const wasFiltering = useRef(false)
  useEffect(() => {
    if (wasFiltering.current && !filtering && active >= 0) {
      setOpen((o) => withPath(flat, o, active))
      reveal.current = { i: active, center: true }
    }
    wasFiltering.current = filtering
  }, [filtering, active, flat, setOpen])
  // (Runs after every render: a key's move asks for its row without
  // changing the rows.)
  useLayoutEffect(() => {
    const r = reveal.current
    const el = scroller.current
    if (!r || !el) return
    const k = rows.indexOf(r.i)
    if (k < 0) return
    reveal.current = null
    if (r.center) el.scrollTop = Math.max(0, k * rowH - (el.clientHeight - rowH) / 2)
    else win.scrollTo(k)
  }, [rows, rowH, win])

  const toggle = (i: number) => {
    setOpen((o) => {
      const s = new Set(o)
      if (s.has(i)) s.delete(i)
      else s.add(i)
      return s
    })
    // The active entry folded away: the one folding it is active now.
    if (active > i && active < flat.end[i]) setActive(i)
  }
  const pick = (i: number) => {
    setActive(i)
    onPick(flat.items[i])
  }

  const onKey = (e: KeyboardEvent) => {
    if (!rows.length) return
    const a = rows.includes(active) ? active : -1
    if ((e.key === 'Enter' || e.key === ' ') && a >= 0) {
      e.preventDefault()
      pick(a)
      return
    }
    const s = step(flat, rows, open, a, e.key, !hits)
    if (!s) return
    e.preventDefault()
    if (s.open !== open) setOpen(() => s.open)
    setActive(s.active)
    reveal.current = { i: s.active, center: false }
  }
  // Down from the field goes into the tree; Enter goes to the first match.
  const onFieldKey = (e: KeyboardEvent) => {
    if (e.key === 'ArrowDown' && rows.length) {
      e.preventDefault()
      const first = hits ? rows.find((i) => hits.marks.has(i)) ?? rows[0] : rows[0]
      setActive(first)
      reveal.current = { i: first, center: false }
      scroller.current?.focus()
    } else if (e.key === 'Enter' && hits?.count) {
      e.preventDefault()
      pick(rows.find((i) => hits.marks.has(i))!)
    }
  }

  const rowId = (i: number) => `${id}-r${i}`
  const drawn = rows.slice(win.start, win.end)
  return (
    <div className="otree-panel">
      <div className="otree-tools">
        <div className="search-field otree-find" role="search">
          <Icon name="search" size={16} />
          <input ref={input} type="search" aria-label={`Filter ${label.toLowerCase()}`} placeholder="Filter" value={query} maxLength={200}
            enterKeyHint="search" onChange={(e) => setQuery(e.target.value)} onKeyDown={onFieldKey} />
        </div>
        {nested && !hits && (
          <>
            <IconButton icon="unfoldMore" label="Expand all" onClick={() => setOpen(() => allOpen(flat))} />
            <IconButton icon="unfoldLess" label="Collapse all" onClick={() => {
              setOpen(() => new Set())
              // The active entry folded away: its top-level entry is active now.
              let top = active
              while (top >= 0 && flat.parent[top] >= 0) top = flat.parent[top]
              setActive(top)
            }} />
          </>
        )}
      </div>
      {hits && <p className="otree-count" role="status">{hits.count ? `${hits.count} found` : 'None found'}</p>}
      <div ref={scroller} className="otree" role="tree" aria-label={label} tabIndex={0} onKeyDown={onKey}
        aria-activedescendant={active >= 0 && drawn.includes(active) ? rowId(active) : undefined}>
        <div className="otree-rows" style={{ height: rows.length * rowH }}>
          {drawn.map((i, k) => {
            const kids = hasKids(flat, i)
            const isOpen = !!hits || open.has(i)
            const title = flat.titles[i]
            const place = showPlace ? places?.[i] : null
            // The row is named by its own text (the title; the page is
            // aria-hidden), so what is read is what is shown.
            return (
              <div key={i} id={rowId(i)} role="treeitem" aria-level={flat.depth[i] + 1} aria-posinset={flat.pos[i]} aria-setsize={flat.size[i]}
                aria-expanded={kids ? isOpen : undefined} aria-selected={i === active} aria-current={i === cur ? 'location' : undefined}
                className={`otree-row${i === cur ? ' cur' : ''}${i === active ? ' act' : ''}`} title={title}
                style={{ top: (win.start + k) * rowH, ['--depth' as string]: Math.min(flat.depth[i], 12) }}
                onClick={() => pick(i)}>
                {kids && !hits
                  ? <span className="otree-fold" aria-hidden="true" onClick={(e) => { e.stopPropagation(); toggle(i) }}><Icon name="chevron" size={16} /></span>
                  : <span className="otree-fold" aria-hidden="true" />}
                <span className="otree-title">{hits?.marks.has(i) ? <Marked text={title} ranges={hits.marks.get(i)!} /> : title}</span>
                {place ? <span className="otree-place" aria-hidden="true">{place}</span> : null}
              </div>
            )
          })}
        </div>
      </div>
    </div>
  )
}

// Marked is a title with the filter's words marked.
function Marked({ text, ranges }: { text: string; ranges: [number, number][] }) {
  const out: ReactNode[] = []
  let from = 0
  for (const [a, b] of ranges) {
    if (a > from) out.push(text.slice(from, a))
    out.push(<mark key={a} className="otree-hit">{text.slice(a, b)}</mark>)
    from = b
  }
  if (from < text.length) out.push(text.slice(from))
  return <>{out}</>
}
