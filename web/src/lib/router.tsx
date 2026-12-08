// A small router on the History API: the app has a handful of screens, so
// a library's worth of routing would cost more bytes than it saves.
import { useEffect, useState, type AnchorHTMLAttributes, type MouseEvent, type Ref } from 'react'
import { takeNavigation } from './stale'
import { replaceOnNavigate } from './viewport'

const listeners = new Set<() => void>()

// How the address last changed: 'pop' by Back or Forward, 'return' by a
// screen's own way back to where it was opened from (an editor's back
// arrow: navigate's back), 'push' by anything else (a link, the
// navigation). A list reached by 'pop' or 'return' may put back the
// place it was left at (screens/files/place.ts); a 'push' starts at the top.
let how: 'push' | 'pop' | 'return' = 'push'
export const arrival = () => how

// keep leaves the window where it is (a wiki's tree, whose screen stays and
// only its content changes); every other navigation starts at the top.
export function navigate(to: string, replace = false, back = false, keep = false) {
  if (to === location.pathname + location.search) return
  // A newer build of the app is deployed and nothing here would be lost:
  // the address is loaded as a page, which brings it (lib/stale.ts).
  if (takeNavigation(to)) return
  how = back ? 'return' : 'push'
  // Leaving from an open overlay (a menu's link): the overlay's own entry
  // (lib/viewport.ts) gives way to the new address, so back returns to
  // the screen the overlay was opened on.
  if (replaceOnNavigate() || replace) history.replaceState(null, '', to)
  else history.pushState(null, '', to)
  listeners.forEach((l) => l())
  if (!keep) window.scrollTo(0, 0)
}

window.addEventListener('popstate', () => {
  how = 'pop'
  listeners.forEach((l) => l())
})

// usePath re-renders on navigation and returns the current path.
export function usePath(): string {
  const [path, setPath] = useState(location.pathname)
  useEffect(() => {
    const l = () => setPath(location.pathname)
    listeners.add(l)
    return () => {
      listeners.delete(l)
    }
  }, [])
  return path
}

// useSearch re-renders when the query changes (a link to /mail?open=...
// while already on /mail) and returns it.
export function useSearch(): string {
  const [search, setSearch] = useState(location.search)
  useEffect(() => {
    const l = () => setSearch(location.search)
    listeners.add(l)
    return () => {
      listeners.delete(l)
    }
  }, [])
  return search
}

// match returns the named parts of path for a pattern like "/teams/:id".
export function match(pattern: string, path: string): Record<string, string> | null {
  const p = pattern.split('/')
  const s = path.replace(/\/+$/, '').split('/')
  if (p.length !== s.length && !(pattern.endsWith('/') && s.length === p.length - 1)) return null
  const out: Record<string, string> = {}
  for (let i = 0; i < p.length; i++) {
    if (p[i].startsWith(':')) out[p[i].slice(1)] = decodeURIComponent(s[i] ?? '')
    else if (p[i] !== (s[i] ?? '')) return null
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
