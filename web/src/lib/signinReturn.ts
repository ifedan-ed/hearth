// Where signing in brings the person back to. Most ways in leave the
// address as it is; these three leave the page and need it kept:
//
// - The organisation's sign-in: its round trip carries the page's address
//   as `next`, up to 2,048 characters (internal/httpapi/sso.go). A longer
//   one (a long mailto: link handed to /mail/compose?uri=) goes as its
//   path alone, and the screen there (Mail) puts the query back before it
//   reads it. A refused round trip comes back to the start page, and an
//   account to link first to a page of its own: both put the address back.
// - Switch account (shell/NoAccess.tsx), where signing out goes through
//   the organisation's provider and ends at the start page.
// - A mailed link (a sign-in code's, a reset's, a new account's), which
//   opens in a new tab: this browser keeps the address the mail was asked
//   for from.
//
// The first two are the tab's (sessionStorage). Each is used once, and
// not at all when it is old.
const TAB = 'hearth:signin-return'
const MAILED = 'hearth:signin-return-mailed'
const MAX = 2048
const TAB_TTL = 15 * 60_000
const MAILED_TTL = 60 * 60_000

type Kept = { to: string; at: number; switched?: boolean }

const here = () => location.pathname + location.search

function keep(store: () => Storage, key: string, k: Omit<Kept, 'at'>) {
  try {
    store().setItem(key, JSON.stringify({ ...k, at: Date.now() }))
  } catch { /* storage refused: the start page then */ }
}

// take reads a kept address and forgets it.
function take(store: () => Storage, key: string, ttl: number): Kept | null {
  try {
    const raw = store().getItem(key)
    if (!raw) return null
    store().removeItem(key)
    const k = JSON.parse(raw) as Kept
    // A path of this site only, as it was written.
    return typeof k.to === 'string' && /^\/(?![/\\])/.test(k.to) && Date.now() - k.at < ttl ? k : null
  } catch {
    return null
  }
}

const tab = () => sessionStorage
const browser = () => localStorage
const show = (to: string) => history.replaceState(null, '', to)

/** The address to come back to, as the round trip can carry it. */
export function returnPath(): string {
  keep(tab, TAB, { to: here() })
  return here().length <= MAX ? here() : location.pathname
}

/** Signed in at the kept address's path, without a query: the query back. */
export function restoreReturn() {
  const kept = take(tab, TAB, TAB_TTL)
  if (kept && !location.search && kept.to.startsWith(location.pathname + '?')) show(kept.to)
}

/** The round trip came back to a page of its own (refused, or an account
 *  to link): the address it left from, or the start page. */
export function returnFromTrip() {
  show(take(tab, TAB, TAB_TTL)?.to ?? '/')
}

/** Switch account is leaving this address. */
export function keepForSwitch() {
  keep(tab, TAB, { to: here(), switched: true })
}

/** The sign-in page opens: after Switch account, at the address left. */
export function returnFromSwitch() {
  const kept = take(tab, TAB, TAB_TTL)
  if (kept?.switched && location.pathname === '/') show(kept.to)
}

/** A mail with a link back into this browser is being asked for. */
export function keepForMail() {
  keep(browser, MAILED, { to: here() })
}

/** Signed in by that mail's link: the address it was asked for from. */
export function returnFromMail() {
  const kept = take(browser, MAILED, MAILED_TTL)
  if (kept) show(kept.to)
}
