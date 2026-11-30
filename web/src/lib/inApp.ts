// Hearth's native apps (projects/hearth-native) show the screens they do
// not draw themselves yet in a web view whose user agent ends with
// "HearthApp/<version>". There the app draws the frame: its own top bar
// with the screen's name and back, its navigation bar or sidebar, its
// theme. The web page then leaves out its own header (the launcher, the
// search, the bell, the account menu), so the screen reads as part of
// the app and not as a browser inside it, and it follows the device's
// light or dark, as the app around it does.

// inApp is true in a native app's web view. Read once: the user agent
// does not change while the page is open.
export const inApp = /\bHearthApp\/\d/.test(navigator.userAgent)

// markInApp puts data-app="native" on <html> (styles.css drops the
// header's height and the frame's edges there) and the theme to the
// device's, before the first drawing.
export function markInApp() {
  if (!inApp) return
  const root = document.documentElement
  root.dataset.app = 'native'
  root.dataset.theme = root.dataset.theme?.endsWith('contrast') ? root.dataset.theme : 'system'
}

// The app's bridge (window.hearthApp): what a native app asks of a page it
// keeps loaded and hidden for Office opens (projects/hearth-native,
// "Office kept ready"). The app's own Files list is not a page, so the
// head starts the web Files listing gives (screens/office/prime.ts, the
// editor's code and fonts fetched ahead; standby.ts, an editor kept
// ready, on a tablet) are asked for by the app here instead; and an open
// is a move inside this page, which has Hearth's code, the person's data
// and the engine's connection already, not a new page.
type Bridge = {
  /** prepare readies the editor for the office documents the app lists
   *  (names), under prime's own conditions (the admins' switch, the
   *  connection). */
  prepare: (names: string[]) => void
  /** open shows a Hearth address (an Office, PDF or reader path) in
   *  this page. */
  open: (path: string) => void
}

export function installAppBridge(deps: { navigate: (to: string) => void; prepare: (names: string[]) => void }) {
  if (!inApp) return
  const bridge: Bridge = {
    prepare: (names) => { if (Array.isArray(names)) deps.prepare(names.filter((n) => typeof n === 'string')) },
    open: (path) => { if (typeof path === 'string' && path.startsWith('/') && !path.startsWith('//')) deps.navigate(path) },
  }
  ;(window as Window & { hearthApp?: Bridge }).hearthApp = bridge
}
