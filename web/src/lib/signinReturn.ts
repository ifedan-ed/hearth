// Where the organisation's sign-in brings the person back to. Its round
// trip carries the page's address as `next`, up to 2,048 characters
// (internal/httpapi/sso.go). A longer one (a long mailto: link handed to
// /mail/compose?uri=) waits in this tab's sessionStorage, the round trip
// carries its path alone, and the screen there (Mail) puts the query back
// before it reads it.
const KEY = 'hearth:signin-return'
const MAX = 2048

/** The address to come back to, as the round trip can carry it. */
export function returnPath(): string {
  const back = location.pathname + location.search
  if (back.length <= MAX) return back
  try {
    sessionStorage.setItem(KEY, back)
  } catch {
    // Storage refused: the path alone, without its query.
  }
  return location.pathname
}

/** Signed in at the kept address's path, without a query: the query back. */
export function restoreReturn() {
  let kept: string | null = null
  try {
    kept = sessionStorage.getItem(KEY)
    if (kept) sessionStorage.removeItem(KEY)
  } catch {
    return
  }
  if (kept && !location.search && kept.startsWith(location.pathname + '?')) history.replaceState(null, '', kept)
}
