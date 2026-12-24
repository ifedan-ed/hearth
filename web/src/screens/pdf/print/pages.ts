// Which pages the Print dialog hands over: all of them, the one in view,
// or some typed as "1-3, 5", and of those the odd or the even ones.
import { parsePages } from '../tools/kit'

export type Choice = { which: 'all' | 'current' | 'some'; text: string; side: 'both' | 'odd' | 'even' }

// chosen is the choice as page numbers, in the document's order and each
// once: null when what is typed is not pages of the document, empty when
// no page is left (the even ones of a document of one page). The page in
// view is that page, odd or even.
export function chosen(c: Choice, page: number, count: number): number[] | null {
  if (c.which === 'current') return [page]
  const pages = c.which === 'all' ? Array.from({ length: count }, (_, i) => i + 1) : parsePages(c.text, count)
  if (!pages || c.side === 'both') return pages
  return pages.filter((n) => (n % 2 === 1) === (c.side === 'odd'))
}
