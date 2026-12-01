// A place found by a search inside a book or across the Library, drawn
// with its matched words marked (Find.tsx, LibrarySearch.tsx).
import type { Found } from './view'

// marked is a place's words with the matched ones in <mark>.
export function marked(f: Found) {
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
