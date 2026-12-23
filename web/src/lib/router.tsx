// A small router on the History API: the app has a handful of screens, so
// a library's worth of routing would cost more bytes than it saves.
import { useEffect, useState, type AnchorHTMLAttributes, type MouseEvent, type Ref } from 'react'
import { takeNavigation } from './stale'
import { replaceOnNavigate } from './viewport'

const listeners = new Set<() => void>()

// An editor can hold a route change until its final write completes.
type BeforeRoute = (go: () => void, pop: boolean) => void
const immediate: BeforeRoute = (go) => go()
let change = immediate
export function beforeRoute(check = immediate) { change = check }

// How the address last changed: 'pop' by Back or Forward, 'return' by a
// screen's own way back to where it was opened from (an editor's back
// arrow: navigate's back), 'push' by anything else (a link, the
// navigation). A list reached by 'pop' or 'return' may put back the
// place it was left at (screens/files/place.ts); a 'push' starts at the top.
// A page loaded again, or come back to by a load, counts as 'pop'.
const loaded = (performance.getEntriesByType?.('navigation')[0] as PerformanceNavigationTiming | undefined)?.type
let how: 'push' | 'pop' | 'return' = loaded === 'reload' || loaded === 'back_forward' ? 'pop' : 'push'
export const arrival = () => how

// keep leaves the window where it is (a wiki's tree, whose screen stays and
// only its content changes); every other navigation starts at the top.
export function navigate(to: string, replace = false, back = false, keep = false) {
  if (to === location.pathname + location.search) return
  change(() => {
    // A newer build of the app is deployed and nothing here would be lost:
    // the address is loaded as a page, which brings it (lib/stale.ts).
    if (takeNavigation(to)) return
    // A meeting's page is its own, outside the app's screens: a
    // notification's link to it is loaded as a page.
    if (/^\/(meet|join)\//.test(to)) return location.assign(to)
    how = back ? 'return' : 'push'
    // Leaving from an open overlay (a menu's link): the overlay's own entry
    // (lib/viewport.ts) gives way to the new address, so back returns to
    // the screen the overlay was opened on.
    history[replaceOnNavigate() || replace ? 'replaceState' : 'pushState'](null, '', to)
    listeners.forEach((l) => l())
    if (!keep) window.scrollTo(0, 0)
  }, false)
}

window.addEventListener('popstate', () => change(() => {
  how = 'pop'
  listeners.forEach((l) => l())
}, true))

function usePart(part: 'pathname' | 'search') {
  const [value, set] = useState(location[part])
  useEffect(() => {
    const update = () => set(location[part])
    listeners.add(update)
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
    navigate(href, false, false, keepScroll)
  }
  return <a ref={ref} href={href} onClick={click} {...rest} />
}
