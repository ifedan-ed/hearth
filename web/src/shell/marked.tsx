// marked draws a search passage with its matched words in <mark>, for
// the header's box (Search.tsx) and the search page alike.
import type { ReactNode } from 'react'
import type { Snippet } from './modules'

export function marked({ text, marks }: Snippet): ReactNode[] {
  const out: ReactNode[] = []
  let at = 0
  for (const [a, b] of marks) {
    out.push(text.slice(at, a), <mark key={a}>{text.slice(a, b)}</mark>)
    at = b
  }
  out.push(text.slice(at))
  return out
}
