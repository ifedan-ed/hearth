// useData loads what a screen shows and reloads it on demand (after a
// change) or when deps change.
//
// key, when given, names what is loaded (with its deps in it): shown before
// in this tab, it is drawn at once from memory (lib/seen.ts) and loaded all
// the same.
import { useCallback, useEffect, useRef, useState } from 'react'
import { see, useSeen } from './seen'

export function useData<T>(load: () => Promise<T>, deps: unknown[] = [], key = '') {
  const [data, setData] = useSeen<T | null>(key, null)
  const [error, setError] = useState<unknown>(null)
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const fetchIt = useCallback(load, deps)
  // Loads can overlap (a reload after a change while new deps start their
  // own), and the slower answer must not win: only the latest load's
  // answer is kept, so what is shown always matches the current deps.
  const latest = useRef(0)
  const ask = useCallback(async () => {
    const n = ++latest.current
    try {
      const d = await fetchIt()
      if (n !== latest.current) return
      setData(d)
      setError(null)
    } catch (e) {
      if (n !== latest.current) return
      // Taken away or deleted: not drawn from memory next time.
      if ([403, 404, 410].includes((e as { status?: number } | null)?.status ?? 0)) see(key, null)
      setError(e)
    }
  }, [fetchIt, setData, key])
  useEffect(() => {
    void ask()
  }, [ask])
  // A reload held from an earlier draw (an action still running while the
  // words searched for change) asks for what is shown now: asking for the
  // earlier would drop the answer the screen waits for.
  const now = useRef(ask)
  now.current = ask
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const reload = useCallback(() => now.current(), [ask])
  return { data, error, reload, setData }
}
