// Code that cannot be fetched. Every screen's code is a file of its own,
// named after its contents and fetched on first use; a deploy replaces
// them all, so a page opened before one asks for files that are gone
// (404). On 2026-12-06 a search from such a page left it blank: the
// search screen's file was gone and nothing caught the failure.
//
// What is done about it: the failed fetch of a screen loads the page
// again at its address (the page itself is never cached, so it brings
// the new code), once; what still fails is drawn as a message by the
// shell's Guard, never as an empty page.

// KEY holds when this tab last loaded itself again for missing code.
const KEY = 'hearth-reloaded'

// AGAIN is how long after such a load another is refused: a file that is
// really missing must end at the Guard's message, not in a loop of loads.
const AGAIN = 60_000

// reloadOnce loads the page again for missing code and says whether it
// did. Not when the device is offline (the load would only show the
// browser's own error page), not twice within AGAIN, and not without
// session storage (blocked: nothing could tell a second load from the
// first).
// (now and load are the tests' to give.)
export function reloadOnce(now = Date.now(), load = () => location.reload()): boolean {
  try {
    if (!navigator.onLine || now - Number(sessionStorage.getItem(KEY)) < AGAIN) return false
    sessionStorage.setItem(KEY, String(now))
  } catch {
    return false
  }
  load()
  return true
}
