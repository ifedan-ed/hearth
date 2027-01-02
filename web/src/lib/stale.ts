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
// with it), so a failure the browser kept is gone too. The load waits
// until the server answers (whenBack). What still fails is drawn as a
// message by the shell's Guard, never as an empty page.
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

// leaving: the person is leaving the page (a link to elsewhere, a typed
// address, a reload). The browser stops the code still being fetched,
// and each stopped fetch reads as missing code; a load of the page then
// took the person's own navigation from them (the browser tests,
// 2026-12-09: a page.goto "interrupted by another navigation to
// ...?_fresh=1" in WebKit and Chromium, a reload aborted in Firefox).
// Set as the page is about to go (beforeunload); a press or a key after
// it means the page stayed (its own question kept it), and clears it.
let leaving = false

// marked is the page's address with the mark (on) or without it.
function marked(on: boolean): URL {
  const u = new URL(location.href)
  if (on) u.searchParams.set(FRESH, '1')
  else u.searchParams.delete(FRESH)
  return u
}

// cleanAddress takes the mark off the address once the page has come
// (main.tsx, before the app reads the address), so it is never copied,
// kept in history or sent again by a later load.
export function cleanAddress() {
  if (location.search.includes(FRESH)) history.replaceState(history.state, '', marked(false))
}

// reloadOnce loads the page again for missing code and says whether it
// did (or is already doing so). Not twice within AGAIN, and not without
// session storage (blocked: nothing could tell a second load from the
// first). Offline too: the load waits for the network (whenBack), where
// it once refused, as its load would only have shown the browser's own
// error page.
// (now and load are the tests' to give.)
export function reloadOnce(now = Date.now(), load: () => void = whenBack): boolean {
  // Leaving: the failure is the leave's, and the page is going anyway.
  if (reloading || leaving) return true
  try {
    if (now - Number(sessionStorage.getItem(KEY)) < AGAIN) return false
    sessionStorage.setItem(KEY, String(now))
  } catch {
    return false
  }
  reloading = true
  load()
  return true
}

// whenBack loads the page again once the server answers for its
// address. Code mostly cannot be fetched because the server cannot be
// reached (it is restarting, or the network is away), and a load of the
// page asked for at that moment is lost: Safari stays on the page as it
// is, with the failed code never asked for again and this module sure a
// load is under way, so a launcher whose code was fetched ahead in that
// moment never opened (deploy-pages.spec on the iPhone, 2026-12-10);
// Chrome leaves the app for its own error page. So the address is asked
// for first, again after a second and then at up to 15 seconds apart,
// and the page goes to it when the server answers (with the page itself,
// never a proxy's error). An answer at once is the load of what the
// person just asked for (a screen opened from the header's search box,
// which keeps the focus: search-states.spec), so it goes then; once the
// page has had to wait, never from under a field in use since, nor what
// is not saved yet or a call (holdPage).
// (wait above its first 500 ms: the page has waited.)
let wait = 500
export function whenBack() {
  // (Asked without the mark: the answer with it clears the cache, which
  // is the load's to do, once. Never answered from the browser's cache:
  // internal/web sends the page as no-store. Not yet: thrown, and asked
  // again.)
  fetch(location.href).then((r) => {
    if (!r.ok || (wait > 500 && inUse())) throw 0
    location.replace(marked(true))
  }).catch(() => setTimeout(whenBack, (wait = Math.min(wait * 2, 15e3))))
}

// MISSING are the engines' words for a module that could not be fetched
// (Safari: "Importing a module script failed"; Chrome: "Failed to fetch
// dynamically imported module"; Firefox: "error loading dynamically
// imported module") and Vite's for a chunk's stylesheet ("Unable to
// preload CSS").
// (Each by its shortest part that is theirs alone: the first page's
// size.)
const MISSING = /script failed|imported module|preload CSS/

// isMissingCode tells a failed fetch of the app's code from any other
// error (which a load of the page would not mend). A message that is no
// string is read as test reads any value ("undefined", "[object
// Object]"), matching none.
export const isMissingCode = (e: unknown) => MISSING.test((e as Error | null)?.message as string)

// watchCode hears of every chunk that could not be fetched, wherever it
// was asked for (a menu's action importing its dialog has no Guard around
// it): Vite's loader announces each as vite:preloadError before it
// throws. The page loads again, once; the error is left to go its way,
// and whoever catches it meanwhile asks reloadOnce and is told the load
// is under way. Not while a field is in use: code is also fetched ahead
// of its use (the search's, when its box takes the focus), and a load
// then would take the page from under what is being typed; the screen
// that needs the code loads the page when it is opened.
//
// Only for missing code (the event's payload is the error): the loader
// also announces whatever the code did with the module in the same
// expression, since the build folds import(x).then(use) into the
// loader's own call. A PDF's outline read from a document already
// closed threw there, and a save in the PDF workspace ended in a load
// of the page that took its "Saved" (pdf-detect.spec, 2026-12-10).
export function watchCode() {
  window.addEventListener('vite:preloadError', (e) => { if (isMissingCode((e as Event & { payload?: unknown }).payload) && !typing()) reloadOnce() })
  // One handler for the three (the first page's size): about to go, or
  // a press or a key after it.
  const leave = (e: Event) => { leaving = e.type === 'beforeunload' }
  for (const k of ['beforeunload', 'pointerdown', 'keydown']) addEventListener(k, leave, true)
}

// --- A newer build ---------------------------------------------------

// newer: the server has named a build other than this page's own, which
// the page's data element carries (internal/web).
let newer = false

// seenBuild is told the build named on an API answer (api/client.ts);
// an answer that names none (a proxy's own) says nothing either way.
export function seenBuild(build: string | null) {
  if (build) newer = build !== document.getElementById('boot')?.dataset.build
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

// typing: a field is in use (a message being written, a search). Text
// a screen has not saved is gone with the page.
const typing = () => !!document.activeElement?.matches('input,textarea,[contenteditable]')
const inUse = () => typing() || [...holds].some((busy) => busy())

// takeNavigation is asked by the router at every move to another address
// of the app: when a newer build is deployed and nothing holds the page,
// it loads the address as a page (the new build's) and answers true; the
// router then does nothing itself. The page that comes names its own
// build, so this ends with the first page the new build serves.
// (load is the tests' to give.)
export function takeNavigation(to: string, load = (to: string) => location.assign(to)): boolean {
  // Only a path of this site is loaded as a page: location.assign would
  // follow any address (another site's, javascript:), which the
  // router's own pushState refuses. "//host" and "/\host" are another
  // site's, and a browser drops tabs and line ends before it reads one.
  if (!/^\/(?![/\\])[^\t\n\r]*$/.test(to)) return false
  if (!newer || reloading || inUse()) return false
  reloading = true
  load(to)
  return true
}

// forTests puts the module back as a page starts with it.
export function forTests() {
  reloading = false
  wait = 500
  leaving = false
  newer = false
  holds.clear()
}
