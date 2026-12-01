// Find: searching inside the book or PDF being read, in the side panel.
// The server searches (internal/reader find.go: a book's chapters, a
// PDF's pages through the content index), so nothing is fetched to the
// browser but the results: every place, in order, with the words around
// it. A result goes there and shows the words on the page.
import { useEffect, useRef, useState } from 'react'
import { ErrorText, Loading } from '../../ui/ui'
import { readerApi, type Search } from './api'
import { showFound } from './text'
import type { Found } from './view'

type Props = {
  id: number
  epub: boolean
  chapters: string[]
  onPick: (f: Found) => void
}

// WAIT is how long after the last key a search starts.
const WAIT = 300

// last keeps each file's last search while the panel is closed (on a
// phone it closes on each pick), so it opens again as it was.
const last = new Map<number, { q: string; s: Search }>()

export default function Find({ id, epub, chapters, onPick }: Props) {
  const [q, setQ] = useState(() => last.get(id)?.q ?? '')
  const [result, setResult] = useState<{ q: string; s: Search } | null>(() => last.get(id) ?? null)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const asked = useRef(0)
  const input = useRef<HTMLInputElement>(null)

  useEffect(() => {
    input.current?.select()
  }, [])

  // Searches as one types (a pause after the last key); only the latest
  // answer is kept.
  useEffect(() => {
    const words = q.trim()
    if (words === last.get(id)?.q) return
    // A new search takes the last one's words off the page.
    showFound([])
    if (words.length < 2) {
      setResult(null)
      last.delete(id)
      return
    }
    const n = ++asked.current
    const t = window.setTimeout(() => {
      setBusy(true)
      readerApi.find(id, words).then((s) => {
        if (n !== asked.current) return
        setResult({ q: words, s })
        last.set(id, { q: words, s })
        setError(null)
      }, (e) => n === asked.current && setError(e)).finally(() => n === asked.current && setBusy(false))
    }, WAIT)
    return () => clearTimeout(t)
  }, [id, q])

  const where = (f: Found) => (epub ? chapters[f.chapter] || `Part ${f.chapter + 1}` : `Page ${f.page}`)
  const s = result?.s
  return (
    <div className="reader-find">
      <form role="search" onSubmit={(e) => e.preventDefault()}>
        <input ref={input} type="search" aria-label={epub ? 'Find in book' : 'Find in PDF'} placeholder="Find" value={q}
          onChange={(e) => setQ(e.target.value)} enterKeyHint="search" maxLength={200} />
      </form>
      <ErrorText error={error} />
      {busy && !s && <Loading />}
      {s && s.state !== 'ready' && <p className="muted">{notReady(s)}</p>}
      {s && s.state === 'ready' && (
        <>
          <p className="muted reader-find-count" role="status">
            {s.found.length === 0 ? 'Not found' : `${s.found.length}${s.more ? '+' : ''} ${s.found.length === 1 ? 'place' : 'places'}`}
          </p>
          <ol className="reader-found">
            {s.found.map((f, i) => (
              <li key={i}>
                <button onClick={() => onPick(f)}>
                  <span className="reader-mark-where">{where(f)}</span>
                  <span className="reader-found-text">{marked(f)}</span>
                </button>
              </li>
            ))}
          </ol>
        </>
      )}
    </div>
  )
}

// notReady says why a PDF cannot be searched yet (internal/index Inside).
function notReady(s: Search): string {
  switch (s.state) {
    // Waiting with a reason: a scan, waiting for text recognition.
    case 'waiting': return s.reason ? 'This PDF has no text to search yet' : 'This PDF\'s text is still being read'
    case 'skipped': return 'This PDF\'s text is not searchable' + (s.reason ? `: ${s.reason}` : '')
    case 'failed': return 'This PDF\'s text could not be read'
    default: return 'Searching inside files is off on this server'
  }
}

// marked is a result's text with its matched words in <mark>.
function marked(f: Found) {
  const out: React.ReactNode[] = []
  let at = 0
  for (const [a, b] of f.marks ?? []) {
    if (a > at) out.push(f.text.slice(at, a))
    out.push(<mark key={a}>{f.text.slice(a, b)}</mark>)
    at = b
  }
  out.push(f.text.slice(at))
  return out
}
