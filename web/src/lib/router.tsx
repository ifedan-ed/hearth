// A small router on the History API: the app has a handful of screens, so
// a library's worth of routing would cost more bytes than it saves.
import { useEffect, useState, type AnchorHTMLAttributes, type MouseEvent, type Ref } from 'react'
import { takeNavigation } from './stale'
import { entryFor, isLeaving, isStepping, isUncovered, leavePage, up } from './viewport'

const listeners = new Set<() => void>()

// An editor can hold a route change until its final write completes.
type BeforeRoute = (go: () => void, pop: boolean) => void
const immediate: BeforeRoute = (go) => go()
let change = immediate
export function beforeRoute(check = immediate) { change = check }

// How the address last changed: 'pop' by Back or Forward (the browser's,
// or a screen's own, goBack), 'push' by anything else (a link, the
// navigation). A list reached by 'pop' puts back the place it was left at
// (kept.ts, screens/files/place.ts); a 'push' starts at the top.
// A page loaded again, or come back to by a load, counts as 'pop'.
const loaded = (performance.getEntriesByType?.('navigation')[0] as PerformanceNavigationTiming | undefined)?.type
let how: 'push' | 'pop' = loaded === 'reload' || loaded === 'back_forward' ? 'pop' : 'push'
export const arrival = () => how

// The way back, one rule for every screen: to where the person came from
// inside Hearth, as they left it. The browser's history carries it: the
// state of each page's entry says its number in the visit (at; none on the
// first) and the address of the page before (from). What a screen keeps to
// be found as it was left is by that number (kept.ts).
export const at = (): number => history.state?.at ?? 0
/** cameFrom is the address of the page before this one, '' when nothing of
 * Hearth's was: it was opened from outside, or in a tab of its own. */
export const cameFrom = (): string => history.state?.from ?? ''
const address = () => location.pathname + location.search

// tell hears of a page left, while it still stands, and with now how of the
// one that came (kept.ts). drawn is the number of the page that stands: the
// address may have moved on already.
let tell = (_page: number, _now?: typeof how) => {}
export const watchPages = (w: typeof tell) => { tell = w }
let drawn = at()
let href = address()
let from = cameFrom()

const show = (now: typeof how) => {
  how = now
  drawn = at()
  href = address()
  from = cameFrom()
  listeners.forEach((l) => l())
  tell(drawn, how)
}

/** readdress changes the address of the page on screen without a word to it
 * (a query that has done its work, taken off). */
export function readdress(to: string) {
  href = to
  history.replaceState(history.state, '', to)
}

// A navigation asked for while a page is being left waits for the step
// back to land: it goes on from there.
let waiting: (() => void) | undefined
// An editor has let the page go already: it is not asked again.
let agreed = false

// keep leaves the window where it is (a wiki's tree, whose screen stays and
// only its content changes); every other navigation starts at the top.
// replace takes the place of the page on screen; to the address of the page
// before, that is a step back to it (a panel closed to its list).
export function navigate(to: string, replace = false, keep = false): void {
  if (isLeaving()) { waiting = () => navigate(to, replace, keep); return }
  if (to === address()) return
  if (replace && !keep && cameFrom() === to) return goBack(to)
  change(() => {
    // A newer build of the app is deployed and nothing here would be lost:
    // the address is loaded as a page, which brings it (lib/stale.ts).
    if (takeNavigation(to)) return
    // A meeting's page is its own, outside the app's screens: a
    // notification's link to it is loaded as a page.
    if (/^\/(meet|join)\//.test(to)) return location.assign(to)
    tell(at())
    const entry = replace ? '' : entryFor()
    // Leaving from an open overlay (a menu's link): the overlay's own entry
    // (lib/viewport.ts) gives way to the new address, so back returns to
    // the screen the overlay was opened on.
    if (entry) history[entry]({ at: at() + 1, from: address() }, '', to)
    else readdress(to)
    show('push')
    if (!keep) window.scrollTo(0, 0)
  }, false)
}

/** goBack is every screen's own Back: to the page the person came from, as
 * they left it, and only when there is none in Hearth to parent, the
 * natural place above this one. on: the browser's own Back goes on, once a
 * question has held it, also out of Hearth. */
export function goBack(parent: string, on = false): void {
  if (isLeaving()) return
  if (!at() && !(on && history.length > 1 + up())) return navigate(parent, true)
  change(() => {
    agreed = true
    leavePage()
  }, false)
}

window.addEventListener('popstate', () => {
  if (isStepping()) return
  const go = agreed ? immediate : change
  agreed = false
  go(() => {
    // The entries of one page (its overlays') have one address, the last it
    // had: the one below may still say what a panel closed since showed.
    const last = at() === drawn ? isUncovered() && href : at() === drawn - 1 && from
    if (last) readdress(last)
    tell(drawn)
    show('pop')
    const next = waiting
    waiting = undefined
    next?.()
  }, true)
})

function usePart(part: 'pathname' | 'search') {
  const [value, set] = useState(location[part])
  useEffect(() => {
    const update = () => set(location[part])
    listeners.add(update)
    // A part of the screen drawn with this one may have moved on already:
    // its effects run first.
    update()
    return () => { listeners.delete(update) }
  }, [part])
  return value
}

export const usePath = () => usePart('pathname')
export const useSearch = () => usePart('search')

// match returns the named parts of path for a pattern like "/teams/:id".
export function match(pattern: string, path: string): Record<string, string> | null {
  const parts = (s: string) => s.replace(/\/+$/, '').split('/')
  const p = parts(pattern)
  const s = parts(path)
  if (p.length !== s.length) return null
  const out: Record<string, string> = {}
  for (let i = 0; i < p.length; i++) {
    if (p[i][0] === ':') out[p[i].slice(1)] = decodeURIComponent(s[i])
    else if (p[i] !== s[i]) return null
  }
  return out
}

// Link is an <a> that navigates without a page load (plain clicks only).
// An address elsewhere (https://..., mailto:) is an ordinary link.
// keepScroll leaves the window's scroll as it is (navigate's keep).
export function Link({ href, onClick, ref, keepScroll, ...rest }: AnchorHTMLAttributes<HTMLAnchorElement> & { href: string; ref?: Ref<HTMLAnchorElement>; keepScroll?: boolean }) {
  const click = (e: MouseEvent<HTMLAnchorElement>) => {
    onClick?.(e)
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
    if (/^[a-z][a-z0-9+.-]*:|^\/\//i.test(href)) return
    e.preventDefault()
    navigate(href, false, keepScroll)
  }
  return <a ref={ref} href={href} onClick={click} {...rest} />
}
