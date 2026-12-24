// Library's search: the field over the Library, and what it finds in the
// text of one's books and PDFs. The titles, authors, file names and
// shelves are matched in the browser, against the list the Library has
// already (instant, as one types: matches); the words inside the books
// are asked of the server (internal/reader search.go: one query of the
// content index, a moment after the last key), and each place found opens
// the reader there with the words shown.
import { useEffect, useState } from 'react'
import { navigate } from '../../lib/router'
import { ErrorText } from '../../ui/ui'
import { readerApi, type LibraryItem, type Shelf } from './api'
import { marked } from './found'
import type { Found } from './view'

// WAIT is how long after the last key the text is searched.
const WAIT = 150

// fold is text as searching compares it: lower case, accents taken off.
const fold = (s: string) => s.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase()

// matches says whether an item has every word of q in its title, author,
// file name or the names of its shelves.
export function matches(it: LibraryItem, q: string, shelves: Shelf[]): boolean {
  const words = fold(q).split(/\s+/).filter(Boolean)
  if (!words.length) return true
  const names = shelves.filter((s) => it.shelves.includes(s.id)).map((s) => s.name)
  const hay = fold([it.title, it.author ?? '', it.file.name, ...names].join(' '))
  return words.every((w) => hay.includes(w))
}

type Hit = { file: number; kind: string; title: string; path: string; places: Found[] }

// InText lists the places in the books' text where q's words are.
export function InText({ q }: { q: string }) {
  const [hits, setHits] = useState<Hit[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const words = q.trim()
  useEffect(() => {
    setHits(null)
    setError(null)
    if (words.length < 2) return
    const ctl = new AbortController()
    const t = window.setTimeout(() => {
      readerApi.librarySearch(words, ctl.signal).then((r) => setHits(r.hits as Hit[]), (e) => { if (!ctl.signal.aborted) setError(e) })
    }, WAIT)
    return () => {
      clearTimeout(t)
      ctl.abort()
    }
  }, [words])
  if (error) return <ErrorText error={error} />
  if (!hits?.length) return null
  // open goes to a place with the words shown on it.
  const open = (h: Hit, f: Found) => {
    const at = h.kind === 'pdf' ? `page=${f.page ?? 1}` : f.chapter >= 0 ? `chapter=${f.chapter}` : ''
    navigate(f.link || `/reader/${h.file}?${at}${at ? '&' : ''}q=${encodeURIComponent(words)}`)
  }
  return (
    <section aria-label="In the text" className="library-intext">
      <h2 className="library-head">In the text</h2>
      <ul className="reader-found">
        {hits.flatMap((h) => h.places.map((f, i) => (
          <li key={`${h.file}-${i}`}>
            <button onClick={() => open(h, f)}>
              <span className="reader-mark-where">{h.title} · {h.kind === 'pdf' ? `Page ${f.page ?? 1}` : f.title || (f.chapter >= 0 ? `Part ${f.chapter + 1}` : 'Book')}</span>
              <span className="reader-found-text">{marked(f)}</span>
            </button>
          </li>
        )))}
      </ul>
    </section>
  )
}
