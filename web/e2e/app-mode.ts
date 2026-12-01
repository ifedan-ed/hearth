// Hearth's web places as the native apps show them (lib/inApp.ts): the
// app's user agent, and --app-bottom-inset, the height of the app's bar
// over the page's foot, set as the apps set it; and underBar, what still
// lies under that bar once every scroller is at its end.
import type { Page } from '@playwright/test'

// INSET is the bar's height as an iPhone's tab bar and home indicator
// make it (83 pt), rounded up.
export const INSET = 90

// asApp makes the page the app's web view: the app's user agent and the
// inset, set before the page's own scripts as the apps do.
export async function asApp(page: Page) {
  await page.addInitScript((inset) => {
    const set = () => document.documentElement.style.setProperty('--app-bottom-inset', `${inset}px`)
    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', set)
    else set()
  }, INSET)
}


// underBar scrolls every scroller on the page to its end and returns what
// still lies under the bar: content inside a scroller whose bottom is
// below the bar's top, and fixed or sticky boxes at the foot under it.
export const underBar = (page: Page) => page.evaluate(async (inset) => {
  const limit = innerHeight - inset + 1
  const scrollers = [document.scrollingElement as HTMLElement, ...document.querySelectorAll<HTMLElement>('*')].filter((el) => {
    if (!el || el.scrollHeight <= el.clientHeight + 2) return false
    const s = getComputedStyle(el)
    return el === document.scrollingElement || /(auto|scroll)/.test(s.overflowY)
  })
  for (const sc of scrollers) sc.scrollTop = sc.scrollHeight
  await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
  const out: string[] = []
  const name = (el: Element) => `${el.tagName.toLowerCase()}${el.id ? '#' + el.id : ''}${el.className && typeof el.className === 'string' ? '.' + el.className.trim().split(/\s+/).slice(0, 2).join('.') : ''}`
  for (const sc of scrollers) {
    // The scroller's own box ends at the window's foot or above it.
    const box = sc === document.scrollingElement ? { bottom: innerHeight } : sc.getBoundingClientRect()
    if (box.bottom <= limit) continue
    let lowest: { b: number; el: Element } | null = null
    for (const el of sc.querySelectorAll('a, button, input, select, textarea, img, p, li, h1, h2, h3, span, td')) {
      const r = el.getBoundingClientRect()
      if (!r.width || !r.height || r.bottom > box.bottom + 1) continue
      const st = getComputedStyle(el)
      if (st.visibility === 'hidden' || st.position === 'fixed') continue
      if (!lowest || r.bottom > lowest.b) lowest = { b: r.bottom, el }
    }
    if (lowest && lowest.b > limit) out.push(`scroller ${name(sc)}: ${name(lowest.el)} ends ${Math.round(lowest.b)} > ${Math.round(limit)}`)
  }
  for (const el of document.querySelectorAll<HTMLElement>('body *')) {
    const st = getComputedStyle(el)
    if (st.position !== 'fixed' && st.position !== 'sticky') continue
    const r = el.getBoundingClientRect()
    if (!r.width || !r.height || st.visibility === 'hidden' || st.display === 'none') continue
    // A layer over the whole screen (a scrim, a full-screen view) is not a foot bar.
    if (r.top < innerHeight / 2) continue
    if (r.bottom > limit && el.innerText.trim()) out.push(`fixed ${name(el)} ends ${Math.round(r.bottom)} > ${Math.round(limit)}`)
  }
  return out
}, INSET)

// APP_UA is an iPhone's Safari with the app's mark (hearth-native WebPage.swift).
export const APP_UA = 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 HearthApp/1.0'
