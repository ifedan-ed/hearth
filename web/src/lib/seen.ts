// What a screen last had from the server, kept in memory for this tab: a
// screen opened again draws it at once, and the server is asked as always;
// its answer takes the place of what was drawn (as screens/files/listings.ts
// for folders). Never on disk, and gone with the page: signing out loads a
// new one. For lists and what is only read: an editor starts from the
// server's own answer, never from here, and nothing sealed or of the
// password vault is kept.
import { useCallback, useRef, useState, type Dispatch, type SetStateAction } from 'react'

// MOST is how many lists and pages are kept, the longest unused going first.
const MOST = 80
const kept = new Map<string, unknown>()

/** see remembers what key last was; undefined or null forgets it. */
export function see(key: string, v: unknown) {
  kept.delete(key)
  if (v == null) return
  kept.set(key, v)
  if (kept.size > MOST) kept.delete(kept.keys().next().value!)
}

/** forget drops what was remembered under keys that start so. The API client
 *  forgets the part of Hearth that was written to ("forms:" for a change
 *  under /forms), so that one's own change is never followed by the old
 *  thing: a list on another screen than its items has such a key. */
export function forget(start: string) {
  for (const k of kept.keys()) if (k.startsWith(start)) kept.delete(k)
}

export function seen<T>(key: string): T | undefined {
  const v = kept.get(key)
  if (v !== undefined) see(key, v)
  return v as T | undefined
}

/** useSeen is state that starts from what key last was in this tab (none the
 *  first time; the same object at every draw). With another key it is that
 *  one's at once, never the one's before. keep says what of it to remember. */
export function useSeen<T>(key: string, none: T, keep: (v: T) => unknown = (v) => v): [T, Dispatch<SetStateAction<T>>] {
  const [held, setHeld] = useState(() => ({ of: key, v: seen<T>(key) ?? none }))
  const v = held.of === key ? held.v : seen<T>(key) ?? none
  const now = useRef({ key, v, none, keep })
  now.current = { key, v, none, keep }
  const set = useCallback((next: SetStateAction<T>) => {
    // An earlier key's is only remembered: what is shown is another's.
    const { v, none, keep } = now.current, shown = now.current.key === key
    const to = next instanceof Function ? next(shown ? v : seen<T>(key) ?? none) : next
    if (key) see(key, keep(to))
    if (!shown) return
    now.current.v = to
    setHeld({ of: key, v: to })
  }, [key])
  return [v, set]
}
