// A search by name over all of one's files, for the pickers that otherwise
// go one folder at a time (pick.tsx's PickFiles, signing's PdfPicker).
// The field looks like the app's other search fields (.search-field); the
// answer is the files the picker would accept, each with its folder.
import { useCallback, useEffect, useRef, useState } from 'react'
import { Icon } from '../../ui/icons'
import { filesApi, type Item } from './fapi'

// How long typing must pause before the server is asked.
const PAUSE = 250
// Asked for more than the twenty the header shows: folders and files the
// picker refuses are dropped from the answer afterwards.
const ASK = 100

// One question to the server: the words it is for, and its answer.
type Asked = { words: string; ctl: AbortController; done: Promise<Item[]> }

/**
 * The files whose names match q and that accept takes. hits is what the
 * list shows: null when q is empty (the folder view shows) or before the
 * first answer; while newer words wait for theirs, the last answer stays
 * on screen rather than a flash of loading. Typing waits PAUSE before
 * asking, and a question for words no longer in the field is cancelled
 * (AbortController), so a late reply never replaces a newer one.
 *
 * now() is for Enter: it skips the pause and gives the files of the words
 * now in the field, never the answer to earlier words, asking at once if
 * theirs is not here yet (a question already on its way for them is
 * reused, never sent twice).
 */
export function useNameSearch(q: string, accept: (it: Item) => boolean) {
  const [answer, setAnswer] = useState<{ words: string; items: Item[] } | null>(null)
  const [failed, setFailed] = useState<{ words: string; error: unknown } | null>(null)
  const words = q.trim()
  const asked = useRef<Asked | null>(null)
  // accept is a new function on each render of most callers; the rule it
  // applies does not change while a picker is open, so the latest is used.
  const rule = useRef(accept)
  rule.current = accept

  const ask = useCallback((w: string): Promise<Item[]> => {
    if (asked.current?.words === w) return asked.current.done
    asked.current?.ctl.abort()
    const ctl = new AbortController()
    const done = filesApi.search(w, ASK, ctl.signal).then((r) => (r.items ?? []).filter((it) => !it.isDir && rule.current(it)))
    asked.current = { words: w, ctl, done }
    done.then(
      (items) => { if (!ctl.signal.aborted) { setAnswer({ words: w, items }); setFailed(null) } },
      (error) => {
        if (ctl.signal.aborted) return
        // Forgotten, so that Enter asks again.
        asked.current = null
        setFailed({ words: w, error })
      })
    return done
  }, [])

  useEffect(() => {
    // Words changed: a question for other words is of no use any more.
    if (asked.current && asked.current.words !== words) { asked.current.ctl.abort(); asked.current = null }
    // Cleared: the next words start from nothing, not the last answer.
    if (!words) { setAnswer(null); return }
    const t = setTimeout(() => { ask(words).catch(() => {}) }, PAUSE)
    return () => clearTimeout(t)
  }, [words, ask])
  // Closed: nothing left on its way.
  useEffect(() => () => asked.current?.ctl.abort(), [])

  const hits = words ? answer?.items ?? null : null
  const error = failed && failed.words === words ? failed.error : null
  const now = useCallback((): Promise<Item[]> => {
    if (!words) return Promise.resolve([])
    if (answer?.words === words) return Promise.resolve(answer.items)
    return ask(words)
  }, [words, answer, ask])
  return { searching: !!words, hits, error, now }
}

/** The field: Enter takes the first result of the words in it (onEnter, with the search's now()). */
export function PickSearchField({ q, setQ, onEnter, label = 'Search by name' }: {
  q: string; setQ: (q: string) => void; onEnter: () => void; label?: string
}) {
  return (
    <div className="search-field pick-search" role="search">
      <Icon name="search" size={16} />
      <input type="search" aria-label={label} placeholder="Search" value={q} maxLength={200} enterKeyHint="search"
        autoComplete="off" onChange={(e) => setQ(e.target.value)}
        onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); onEnter() } }} />
    </div>
  )
}
