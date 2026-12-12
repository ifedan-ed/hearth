// Internal links to Hearth files in a message's text (/files/id/<id>, the
// "Internal link" a file's sharing panel copies): the share prompt before
// Send asks about these (LinkShare.tsx).

/** The Hearth files a text links to by internal link, by id, once each. */
export function linkedIds(html: string, origin: string): number[] {
  const escaped = origin.replace(/[.*+?^$()|[\]\\{}]/g, '\\$&')
  const at = new RegExp(escaped + '/files/id/(\\d+)', 'g')
  return [...new Set([...html.matchAll(at)].map((m) => Number(m[1])))].filter((n) => Number.isSafeInteger(n) && n > 0)
}
