// markUsable records when the first screen can be used (a performance
// mark the end-to-end tests read to measure time to a usable screen).
import { useEffect } from 'react'

let marked = false
export function useUsable(ready = true) {
  useEffect(() => {
    if (ready && !marked) {
      marked = true
      performance.mark('hearth-usable')
    }
  }, [ready])
}
