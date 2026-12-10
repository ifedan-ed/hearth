// What keeps the PDF workspace quick on long files, each held by what it
// does rather than by a stopwatch (the figures are pdf-measure.spec.ts's,
// in docs/performance.md, "The PDF workspace on long files"):
//
// - the first page is drawn without waiting for the server's description
//   of the file (which copies the PDF to its engine and reads it through);
// - a word the content index knows is marked on its page long before the
//   pages before it have been read;
// - the Pages panel lets go of the thumbnails far from its view.
//
// The PDFs are made here (pdfgen.ts).
import { expect, test, type Page } from '@playwright/test'
import { isPhone, shot, watchPolicy } from './helpers'
import { bigPdf } from './pdfgen'
import { person, tool } from './pdfpage'

test.setTimeout(300_000)

const drawn = (n: number) => `.page[data-page-number="${n}"][data-loaded="true"] .canvasWrapper canvas`

test('the first page is drawn while the server still reads the file; the tools follow', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const s = await person(page, info, baseURL!, 'first')
  const id = await s.upload('/long.pdf', bigPdf({ pages: 60, lastWord: 'zyzzyva' }))
  // The description is held back for as long as the test likes.
  let release = () => {}
  const held = new Promise<void>((r) => { release = r })
  await page.route(`**/api/v1/pdf/${id}`, async (route) => {
    await held
    await route.continue()
  })
  await page.goto(`/pdf/${id}`)
  // Page 1, its count and the tools one may use, with no description yet.
  await expect(page.locator(drawn(1))).toBeAttached({ timeout: 30_000 })
  await expect(page.locator('.pdf-pageno, .pdf-pagechip').first()).toContainText('of 60')
  const bar = page.getByRole('toolbar', { name: 'PDF tools' })
  await expect(bar.getByRole('button', { name: 'Edit text and pictures', exact: true })).toBeVisible()
  await expect(bar.getByRole('button', { name: 'Pages', exact: true })).toBeVisible()
  await shot(page, info, 'pdf-speed-1-before-description')
  // A panel asked for meanwhile opens once the description is there.
  await tool(page, 'Pages')
  await expect(page.locator('.pdf-thumbs')).toHaveCount(0)
  release()
  await expect(page.locator('.pdf-thumbs li').first()).toBeAttached({ timeout: 30_000 })
  expect(policy).toEqual([])
})

// found is how long Find takes to mark the word on the last page, from
// the first page.
async function found(page: Page, id: number, last: number) {
  await page.goto(`/pdf/${id}`)
  await expect(page.locator(drawn(1))).toBeAttached({ timeout: 60_000 })
  await expect(page.locator('.pdf-pageno, .pdf-pagechip').first()).toContainText(`of ${last}`)
  await tool(page, 'Search')
  await page.getByLabel('Find in the document').fill('zyzzyva')
  const t = Date.now()
  await page.getByRole('button', { name: 'Find', exact: true }).click()
  await expect(page.locator(`.page[data-page-number="${last}"] .textLayer .highlight`).first()).toBeAttached({ timeout: 240_000 })
  const ms = Date.now() - t
  await expect(page.locator('.pdf-panel [role="status"]')).toHaveText('1 of 1', { timeout: 240_000 })
  return ms
}

test('a word the index knows is marked on the last page before the pages before it are read', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'timed at desktop size')
  const s = await person(page, info, baseURL!, 'find')
  const pages = 1500
  const pdf = bigPdf({ pages, lines: 60, size: 9, lastWord: 'zyzzyva' })
  const read = await s.upload('/read.pdf', pdf)
  const unread = await s.upload('/unread.pdf', pdf)
  // The index reads the first; for the second it is answered as not
  // having read it yet, which is how a file just uploaded is searched.
  await expect.poll(async () => ((await s.json('GET', `/reader/${read}/find?q=zyzzyva`)) as unknown as { state: string }).state, { timeout: 240_000, intervals: [2000] }).toBe('ready')
  await page.route(`**/api/v1/reader/${unread}/find?*`, (r) => r.fulfill({ json: { found: [], more: false, state: 'waiting' } }))
  const slow = await found(page, unread, pages)
  const fast = await found(page, read, pages)
  console.log(`search, a word on the last of ${pages} pages: ${fast} ms with the index's pages read first, ${slow} ms page by page`)
  expect(fast, `marked in ${fast} ms; page by page it took ${slow} ms`).toBeLessThan(slow / 2)
})

test('the Pages panel lets go of thumbnails far from its view', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'thumbs')
  const pages = 400
  const id = await s.upload('/many.pdf', bigPdf({ pages }))
  await page.goto(`/pdf/${id}`)
  await expect(page.locator(drawn(1))).toBeAttached({ timeout: 30_000 })
  await tool(page, 'Pages')
  await expect(page.locator('.pdf-thumbs li')).toHaveCount(pages, { timeout: 30_000 })
  const held = () => page.evaluate(() => [...document.querySelectorAll<HTMLCanvasElement>('.pdf-thumbs canvas')].filter((c) => c.width > 0 && c.style.aspectRatio).length)
  await expect.poll(held, { timeout: 30_000 }).toBeGreaterThan(0)
  // Through the whole list, a screen at a time, so every thumbnail comes
  // into view once.
  const most = await page.evaluate(async () => {
    const last = document.querySelector('.pdf-thumbs li:last-child') as HTMLElement
    let sc: HTMLElement | null = last
    while (sc && !(sc.scrollHeight > sc.clientHeight + 50 && /auto|scroll/.test(getComputedStyle(sc).overflowY))) sc = sc.parentElement
    if (!sc) return -1
    let most = 0
    for (let y = 0; y < sc.scrollHeight; y += sc.clientHeight) {
      sc.scrollTop = y
      await new Promise((r) => setTimeout(r, 120))
      most = Math.max(most, [...document.querySelectorAll<HTMLCanvasElement>('.pdf-thumbs canvas')].filter((c) => c.width > 0 && c.style.aspectRatio).length)
    }
    return most
  })
  expect(most, 'thumbnails holding pixels at any one time').toBeGreaterThan(0)
  expect(most, `at most a few screens of the ${pages} thumbnails hold pixels`).toBeLessThan(pages / 2)
  // The last ones are drawn at the end.
  await expect(page.getByRole('button', { name: `Page ${pages}`, exact: true })).toBeVisible()
  await expect.poll(() => page.evaluate((n) => {
    const c = document.querySelector<HTMLCanvasElement>(`.pdf-thumbs canvas[data-page="${n}"]`)
    return !!c && c.width > 0 && !!c.style.aspectRatio
  }, pages), { timeout: 30_000 }).toBe(true)
  await shot(page, info, 'pdf-speed-2-thumbnails')
})
