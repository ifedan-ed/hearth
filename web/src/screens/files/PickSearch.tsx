// A search by name over all of one's files, for the pickers that otherwise
// go one folder at a time (pick.tsx's PickFiles, signing's PdfPicker).
// The field looks like the app's other search fields (.search-field); the
// answer is the files the picker would accept, each with its folder.
import { useEffect, useState } from 'react'
import { Icon } from '../../ui/icons'
import { filesApi, type Item } from './fapi'

// How long typing must pause before the server is asked.
const PAUSE = 250
// Asked for more than the twenty the header shows: folders and files the
// picker refuses are dropped from the answer afterwards.
const ASK = 100

/**
 * The files whose names match q and that accept takes: null when q is
 * empty (the folder view shows), or while the first answer is on its way.
 * A newer q replaces an older answer; a late reply to an older q is dropped.
 */
export function useNameSearch(q: string, accept: (it: Item) => boolean) {
  const [hits, setHits] = useState<Item[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const words = q.trim()
  useEffect(() => {
    setError(null)
    if (!words) { setHits(null); return }
    let gone = false
    const t = setTimeout(() => {
      filesApi.search(words, ASK).then(
        (r) => { if (!gone) setHits((r.items ?? []).filter((it) => !it.isDir && accept(it))) },
        (e) => { if (!gone) setError(e) })
    }, PAUSE)
    return () => { gone = true; clearTimeout(t) }
    // accept is a new function on each render of most callers; the rule
    // it applies does not change while a picker is open.
  }, [words])
  return { searching: !!words, hits, error }
}

/** The field: Enter takes the first result (onEnter). */
export function PickSearchField({ q, setQ, onEnter, className = '' }: {
  q: string; setQ: (q: string) => void; onEnter: () => void; className?: string
}) {
  return (
    <div className={`search-field pick-search ${className}`} role="search">
      <Icon name="search" size={16} />
      <input type="search" aria-label="Search by name" placeholder="Search" value={q} maxLength={200} enterKeyHint="search"
        autoComplete="off" onChange={(e) => setQ(e.target.value)}
        onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); onEnter() } }} />
    </div>
  )
}
