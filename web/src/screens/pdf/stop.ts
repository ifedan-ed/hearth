// useStop gives a dialog's request its signal: closing the dialog stops
// the work, and its late answer no longer opens what was cancelled.
import { useEffect, useRef } from 'react'

export function useStop(): () => AbortSignal {
  const stop = useRef<AbortController>(undefined)
  useEffect(() => () => stop.current?.abort(), [])
  return () => (stop.current = new AbortController()).signal
}
