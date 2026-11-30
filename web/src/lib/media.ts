// useMedia follows a CSS media query, so a screen can change its layout
// (a phone's tabs, a desktop's columns) when the window crosses a width.
import { useEffect, useState } from 'react'

export function useMedia(query: string): boolean {
  const [m, setM] = useState(() => matchMedia(query).matches)
  useEffect(() => {
    const mq = matchMedia(query)
    const f = () => setM(mq.matches)
    f()
    mq.addEventListener('change', f)
    return () => mq.removeEventListener('change', f)
  }, [query])
  return m
}

// usePhone: the width at which screens take their phone layout (the same
// 720 px as the stylesheets' phone rules).
export const usePhone = () => useMedia('(max-width: 720px)')
