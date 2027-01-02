// The folder path as text, in place of the breadcrumb (Browser.tsx), on
// a computer: the whole path selected, to copy, paste over or type.
// Enter goes there, Escape or a press elsewhere puts the crumbs back.
// While typing, the folders in the folder being typed are offered below
// the field (any case); Tab completes the first or the chosen one. A
// path that is not there keeps the text and says so under it.
//
// A chunk of its own, fetched the first time the field is opened: Files
// loads and lists as fast as without it. Nothing is asked of the server
// until the person types.
import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent } from 'react'
import { api, ApiError, wordsOf, type Schemas } from '../../api/client'
import { navigate } from '../../lib/router'
import { filesApi } from './fapi'
import { basename, join, parent, routeOf } from './paths'
import { asPath, offered, splitTyped, type Entry } from './pathtext'

// TYPING_MS: the pause in typing before the typed folder is read, so a
// burst of letters asks once.
const TYPING_MS = 150

// A folder as read for the field: its path as named (any case typed is
// put right by the server's answer) and what is in it; null when it is
// not there. A folder that could not be read for any other reason (no
// connection) is neither: that is thrown, and asked again when wanted.
type Listing = { path: string; entries: Entry[] } | null

const absent = (e: unknown) => e instanceof ApiError && e.status >= 400 && e.status < 500

export default function PathField({ dir, onClose }: { dir: string; onClose: (refocus: boolean) => void }) {
  const input = useRef<HTMLInputElement>(null)
  const [text, setText] = useState(dir)
  // typed: offers show only once the person types (the path as opened
  // would only offer the open folder's own name).
  const [typed, setTyped] = useState(false)
  // offers: the folders offered, in at (the typed folder as it is named),
  // for a text: while a newer one waits for its own, no key takes one.
  const [{ at: offersAt, names: offers, text: offersFor }, setOffered] = useState<{ at: string; names: string[]; text: string }>({ at: '/', names: [], text: '' })
  const [active, setActive] = useState(-1)
  const [error, setError] = useState('')
  const busy = useRef(false)

  // Folders read while the field is open: each is read once, however many
  // letters are typed in it. Only answers are kept, so a read cancelled
  // by the next keystroke is asked again when wanted.
  const listings = useRef(new Map<string, Listing>())
  const listing = async (p: string, signal?: AbortSignal): Promise<Listing> => {
    if (listings.current.has(p)) return listings.current.get(p)!
    try {
      const r = await api<Schemas['ListOutputBody']>('GET', `/files/list?path=${encodeURIComponent(p)}`, undefined, { signal })
      const l = { path: r.folder.path, entries: r.children.map((c) => ({ name: c.name, isDir: c.isDir })) }
      listings.current.set(p, l)
      return l
    } catch (e) {
      if (signal?.aborted || !absent(e)) throw e
      listings.current.set(p, null)
      return null
    }
  }

  // found: typed folders resolved for the offers, by what was typed.
  const found = useRef(new Map<string, string | null>())

  // resolve is the path as it is in one's tree, or null when it is not
  // there: as typed when it is; else its folder, resolved so, holding
  // the last part in another case ("/documents/TAXES" finds
  // "/Documents/Taxes"). Any head that exists as typed is taken as it is,
  // so a shared item's "/:shared/<id>" needs no rule of its own. Only a
  // path typed in another case than its folders' reads their parents.
  const resolve = async (p: string, signal?: AbortSignal): Promise<string | null> => {
    if (p === '/') return p
    const it = await filesApi.stat(p).catch((e) => { if (absent(e)) return null; throw e })
    if (it) return it.path
    if (signal?.aborted) return null
    const at = await resolve(parent(p), signal)
    const names = at ? (await listing(at, signal))?.entries : null
    const part = basename(p).toLowerCase()
    const hit = names?.find((n) => n.name.toLowerCase() === part)
    return hit ? join(at!, hit.name) : null
  }

  // Focus and select at once, in the press or key that opened the field.
  useLayoutEffect(() => {
    input.current?.focus()
    input.current?.select()
  }, [])

  // The offers for what is typed now: after a pause, the folder it names
  // is read (one request; its parents only when it was typed in another
  // case), and the next keystroke cancels a read still on its way.
  useEffect(() => {
    if (!typed) return
    const stop = new AbortController()
    const { dir: at, prefix } = splitTyped(text)
    const show = (l: Listing) => {
      setOffered({ at: l?.path ?? '/', names: l ? offered(l.entries, prefix) : [], text })
      setActive(-1)
    }
    const timer = setTimeout(() => {
      void (async () => {
        let l = await listing(at, stop.signal)
        if (!l && !stop.signal.aborted) {
          // Typed in another case: found once, then kept for the next letters.
          let real = found.current.get(at)
          if (real === undefined) {
            real = await resolve(at, stop.signal)
            if (!stop.signal.aborted) found.current.set(at, real)
          }
          l = real ? await listing(real, stop.signal) : null
        }
        if (!stop.signal.aborted) show(l)
      })().catch(() => {})
    }, listings.current.get(at) ? 0 : TYPING_MS)
    return () => {
      clearTimeout(timer)
      stop.abort()
    }
    // listing and resolve read refs only.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [text, typed])

  // complete puts an offered folder in place of the part being typed,
  // with a "/" after it so the next part's offers follow; the folders
  // before it are written as they are named.
  const complete = (name: string) => {
    setText(join(offersAt, name) + '/')
    setError('')
  }

  const go = async (p: string) => {
    if (busy.current) return
    busy.current = true
    let real: string | null = null
    let why = 'Not found'
    try {
      real = await resolve(asPath(p))
    } catch (e) {
      why = wordsOf(e)
    }
    busy.current = false
    if (!real) {
      setError(why)
      setOffered((o) => ({ ...o, names: [] }))
      input.current?.focus()
      return
    }
    onClose(true)
    if (real !== dir) navigate(routeOf(real))
  }

  const key = (e: KeyboardEvent<HTMLInputElement>) => {
    // The list's own keys (Ctrl+A, Delete, arrows) stay in the field.
    e.stopPropagation()
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'l') {
      // Ctrl+L again selects the path, not the browser's address.
      e.preventDefault()
      input.current?.select()
    } else if (e.key === 'Escape') {
      e.preventDefault()
      onClose(true)
    } else if (e.key === 'Enter') {
      e.preventDefault()
      if (active >= 0 && offers[active] && offersFor === text) void go(join(offersAt, offers[active]))
      else void go(text)
    } else if (e.key === 'Tab' && !e.shiftKey && offers.length > 0) {
      e.preventDefault()
      if (offersFor === text) complete(offers[Math.max(0, active)])
    } else if ((e.key === 'ArrowDown' || e.key === 'ArrowUp') && offers.length > 0) {
      e.preventDefault()
      const n = offers.length
      setActive((a) => (e.key === 'ArrowDown' ? (a + 1) % n : (a <= 0 ? n - 1 : a - 1)))
    }
  }

  const listOpen = offers.length > 0 && !error
  return (
    <div className="path-field" onBlur={(e) => { if (!e.currentTarget.contains(e.relatedTarget as Node | null)) onClose(false) }}>
      {/* .field: the shared look of a text box (styles.css, "Fields"). */}
      <div className="field path-box">
      <input
        ref={input} type="text" className="path-input" aria-label="Path" value={text}
        role="combobox" aria-expanded={listOpen} aria-controls="path-offers" aria-autocomplete="list"
        aria-activedescendant={listOpen && active >= 0 ? `path-offer-${active}` : undefined}
        aria-invalid={!!error} aria-describedby={error ? 'path-error' : undefined}
        autoComplete="off" autoCapitalize="off" autoCorrect="off" spellCheck={false} enterKeyHint="go"
        onChange={(e) => { setText(e.target.value); setTyped(true); setError('') }} onKeyDown={key}
      />
      </div>
      {listOpen && (
        <ul className="popover path-offers" id="path-offers" role="listbox" aria-label="Folders">
          {offers.map((name, i) => (
            <li key={name} id={`path-offer-${i}`} role="option" aria-selected={i === active}
              onMouseDown={(e) => { e.preventDefault(); complete(name) }}>{name}</li>
          ))}
        </ul>
      )}
      {error && <div className="popover path-error" id="path-error" role="alert">{error}</div>}
    </div>
  )
}
