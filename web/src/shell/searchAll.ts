// The search page's address, which the header's box and the page share:
// the term, the one kind kept to (files, mail; the parameter keeps its
// first name, group) and how far back (when: week, month, year).
export function groupHref(term: string, group?: string, when?: string): string {
  return `/search?q=${encodeURIComponent(term)}${group ? `&group=${encodeURIComponent(group)}` : ''}${when ? `&when=${when}` : ''}`
}
