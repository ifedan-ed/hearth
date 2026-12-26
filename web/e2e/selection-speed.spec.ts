// Selecting in a long Files folder (5,000 files) does not get slower
// (docs/performance.md, "Selecting"): Select all, a Shift range across
// rows never drawn, and scrolling with everything selected, timed to the
// next painted frame. Desktop only; the figures go to the test's output
// and to docs/performance.md by hand.
import { expect, test, type Page } from '@playwright/test'
import { password, signIn, signedIn } from './helpers'
import { manyFiles } from './selection-setup'


const COUNT = 5000

// timed runs fn in the page and waits for the frame after it: the time a
// person waits to see the result.
async function timed(page: Page, fn: string): Promise<number> {
  return page.evaluate(async (code) => {
    const t0 = performance.now()
    new Function(code)()
    await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
    return performance.now() - t0
  }, fn)
}

// frames scrolls the page down by steps for a second and a half and gives
// the frame times' median, 95th percentile and worst.
async function frames(page: Page) {
  return page.evaluate(async () => {
    const times: number[] = []
    let last = performance.now()
    const end = last + 1500
    await new Promise<void>((done) => {
      const step = () => {
        const now = performance.now()
        times.push(now - last)
        last = now
        scrollBy(0, 120)
        if (now < end) requestAnimationFrame(step)
        else done()
      }
      requestAnimationFrame(step)
    })
    times.sort((a, b) => a - b)
    const at = (p: number) => Math.round(times[Math.min(times.length - 1, Math.floor(times.length * p))] * 10) / 10
    return { frames: times.length, p50: at(0.5), p95: at(0.95), max: at(1) }
  })
}

test('selecting in a folder of 5,000 files', async ({ page, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'desktop only')
  test.setTimeout(600_000)
  const name = await manyFiles(baseURL!, info, COUNT)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files/all/Many')
  await expect(page.getByText('file-00000.txt')).toBeVisible({ timeout: 60_000 })
  const shared = (await page.locator('.sel-box').count()) > 0

  const scrollBefore = await frames(page)
  await page.evaluate(() => scrollTo(0, 0))

  // Select all with the keyboard, from the list.
  await page.locator('.files-main').focus()
  const all = await timed(page, `document.activeElement.dispatchEvent(new KeyboardEvent('keydown', { key: 'a', ctrlKey: true, bubbles: true }))`)
  await expect(page.getByText(`${COUNT} selected`).first()).toBeAttached()
  const clear = await timed(page, `document.activeElement.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`)

  // A range from the first row to the last, thousands of rows apart: click
  // the first (its box with the shared selection; the row itself before
  // it), go to the last page and Shift-click the last.
  const first = page.locator('.flist [role=row][aria-rowindex="2"]')
  if (shared) await first.locator('.sel-input').click({ force: true })
  else await first.click()
  await page.locator('.files-main').focus()
  await page.evaluate((p) => { history.pushState(null, '', `?page=${p}`); dispatchEvent(new PopStateEvent('popstate')) }, COUNT / 50)
  await expect(page.getByText(`file-0${COUNT - 1}.txt`)).toBeVisible()
  const range = await timed(page, `
    const rows = [...document.querySelectorAll('.flist [role=row]')]
    const target = rows[rows.length - 1]
    target.dispatchEvent(new MouseEvent('click', { bubbles: true, shiftKey: true }))`)
  const selectedCount = await page.evaluate(() => document.querySelector('[role=toolbar][aria-label=Selection]')?.textContent ?? '')
  await page.keyboard.press('Control+a')
  const scrollAll = await frames(page)

  const figures = { shared, selectAllMs: Math.round(all), clearMs: Math.round(clear), rangeMs: Math.round(range), rangeBar: selectedCount.trim(), scrollNone: scrollBefore, scrollAllSelected: scrollAll }
  console.log('SELECTION-SPEED ' + JSON.stringify(figures))
  info.annotations.push({ type: 'figures', description: JSON.stringify(figures) })
  expect(all).toBeLessThan(500)
  expect(scrollAll.p95).toBeLessThan(50)
})
