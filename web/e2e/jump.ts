// tapToSeen, the measure of a highlight opened from Library's
// Highlights: from the tap to the highlight inside the reading view
// (reader-jump.spec.ts, and the live before-and-after checks).
import { expect, type Page } from '@playwright/test'

// tapToSeen taps the highlight's row in Highlights and returns the
// milliseconds until the highlight shows inside the reading view, and
// whether the view showed any other page first.
export async function tapToSeen(page: Page, quote: string, selector: string) {
  await page.evaluate((sel) => {
    const w = window as unknown as { seen?: number; t0?: number; firstPage?: string }
    w.seen = undefined
    w.firstPage = undefined
    const tick = () => {
      const sc = document.querySelector('.reader-scroll')
      // The first page the view put on screen, before the highlight.
      if (sc && w.firstPage === undefined) {
        const r = sc.getBoundingClientRect()
        const top = [...document.querySelectorAll<HTMLElement>('.rpdf-page, .reader-page')].find((p) => {
          const b = p.getBoundingClientRect()
          return b.bottom > r.top + 4 && b.top < r.bottom - 4
        })
        if (top) w.firstPage = top.dataset.page ?? top.className
      }
      const m = document.querySelector(sel)
      if (m && sc) {
        const a = m.getBoundingClientRect()
        const r = sc.getBoundingClientRect()
        if (a.height > 0 && a.bottom > r.top + 2 && a.top < r.bottom - 2) {
          w.seen = performance.now() - w.t0!
          return
        }
      }
      requestAnimationFrame(tick)
    }
    w.t0 = undefined
    // The tap's first event starts the clock (a touch screen may send
    // touchstart or only the click).
    const start = () => {
      if (w.t0 !== undefined) return
      w.t0 = performance.now()
      requestAnimationFrame(tick)
    }
    for (const k of ['pointerdown', 'touchstart', 'click']) addEventListener(k, start, { once: true, capture: true })
  }, selector)
  await page.locator('.reader-hub li', { hasText: quote }).first().locator('button').click()
  await expect.poll(() => page.evaluate(() => (window as unknown as { seen?: number }).seen), { timeout: 30_000 }).toBeGreaterThan(0)
  return page.evaluate(() => {
    const w = window as unknown as { seen: number; firstPage?: string }
    return { ms: Math.round(w.seen), firstPage: w.firstPage }
  })
}

