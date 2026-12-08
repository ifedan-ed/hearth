// Code that cannot be fetched, and a page older than the server's app.
//
// Every screen's code, and many of their parts, is a file of its own,
// named after its contents and fetched on first use. Three things have
// made such a fetch fail on a page that was open:
//
// - A deploy replaced the files, so the page asked for ones that were
//   gone (404). On 2026-12-06 a search from such a page left it blank.
//   The server now keeps earlier builds' files (internal/web, keep.go).
// - The server was restarting, so the proxy answered 503. On 2026-12-08
//   a reply in Mail failed that way on an iPhone, and went on failing
//   after the server was back and the page was loaded again: Safari
//   asked for the failed files no more and reused the failure.
// - The network.
//
// What is done about it: the failed fetch loads the page again at its
// address, once, through an answer that tells the browser to forget its
// cached files for this site (FRESH; internal/web sends Clear-Site-Data
// with it), so a failure the browser kept is gone too. What still fails
// is drawn as a message by the shell's Guard, never as an empty page.
//
// And a page learns that a newer build of the app is deployed, from the
// build the server names on every API answer (seenBuild), and loads
// itself afresh at the person's next move to another screen, when
// nothing on the page would be lost by it (takeNavigation).

// KEY holds when this tab last loaded itself again for missing code.
const KEY = 'hearth-reloaded'

// AGAIN is how long after such a load another is refused: a file that is
// really missing must end at the Guard's message, not in a loop of loads.
const AGAIN = 60_000

// FRESH is the address's mark on such a load: the server answers the
// page with Clear-Site-Data: "cache" (internal/web, FreshMark), and the
// page takes the mark off its address as it starts (cleanAddress).
export const FRESH = '_fresh'

// reloading: this page is on its way out. Whatever else fails meanwhile
// (the same missing file is often asked for by several parts at once) is
// part of the same load, not a failure to show.
let reloading = false

// freshAddress is the page's address with the mark.
function freshAddress(): string {
  const u = new URL(location.href)
  u.searchParams.set(FRESH, '1')
  return u.pathname + u.search + u.hash
}

// cleanAddress takes the mark off the address once the page has come
// (main.tsx, before the app reads the address), so it is never copied,
// kept in history or sent again by a later load.
export function cleanAddress() {
  const u = new URL(location.href)
  if (!u.searchParams.has(FRESH)) return
  u.searchParams.delete(FRESH)
  history.replaceState(history.state, '', u.pathname + u.search + u.hash)
}

// reloadOnce loads the page again for missing code and says whether it
// did (or is already doing so). Not when the device is offline (the load
// would only show the browser's own error page), not twice within AGAIN,
// and not without session storage (blocked: nothing could tell a second
// load from the first).
// (now and load are the tests' to give.)
export function reloadOnce(now = Date.now(), load = () => location.replace(freshAddress())): boolean {
  if (reloading) return true
  try {
    if (!navigator.onLine || now - Number(sessionStorage.getItem(KEY)) < AGAIN) return false
    sessionStorage.setItem(KEY, String(now))
  } catch {
    return false
  }
  reloading = true
  load()
  return true
}

// MISSING are the engines' words for a module that could not be fetched
// (Safari; Chrome; Firefox) and Vite's for a chunk's stylesheet.
const MISSING = /Importing a module script failed|Failed to fetch dynamically imported module|error loading dynamically imported module|Unable to preload CSS/i

// isMissingCode tells a failed fetch of the app's code from any other
// error (which a load of the page would not mend).
export function isMissingCode(e: unknown): boolean {
  const m = (e as { message?: unknown } | null)?.message
  return typeof m === 'string' && MISSING.test(m)
}

// watchCode hears of every chunk that could not be fetched, wherever it
// was asked for (a menu's action importing its dialog has no Guard around
// it): Vite's loader announces each as vite:preloadError before it
// throws. The page loads again, once; the error is left to go its way,
// and whoever catches it meanwhile asks reloadOnce and is told the load
// is under way.
export function watchCode() {
  window.addEventListener('vite:preloadError', () => { reloadOnce() })
}

// --- A newer build ---------------------------------------------------

// own is the build this page came from (the page's data element carries
// it, internal/web); newer, a different one the server has named since.
let own = ''
let newer = ''

// LOADED_FOR holds the build this tab last loaded itself afresh for:
// while a rollout has instances of both builds answering, the page
// loaded for the new one may come from the old, and must not load again
// at every move.
const LOADED_FOR = 'hearth-loaded-for'

export function setOwnBuild(build: string | undefined) {
  own = build ?? ''
}

// seenBuild is told the build named on an API answer (api/client.ts).
export function seenBuild(build: string | null) {
  if (!build || !own) return
  newer = build === own ? '' : build
}

// holds are the page's parts that a load of the page would cost the
// person something: each answers whether it does right now.
const holds = new Set<() => boolean>()

// holdPage registers such a part until the returned function is called.
// With `ask`, leaving the page by any way (closing the tab, a typed
// address) asks the browser's own question while it holds; without, only
// the app's own load for a newer build waits for it.
export function holdPage(busy: () => boolean, ask = false): () => void {
  holds.add(busy)
  const warn = (e: BeforeUnloadEvent) => { if (busy()) e.preventDefault() }
  if (ask) addEventListener('beforeunload', warn)
  return () => {
    holds.delete(busy)
    if (ask) removeEventListener('beforeunload', warn)
  }
}

// typing: the field in use holds text (a message being written, a
// search). Text a screen has not saved is gone with the page.
function typing(): boolean {
  const el = document.activeElement
  if (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) return el.value !== ''
  return el instanceof HTMLElement && el.isContentEditable && (el.textContent ?? '') !== ''
}

// takeNavigation is asked by the router at every move to another address
// of the app: when a newer build is deployed and nothing holds the page,
// it loads the address as a page (the new build's) and answers true; the
// router then does nothing itself. Once per build.
// (load is the tests' to give.)
export function takeNavigation(to: string, load = (to: string) => location.assign(to)): boolean {
  if (!newer || reloading || typing()) return false
  for (const busy of holds) if (busy()) return false
  try {
    if (sessionStorage.getItem(LOADED_FOR) === newer) return false
    sessionStorage.setItem(LOADED_FOR, newer)
  } catch {
    return false
  }
  reloading = true
  load(to)
  return true
}

// forTests puts the module back as a page starts with it.
export function forTests() {
  reloading = false
  own = ''
  newer = ''
  holds.clear()
}
