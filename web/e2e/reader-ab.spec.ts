// The Library's and a highlight's speed, measured the same way on two
// builds (docs/performance.md, "The readers"): the move from Files to the
// Library with 33 books and PDFs in it, a cold open of the Library, and a
// highlight tapped in Highlights to it on screen (page 250 of a 300-page
// PDF, and a book's last chapter), the tap made at once and after a
// moment on the list. Medians of many runs, printed; run it on a quiet
// machine (the test machine) on each build, one after the other.
import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'
import { api, makeUser, password, signIn, signedIn, unique, uploadFile } from './helpers'
import { bookPages, makePdf } from './pdfgen'

const fx = (n: string) => readFileSync(new URL(`./fixtures/${n}`, import.meta.url))
const median = (xs: number[]) => [...xs].sort((a, b) => a - b)[xs.length >> 1]

// seen measures from the tap on a highlight's row to the highlight inside
// the reading view.
async function seen(page: Page, quote: string, selector: string) {
  await page.evaluate((sel) => {
    const w = window as unknown as { seen?: number; t0?: number }
    w.seen = undefined
    w.t0 = undefined
    const tick = () => {
      const m = document.querySelector(sel)
      const sc = document.querySelector('.reader-scroll')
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
    const start = () => {
      if (w.t0 !== undefined) return
      w.t0 = performance.now()
      requestAnimationFrame(tick)
    }
    for (const k of ['pointerdown', 'touchstart', 'click']) addEventListener(k, start, { once: true, capture: true })
  }, selector)
  await page.locator('.reader-hub li', { hasText: quote }).first().locator('button').click()
  await expect.poll(() => page.evaluate(() => (window as unknown as { seen?: number }).seen), { timeout: 30_000 }).toBeGreaterThan(0)
  return Math.round(await page.evaluate(() => (window as unknown as { seen: number }).seen))
}

test('A/B: the Library and a highlight', async ({ page, baseURL }, info) => {
  test.setTimeout(900_000)
  const name = unique(info, 'ab')
  await makeUser(baseURL!, name)
  const pdf = await uploadFile(baseURL!, name, '/long.pdf', makePdf(bookPages(300)))
  const book = await uploadFile(baseURL!, name, '/book.epub', fx('book.epub'))
  const me = await api(baseURL!, name, password)
  for (let i = 0; i < 31; i++) {
    const id = await uploadFile(baseURL!, name, `/Paper ${String(i).padStart(2, '0')}.pdf`, makePdf(bookPages(2)))
    await me.call('POST', `/reader/${id}/open`)
  }
  await me.call('POST', `/reader/${pdf}/open`)
  await me.call('POST', `/reader/${book}/open`)
  const pm = await me.call('POST', `/reader/${pdf}/marks`, { anchor: { page: 250, rects: [[0.08, 0.4, 0.7, 0.415]] }, quote: 'Far in the PDF', color: 'green' }) as { id: number }
  const bm = await me.call('POST', `/reader/${book}/marks`, { anchor: { chapter: 2, start: 400, end: 440 }, quote: 'In the book', color: 'blue' }) as { id: number }
  await me.dispose()
  await signIn(page, name, password)
  await signedIn(page)

  const fromFiles: number[] = []
  const cold: number[] = []
  for (let i = 0; i < 12; i++) {
    await page.goto('/files/all')
    await page.waitForLoadState('networkidle')
    await page.waitForTimeout(300)
    const t = await page.evaluate(() => {
      const t0 = performance.now()
      history.pushState({}, '', '/files/library')
      dispatchEvent(new PopStateEvent('popstate'))
      return t0
    })
    await expect(page.locator('.library-item').nth(32)).toBeAttached({ timeout: 20_000 })
    fromFiles.push(Math.round(await page.evaluate((t0) => performance.now() - t0, t)))
    const c = Date.now()
    await page.goto('/files/library')
    await expect(page.locator('.library-item').nth(32)).toBeAttached({ timeout: 20_000 })
    cold.push(Date.now() - c)
  }
  const jump: Record<string, number[]> = { pdfAtOnce: [], pdfAfter: [], epubAtOnce: [], epubAfter: [] }
  for (let i = 0; i < 6; i++) {
    for (const [k, quote, sel] of [['pdf', 'Far in the PDF', `.rpdf-mark[data-mark="${pm.id}"]`], ['epub', 'In the book', `mark[data-mark="${bm.id}"]`]] as const) {
      for (const wait of [0, 1500]) {
        await page.goto('/files/library/highlights')
        await expect(page.locator('.reader-hub li', { hasText: quote })).toBeVisible()
        if (wait) await page.waitForTimeout(wait)
        jump[`${k}${wait ? 'After' : 'AtOnce'}`].push(await seen(page, quote, sel))
      }
    }
  }
  const out = {
    fromFiles: median(fromFiles), fromFilesAll: fromFiles.join(','), cold: median(cold), coldAll: cold.join(','),
    ...Object.fromEntries(Object.entries(jump).map(([k, v]) => [k, `${median(v)} (${v.join(',')})`])),
  }
  console.log(`A/B ${process.env.AB_LABEL ?? ''} ${info.project.name}:`, JSON.stringify(out))
})
