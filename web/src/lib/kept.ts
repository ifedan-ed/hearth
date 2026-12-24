// What Back finds again of a page: its screen's state that is not in the
// address (useKept), and where it stood scrolled. Kept by the page's number
// in the visit (router.tsx, at) for this tab (sessionStorage), so each visit
// of a screen has its own, and a fresh one (a link, the navigation) starts
// as new.
//
// Scrolled: the window, and each part of the page that scrolls by itself (a
// list beside what is open). The browser puts back only the window, and
// only as far as the page reaches at that moment, before its rows have
// come; this waits for them, and gives up when the person moves the page.
// A part is known by its first class and its place among those of that
// class. One already scrolled when it is met stayed on screen, or was
// placed by its own screen (a chat at its last message), and is left as it
// is; so is the window where files/place.ts looks after it (it says so by
// history.scrollRestoration), which also follows a row that has moved.
import { useEffect, useState } from 'react'
import { arrival, at, usePath, watchPages } from './router'

type Spot = { of: string; n: number; y: number }
export type Kept = Record<string, unknown>

// Loaded whole from another page of Hearth's (a newer build, back from a
// meeting's page), the visit goes on. (Loaded again in its own place, for
// missing code, the page is its own referrer: lib/stale.ts.)
const before = document.referrer.startsWith(location.origin + '/') ? document.referrer.slice(location.origin.length) : ''
if (!history.state && history.length > 1 && before && before !== location.pathname + location.search) {
  history.replaceState({ at: 1, from: before }, '')
}

const KEY = 'hearth-kept'
// The first page of a visit has nothing kept before it.
let pages: (Kept | null)[] = []
try {
  if (at() || arrival() === 'pop') pages = JSON.parse(sessionStorage.getItem(KEY) ?? '[]')
} catch { /* off: Back works by the history alone */ }
addEventListener('pagehide', () => {
  try { sessionStorage.setItem(KEY, JSON.stringify(pages)) } catch { /* off or full */ }
})

/** kept is what is kept of the page on screen; undefined values are gone
 * after a load of the page. */
export const kept = (page = at()): Kept => (pages[page] ??= {})

/** useKept is state that Back finds again: the words a list is searched by,
 * its filter, the tab open. The value goes through JSON. */
export function useKept<T>(name: string, first: T | (() => T)) {
  const state = useState<T>(() => arrival() === 'pop' && name in kept() ? kept()[name] as T : first instanceof Function ? first() : first)
  // Kept with every page the screen is drawn for: a list stays as it is
  // while a contact opens beside it, at an address of its own.
  usePath()
  useEffect(() => { kept()[name] = state[0] })
  return state
}

// PATIENCE is how long the rows may take to come.
const PATIENCE = 6000
const THEIRS = ['wheel', 'touchstart', 'pointerdown', 'keydown'] as const

const parts = new Set<Element>()
document.addEventListener('scroll', (e) => {
  if (e.target instanceof Element && !e.target.matches('textarea, input')) parts.add(e.target)
}, { capture: true, passive: true })

function spots(): Spot[] {
  const out = [{ of: '', n: 0, y: scrollY }]
  for (const el of parts) {
    const of = el.classList[0]
    if (!el.isConnected) parts.delete(el)
    else if (of) out.push({ of, n: [...document.getElementsByClassName(of)].indexOf(el), y: el.scrollTop })
  }
  return out.filter((s) => s.y > 0)
}

let stop = () => {}

function putBack(left: Spot[]) {
  if (!left.length) return
  const until = performance.now() + PATIENCE
  const met = new Set<Spot>()
  let timer: ReturnType<typeof setTimeout>
  stop = () => {
    clearTimeout(timer)
    for (const k of THEIRS) removeEventListener(k, stop, true)
  }
  for (const k of THEIRS) addEventListener(k, stop, { capture: true, passive: true })
  const look = () => {
    left = left.filter((s) => {
      if (!s.of) {
        if (history.scrollRestoration === 'manual') return false
        if (Math.abs(scrollY - s.y) > 1) scrollTo({ top: s.y, behavior: 'instant' })
        return Math.abs(scrollY - s.y) > 1
      }
      const el = document.getElementsByClassName(s.of)[s.n]
      if (!el) return true
      if (!met.has(s) && el.scrollTop > 0) return false
      met.add(s)
      el.scrollTop = s.y
      return Math.abs(el.scrollTop - s.y) > 1
    })
    if (left.length && performance.now() < until) timer = setTimeout(look, 50)
    else stop()
  }
  timer = setTimeout(look, 0)
}

watchPages((page, now) => {
  stop()
  if (!now) kept(page).scroll = spots()
  else if (now === 'pop') putBack((kept(page).scroll as Spot[] | undefined) ?? [])
  // Pages gone forward from are gone, once another is gone to instead.
  else pages.length = page + 1
})
