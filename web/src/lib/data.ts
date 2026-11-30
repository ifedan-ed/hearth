// useData loads what a screen shows and reloads it on demand (after a
// change) or when deps change.
import { useCallback, useEffect, useRef, useState } from 'react'

export function useData<T>(load: () => Promise<T>, deps: unknown[] = []) {
  const [data, setData] = useState<T | null>(null)
  const [error, setError] = useState<unknown>(null)
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const fetchIt = useCallback(load, deps)
  // Loads can overlap (a reload after a change while new deps start their
  // own), and the slower answer must not win: only the latest load's
  // answer is kept, so what is shown always matches the current deps.
  const latest = useRef(0)
  const reload = useCallback(async () => {
    const n = ++latest.current
    try {
      const d = await fetchIt()
      if (n !== latest.current) return
      setData(d)
      setError(null)
    } catch (e) {
      if (n === latest.current) setError(e)
    }
  }, [fetchIt])
  useEffect(() => {
    void reload()
  }, [reload])
  return { data, error, reload, setData }
}
