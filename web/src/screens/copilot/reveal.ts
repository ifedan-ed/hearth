// Showing what the Copilot opens. The panel (Panel.tsx) covers the app on
// a phone and in a narrow window, so a link opened from it (a card's
// Open, a citation, a source) would change the screen under it and seem
// to do nothing. The panel therefore steps aside (minimises, keeping its
// chat) whenever it covers the app and something is opened from it;
// beside the app, on a wide screen, it stays, and the file opens next
// to it. Links inside the panel are caught by the panel itself; actions
// that open something from outside it (a toast's Show, after Save as)
// call revealOpened.

let current: (() => void) | null = null

/** setRevealer is the open panel's way of stepping aside (null: none open). */
export function setRevealer(f: (() => void) | null) {
  current = f
}

/** revealOpened makes what was just opened visible: the panel steps aside if it covers it. */
export function revealOpened() {
  current?.()
}

/** covers says whether the panel (an element inside it) lies over the app's screen. */
export function covers(inside: Element | null): boolean {
  const panel = inside?.closest('.side-panel')
  const app = document.querySelector('.shell-body')
  if (!panel || !app) return false
  return panel.getBoundingClientRect().left < app.getBoundingClientRect().right - 1
}

/** opensInApp says whether a click follows a link within Hearth in this tab. */
export function opensInApp(e: MouseEvent | React.MouseEvent): boolean {
  if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return false
  const a = (e.target as Element | null)?.closest?.('a[href]') as HTMLAnchorElement | null
  return !!a && (!a.target || a.target === '_self') && a.origin === location.origin
}

/** external says whether a link opens outside Hearth (a web page, a paper): in a new tab, so the chat stays. */
export const external = (link: string) => /^[a-z][a-z0-9+.-]*:|^\/\//i.test(link)
