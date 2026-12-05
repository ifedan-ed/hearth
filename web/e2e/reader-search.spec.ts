// Searching in the Library and inside a book, at desktop, phone and
// iPhone (WebKit): Library's field narrows the list by title, author and
// shelf at once and lists the places in the books' text (the content
// index); Find in a 600-page PDF lists every place with its page and
// words, opens one with the find bar's count, previous and next, and a
// PDF the index has not read yet is searched in the browser; a word that
// is on one page three times shows, for each result, its own place on the
// page, through the index and in the browser. The times
// (docs/performance.md, "The readers") are printed: the Library search's
// answer, Find's first results through the index and in the browser.
import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique, uploadFile } from './helpers'
import { makePdf, type PageSpec } from './pdfgen'

const fx = (n: string) => readFileSync(new URL(`./fixtures/${n}`, import.meta.url))

// bigBook is n pages of plain lines; the narwhal is on page 5 and page
// 550, the walrus on page 550 alone.
const bigBook = (n: number): PageSpec[] => Array.from({ length: n }, (_, i) => ({
  w: 595, h: 842,
  lines: [
    `Page ${i + 1} of the big book.`,
    ...Array.from({ length: 30 }, (_, j) => `Line ${j + 1}: scheduling shared laboratory instruments by hand.`),
    ...(i + 1 === 5 || i + 1 === 550 ? ['A narwhal swims past here.'] : []),
    ...(i + 1 === 550 ? ['And a walrus too.'] : []),
  ],
}))

async function openFind(page: Page) {
  const button = page.getByRole('button', { name: 'Find', exact: true })
  if (await button.count()) await button.click()
  else {
    await page.getByRole('button', { name: 'More', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Find', exact: true }).click()
  }
  return page.getByRole('complementary', { name: 'Find' })
}

// whenIndexed asks the reader's Find until the index has read the file.
async function whenIndexed(baseURL: string, login: string, id: number, q: string) {
  const me = await api(baseURL, login, password)
  const deadline = Date.now() + 180_000
  for (;;) {
    const r = await me.call('GET', `/reader/${id}/find?q=${encodeURIComponent(q)}`) as { state: string }
    if (r.state === 'ready' || Date.now() > deadline) break
    await new Promise((d) => setTimeout(d, 1000))
  }
  await me.dispose()
}

test('Library search: titles at once, then the words inside the books', async ({ page, baseURL }, info) => {
  test.setTimeout(300_000)
  const name = unique(info, 'ls')
  await makeUser(baseURL!, name)
  const pdf = await uploadFile(baseURL!, name, '/Whales and walruses.pdf', makePdf(bigBook(3)))
  const big = await uploadFile(baseURL!, name, '/Instruments.pdf', makePdf(bigBook(600)))
  const book = await uploadFile(baseURL!, name, '/book.epub', fx('book.epub'))
  const me = await api(baseURL!, name, password)
  for (const id of [pdf, big, book]) await me.call('POST', `/reader/${id}/open`)
  await me.dispose()
  await whenIndexed(baseURL!, name, big, 'walrus')
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files/library')
  await expect(page.locator('.library-item')).toHaveCount(3)
  const field = page.getByRole('searchbox', { name: 'Find in Library' })

  // A title: the list narrows as one types, with no request.
  let asked = 0
  page.on('request', (r) => { if (r.url().includes('/reader/library/search')) asked++ })
  await field.fill('whal')
  await expect(page.locator('.library-item')).toHaveCount(1)
  await expect(page.locator('.library-item')).toContainText('Whales and walruses')

  // Words inside the books: the places, each with its page.
  const answered = page.waitForResponse((r) => r.url().includes('/reader/library/search?q=narwhal'))
  await field.fill('narwhal')
  const res = await answered
  const timing = await page.evaluate(() => {
    const e = performance.getEntriesByType('resource').filter((r) => r.name.includes('/reader/library/search?q=narwhal')).at(-1) as PerformanceResourceTiming | undefined
    return e ? Math.round(e.responseEnd - e.requestStart) : -1
  })
  expect(res.status()).toBe(200)
  // A file's best place (Find inside it lists every one).
  const intext = page.getByRole('region', { name: 'In the text' })
  const place = intext.getByRole('button', { name: /Instruments\.pdf · Page (5|550)\b/ })
  await expect(place).toBeVisible()
  const at = (await place.innerText()).match(/Page (\d+)/)![1]
  console.log(`library search (${info.project.name}): the answer in ${timing} ms (server and network), ${asked} request(s) while typing a title`)
  await shot(page, info, 'reader-search-1-library')
  // A place opens the PDF there, with the words shown.
  await place.click()
  await expect(page).toHaveURL(new RegExp(`/reader/${big}\\?page=${at}`))
  await expect(page.locator('.reader-where')).toContainText(`Page ${at} `)
})

test('Find in a 600-page PDF: every place, the find bar, and the browser\'s own search', async ({ page, baseURL }, info) => {
  test.setTimeout(300_000)
  const name = unique(info, 'fs')
  await makeUser(baseURL!, name)
  const big = await uploadFile(baseURL!, name, '/big.pdf', makePdf(bigBook(600)))
  await whenIndexed(baseURL!, name, big, 'walrus')
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${big}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached()

  // Through the index: from the last key to the first result shown.
  let find = await openFind(page)
  const t0 = await page.evaluate(() => performance.now())
  await find.getByRole('searchbox').fill('narwhal')
  await expect(find.getByRole('status')).toContainText('2 places')
  const indexed = Math.round(await page.evaluate((t) => performance.now() - t, t0))
  await shot(page, info, 'reader-search-2-find')
  // The second place; the find bar then steps back to the first.
  await find.getByRole('button', { name: /Page 550/ }).click()
  if (isPhone(info)) await expect(find).toBeHidden()
  else await page.getByRole('button', { name: 'Close sidebar' }).click()
  const bar = page.getByRole('group', { name: 'Found' })
  await expect(bar).toContainText('2 of 2')
  await expect(page.locator('.reader-where')).toContainText('Page 550')
  await shot(page, info, 'reader-search-3-findbar')
  await bar.getByRole('button', { name: 'Previous' }).click()
  await expect(bar).toContainText('1 of 2')
  await expect(page.locator('.reader-where')).toContainText('Page 5 ')
  await bar.getByRole('button', { name: 'Close find' }).click()
  await expect(bar).toBeHidden()

  // Not indexed yet (answered so here): the browser reads the pages.
  await page.route('**/api/v1/reader/*/find?*', (r) => r.fulfill({ json: { found: [], more: false, state: 'waiting' } }))
  find = await openFind(page)
  await find.getByRole('searchbox').fill('')
  await expect(find.locator('.reader-found li')).toHaveCount(0)
  const t1 = await page.evaluate(() => performance.now())
  await find.getByRole('searchbox').fill('walrus')
  await expect(find.locator('.reader-found li').first()).toBeVisible({ timeout: 60_000 })
  const first = Math.round(await page.evaluate((t) => performance.now() - t, t1))
  await expect(find.getByRole('status')).toHaveText('1 place', { timeout: 120_000 })
  const all = Math.round(await page.evaluate((t) => performance.now() - t, t1))
  // narwhal: its first place (page 5) shows long before the end.
  await find.getByRole('searchbox').fill('')
  await expect(find.locator('.reader-found li')).toHaveCount(0)
  const t2 = await page.evaluate(() => performance.now())
  await find.getByRole('searchbox').fill('narwhal')
  await expect(find.locator('.reader-found li').first()).toBeVisible({ timeout: 60_000 })
  const early = Math.round(await page.evaluate((t) => performance.now() - t, t2))
  await expect(find.getByRole('status')).toHaveText('2 places', { timeout: 120_000 })
  console.log(`find in 600 pages (${info.project.name}): index ${indexed} ms to the first results; in the browser, a word on page 5 in ${early} ms, one on page 550 in ${first} ms, all 600 pages read in ${all} ms (each with the 150 ms pause after the last key)`)
  await find.getByRole('button', { name: /Page 5\b/ }).click()
  await expect(page.locator('.reader-where')).toContainText('Page 5 ')
})

// foundLine is the text-layer line the shown result's words are in, and
// the words themselves.
const foundLine = (page: Page) => page.evaluate(() => {
  const h = (CSS as unknown as { highlights: Map<string, Set<Range>> }).highlights.get('reader-found')
  const r = h ? [...h][0] : undefined
  return r ? `${r.toString()} in "${r.startContainer.textContent}"` : ''
})

test('Find shows each result\'s own place when a page has the words more than once', async ({ page, baseURL }, info) => {
  test.setTimeout(300_000)
  const name = unique(info, 'fn')
  await makeUser(baseURL!, name)
  // One long page (three of the index's parts, about 2,000 characters
  // each), with a narwhal in each part, told apart by its colour.
  const colour: Record<number, string> = { 8: 'grey', 50: 'spotted', 92: 'white' }
  const lines = Array.from({ length: 120 }, (_, j) => colour[j] ? `A ${colour[j]} narwhal swims past here.` : `Line ${j + 1}: scheduling shared laboratory instruments by hand.`)
  const id = await uploadFile(baseURL!, name, '/narwhals.pdf', makePdf([{ w: 595, h: 1800, lines }, { w: 595, h: 842, lines: ['The end.'] }]))
  await whenIndexed(baseURL!, name, id, 'narwhal')
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached()
  const bar = page.getByRole('group', { name: 'Found' })
  // pick opens result i, from the Find panel (opened when it is not).
  const pick = async (i: number) => {
    let find = page.getByRole('complementary', { name: 'Find' })
    if (!(await find.isVisible())) find = await openFind(page)
    await find.locator('.reader-found li').nth(i).getByRole('button').click()
    if (isPhone(info)) await expect(find).toBeHidden()
    else await page.getByRole('button', { name: 'Close sidebar' }).click()
  }

  // Through the index: three results on page 1; the second shows the
  // second narwhal, not the page's first.
  let find = await openFind(page)
  await find.getByRole('searchbox').fill('narwhal')
  await expect(find.getByRole('status')).toContainText('3 places')
  await expect(find.locator('.reader-found li')).toHaveCount(3)
  await pick(1)
  await expect(bar).toContainText('2 of 3')
  await expect.poll(() => foundLine(page)).toBe('narwhal in "A spotted narwhal swims past here."')
  await shot(page, info, 'reader-search-4-second-on-page')
  await bar.getByRole('button', { name: 'Next' }).click()
  await expect(bar).toContainText('3 of 3')
  await expect.poll(() => foundLine(page)).toBe('narwhal in "A white narwhal swims past here."')
  await bar.getByRole('button', { name: 'Previous' }).click()
  await bar.getByRole('button', { name: 'Previous' }).click()
  await expect(bar).toContainText('1 of 3')
  await expect.poll(() => foundLine(page)).toBe('narwhal in "A grey narwhal swims past here."')
  await bar.getByRole('button', { name: 'Close find' }).click()

  // In the browser (the index answers "not read yet"): the same.
  await page.route('**/api/v1/reader/*/find?*', (r) => r.fulfill({ json: { found: [], more: false, state: 'waiting' } }))
  find = await openFind(page)
  await find.getByRole('searchbox').fill('')
  await find.getByRole('searchbox').fill('narwhal')
  await expect(find.getByRole('status')).toHaveText('3 places', { timeout: 60_000 })
  await pick(1)
  await expect.poll(() => foundLine(page)).toBe('narwhal in "A spotted narwhal swims past here."')
  await bar.getByRole('button', { name: 'Next' }).click()
  await expect.poll(() => foundLine(page)).toBe('narwhal in "A white narwhal swims past here."')
  await shot(page, info, 'reader-search-5-third-in-browser')
})
