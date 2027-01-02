// The reader's place, layout, Contents and Find, at desktop, phone and
// iPhone (WebKit): the place is sent the moment the tab is hidden and
// found again by page and fraction; PDFs of mixed and turned pages keep
// each page's shape, and a highlight on a turned page lies on its words;
// a zoom keeps the place; a PDF's outline is its Contents; Find lists
// every place in a book and in a PDF and goes there. The PDFs are made
// in the test (pdfgen.ts); the book is fixtures/book.epub.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique, uploadFile } from './helpers'
import { bookPages, makePdf, type PageSpec } from './pdfgen'

const fx = (n: string) => fileURLToPath(new URL(`fixtures/${n}`, import.meta.url))

async function reader(page: Page, baseURL: string, base: string, info: Parameters<typeof unique>[0]) {
  const name = unique(info, base)
  await makeUser(baseURL, name)
  return name
}

// where is the bar's place ("Page 3 of 30 · 8%").
const where = (page: Page) => page.locator('.reader-where')

// panelButton opens a side panel by its bar button.
// Under 480 px Find is in the bar's More menu.
async function openPanel(page: Page, name: string) {
  const button = page.getByRole('button', { name, exact: true })
  if (await button.count()) await button.click()
  else {
    await page.getByRole('button', { name: 'More', exact: true }).click()
    await page.getByRole('menuitem', { name, exact: true }).click()
  }
  return page.getByRole('complementary', { name })
}

test('the place is kept when the tab is hidden, and found again by page', async ({ page, baseURL, browser }, info) => {
  const name = await reader(page, baseURL!, 'rv', info)
  const id = await uploadFile(baseURL!, name, '/thirty.pdf', makePdf(bookPages(30)))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached()
  // Page 17, a third of the way down it.
  await page.locator('.reader-scroll').evaluate((el) => {
    const p = el.querySelector('.rpdf-page[data-page="17"]') as HTMLElement
    el.scrollTop = p.offsetTop + p.offsetHeight / 3
  })
  await expect(where(page)).toContainText('Page 17 of 30')
  // Hidden at once (a phone put away): the place goes before the timer.
  const sent = page.waitForRequest((r) => r.method() === 'PUT' && r.url().endsWith(`/reader/${id}/progress`), { timeout: 600 })
  await page.evaluate(() => {
    Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  const body = (await sent).postDataJSON() as { position: { page: number; at: number } }
  expect(body.position.page).toBe(17)
  expect(body.position.at).toBeGreaterThan(0.25)
  expect(body.position.at).toBeLessThan(0.42)
  // Another device (a fresh context) opens there.
  const other = await browser.newContext({ ...info.project.use, baseURL })
  const p2 = await other.newPage()
  await signIn(p2, name, password)
  await signedIn(p2)
  await p2.goto(`/reader/${id}`)
  await expect(where(p2)).toContainText('Page 17 of 30')
  const at = await p2.locator('.reader-scroll').evaluate((el) => {
    const p = el.querySelector('.rpdf-page[data-page="17"]') as HTMLElement
    return (el.scrollTop - p.offsetTop) / p.offsetHeight
  })
  expect(at).toBeGreaterThan(0.25)
  expect(at).toBeLessThan(0.42)
  await shot(p2, info, 'reader-70-resumed-pdf')
  await other.close()
})

test('hiding the reader keeps an unconfirmed place even after another scroll reports it', async ({ page, baseURL }, info) => {
  const name = await reader(page, baseURL!, 'rp', info)
  const id = await uploadFile(baseURL!, name, '/place.pdf', makePdf(bookPages(2)))
  await signIn(page, name, password)
  await signedIn(page)

  // Keep the first save in flight. A scroll (for example sideways at
  // high zoom) can report the same page and fraction again.
  const url = `**/api/v1/reader/${id}/progress`
  let release!: () => void
  const held = new Promise<void>((resolve) => { release = resolve })
  await page.route(url, async (route) => {
    await held
    await route.continue()
  }, { times: 1 })
  const sent = page.waitForRequest(url)
  await page.goto(`/reader/${id}`)
  const first = await sent
  try {
    const saved = page.waitForResponse(url, { timeout: 5000 })
    await page.locator('.reader-scroll').evaluate(async (el) => {
      el.dispatchEvent(new Event('scroll'))
      await new Promise(requestAnimationFrame)
      Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))
    })
    const retry = await saved
    expect(retry.ok()).toBe(true)
    expect(retry.request().postDataJSON().position).toEqual(first.postDataJSON().position)
  } finally {
    release()
    await first.response()
  }
})

test('mixed and turned pages keep their shape; a highlight on a turned page lies on its words', async ({ page, baseURL }, info) => {
  const name = await reader(page, baseURL!, 'rm', info)
  const lines = (s: string) => Array.from({ length: 12 }, (_, j) => `${s} line ${j + 1} with some words to select.`)
  const pages: PageSpec[] = [
    { w: 595, h: 842, lines: lines('Portrait') },
    { w: 842, h: 595, lines: lines('Landscape') },
    { w: 595, h: 842, rotate: 90, lines: lines('Turned') },
    { w: 420, h: 595, lines: lines('Small') },
  ]
  const id = await uploadFile(baseURL!, name, '/mixed.pdf', makePdf(pages))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached()
  // Every page's own shape, before it is drawn.
  await expect.poll(() => page.locator('.rpdf-page').evaluateAll((els) => els.map((e) => Math.round((e.clientWidth / e.clientHeight) * 100) / 100)))
    .toEqual([0.71, 1.42, 1.42, 0.71])
  const turned = page.locator('.rpdf-page[data-page="3"]')
  await turned.scrollIntoViewIfNeeded()
  await expect(turned.locator('.textLayer span').first()).toBeAttached()
  // Select a word on the turned page and highlight it.
  const span = turned.locator('.textLayer span', { hasText: 'Turned line 3 ' }).first()
  const spanBox = await span.evaluate((el) => {
    const r = document.createRange()
    r.selectNodeContents(el.firstChild!)
    getSelection()!.removeAllRanges()
    getSelection()!.addRange(r)
    const b = r.getBoundingClientRect()
    return { x: b.x, y: b.y, w: b.width, h: b.height }
  })
  await page.getByRole('toolbar', { name: 'Highlight' }).getByRole('button', { name: 'Highlight green' }).click()
  const mark = turned.locator('.rpdf-mark.c-green').first()
  await expect(mark).toBeAttached()
  const markBox = (await mark.boundingBox())!
  // The mark covers the words (a turned line runs down the page).
  const overlap = Math.max(0, Math.min(markBox.x + markBox.width, spanBox.x + spanBox.w) - Math.max(markBox.x, spanBox.x))
    * Math.max(0, Math.min(markBox.y + markBox.height, spanBox.y + spanBox.h) - Math.max(markBox.y, spanBox.y))
  expect(overlap / (spanBox.w * spanBox.h)).toBeGreaterThan(0.8)
  // The words read down the turned page, so the text layer is turned too.
  expect(spanBox.h).toBeGreaterThan(spanBox.w)
  await shot(page, info, 'reader-71-turned-highlight')
})

test('a zoom keeps the place, a PDF\'s outline is its Contents', async ({ page, baseURL }, info) => {
  const name = await reader(page, baseURL!, 'ro', info)
  const id = await uploadFile(baseURL!, name, '/outline.pdf', makePdf(bookPages(40), [
    { title: 'Opening', page: 1 }, { title: 'The middle', page: 21 }, { title: 'The end', page: 38 },
  ]))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached()
  const toc = await openPanel(page, 'Contents')
  await expect(toc.getByRole('treeitem', { name: 'The middle' })).toBeVisible()
  await shot(page, info, 'reader-72-pdf-contents')
  await toc.getByRole('treeitem', { name: 'The middle' }).click()
  if (await toc.isVisible()) await page.getByRole('button', { name: 'Close sidebar' }).click()
  await expect(where(page)).toContainText('Page 21 of 40')
  // Zoom in twice and out once: still on page 21 (the middle of the
  // screen stays where it was).
  await page.getByRole('button', { name: 'Text and display' }).click()
  const zoomIn = page.getByRole('button', { name: 'Zoom in' })
  await zoomIn.click()
  await zoomIn.click()
  await page.getByRole('button', { name: 'Zoom out' }).click()
  await expect(page.locator('.rpdf-page[data-page="21"] canvas')).toBeAttached()
  const mid = await page.locator('.reader-scroll').evaluate((el) => {
    const y = el.scrollTop + el.clientHeight / 2
    return [...el.querySelectorAll<HTMLElement>('.rpdf-page')].find((p) => p.offsetTop <= y && p.offsetTop + p.offsetHeight >= y)?.dataset.page
  })
  expect(mid).toBe('21')
  await shot(page, info, 'reader-73-pdf-zoomed')
})

test('Find in a book lists every place and goes there', async ({ page, baseURL }, info) => {
  const name = await reader(page, baseURL!, 'rf', info)
  const id = await uploadFile(baseURL!, name, '/book.epub', readFileSync(fx('book.epub')))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}`)
  await expect(page.getByRole('article', { name: 'Chapter' }).locator('img').first()).toBeVisible()
  const find = await openPanel(page, 'Find')
  await find.getByRole('searchbox', { name: 'Find in book' }).fill('Andersen')
  await expect(find.getByRole('status')).toContainText(/\d+ place/)
  const results = find.locator('.reader-found li')
  expect(await results.count()).toBeGreaterThan(0)
  await shot(page, info, 'reader-74-find-book')
  await results.first().getByRole('button').click()
  if (isPhone(info)) await expect(find).toBeHidden()
  // The words are shown on the page and on screen.
  await expect.poll(() => page.evaluate(() => (CSS as unknown as { highlights: Map<string, unknown> }).highlights.has('reader-found'))).toBe(true)
  // The words found are the ones searched for, and on screen.
  await page.waitForTimeout(600)
  const shown = await page.evaluate(() => {
    const h = (CSS as unknown as { highlights: Map<string, Set<Range>> }).highlights.get('reader-found')!
    const r = [...h][0]
    const b = r.getBoundingClientRect()
    const v = document.querySelector('.reader-scroll')!.getBoundingClientRect()
    return { text: r.toString(), inside: b.bottom > v.top + 4 && b.top < v.bottom - 4 }
  })
  expect(shown).toEqual({ text: 'Andersen', inside: true })
  await shot(page, info, 'reader-75-find-book-shown')
})

test('Find in a PDF, through the content index', async ({ page, baseURL }, info) => {
  const name = await reader(page, baseURL!, 'rq', info)
  const pages = bookPages(12)
  pages[8].lines[5] = 'Here the white whale surfaces at last, far from the ship.'
  const id = await uploadFile(baseURL!, name, '/whale.pdf', makePdf(pages))
  const me = await api(baseURL!, name, password)
  // The index reads it in its lane: asked until it has.
  await expect.poll(async () => (await me.call('GET', `/reader/${id}/find?q=${encodeURIComponent('white whale')}`) as { state: string }).state, { timeout: 60_000 }).toBe('ready')
  await me.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}`)
  await expect(page.locator('.rpdf-page[data-page="1"] .textLayer span').first()).toBeAttached()
  const find = await openPanel(page, 'Find')
  await find.getByRole('searchbox', { name: 'Find in PDF' }).fill('white whale')
  await expect(find.getByRole('status')).toHaveText('1 place')
  await expect(find.locator('.reader-found')).toContainText('Page 9')
  await shot(page, info, 'reader-76-find-pdf')
  await find.locator('.reader-found button').first().click()
  await expect(where(page)).toContainText('Page 9 of 12')
  await expect.poll(() => page.evaluate(() => (CSS as unknown as { highlights: Map<string, unknown> }).highlights.has('reader-found'))).toBe(true)
  await shot(page, info, 'reader-77-find-pdf-shown')
})

// follow goes to an address as a link in the app does, the reader staying.
const follow = (page: Page, to: string) => page.evaluate((url) => {
  history.pushState({ at: (history.state?.at ?? 0) + 1, from: location.pathname + location.search }, '', url)
  dispatchEvent(new PopStateEvent('popstate'))
}, to)

test('a link to a place in the book or PDF already open goes there, and Back returns', async ({ page, baseURL }, info) => {
  const name = await reader(page, baseURL!, 'rl', info)
  const pdf = await uploadFile(baseURL!, name, '/thirty.pdf', makePdf(bookPages(30)))
  const book = await uploadFile(baseURL!, name, '/book.epub', readFileSync(fx('book.epub')))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${pdf}`)
  await expect(where(page)).toContainText('Page 1 of 30')
  await follow(page, `/reader/${pdf}?page=17`)
  await expect(where(page)).toContainText('Page 17 of 30')
  await expect(page.locator('.rpdf-page[data-page="17"]')).toBeInViewport()
  await follow(page, `/reader/${pdf}?page=9`)
  await expect(where(page)).toContainText('Page 9 of 30')
  await page.getByRole('button', { name: /^Back to/ }).click()
  await expect(where(page)).toContainText('Page 17 of 30')

  await page.goto(`/reader/${book}`)
  const article = page.getByRole('article', { name: 'Chapter' })
  await expect(article.locator('img').first()).toBeVisible()
  const a = await api(baseURL!, name, password)
  const long = longest((await a.call('POST', `/reader/${book}/open`)).chapters)
  await a.dispose()
  await follow(page, `/reader/${book}?chapter=${long}&q=Andersen`)
  await expect(article).toContainText('BIBLIOGRAPHY')
  await expect.poll(() => page.evaluate(() => (CSS as unknown as { highlights: Map<string, unknown> }).highlights.has('reader-found'))).toBe(true)
})

const longest = (chapters: { weight: number }[]) => chapters.reduce((best, c, i) => (c.weight > chapters[best].weight ? i : best), 0)

test('a book in pages: whole pages at every width, and the place held as the text grows', async ({ page, baseURL }, info) => {
  const name = await reader(page, baseURL!, 'rpg', info)
  const id = await uploadFile(baseURL!, name, '/book.epub', readFileSync(fx('book.epub')))
  const a = await api(baseURL!, name, password)
  const long = longest((await a.call('POST', `/reader/${id}/open`)).chapters)
  await a.call('PUT', '/me/reader', { ...(await a.call('GET', '/me/reader')), $schema: undefined, defaultModel: undefined, defaultVoice: undefined, speech: undefined, flow: 'pages', width: 'narrow' })
  await a.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}?chapter=${long}`)
  const sc = page.locator('.reader-scroll.epub-pages')
  await expect(page.getByRole('article', { name: 'Chapter' })).toContainText('BIBLIOGRAPHY')
  // The columns are one screen apart, as the turns are.
  const wide = () => page.locator('.reader-page').evaluate((el) => el.getBoundingClientRect().width)
  const room = await sc.evaluate((el) => el.clientWidth)
  expect(Math.abs(await wide() - room)).toBeLessThan(2)
  for (let i = 0; i < 19; i++) await page.keyboard.press('ArrowRight')
  await expect(page.locator('.reader-pageno')).toContainText(/^20 \//)
  await page.waitForTimeout(400)
  // The first words on the page, marked to be found again.
  await sc.evaluate((el) => {
    const v = el.getBoundingClientRect()
    const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
    const r = document.createRange()
    for (let n = walk.nextNode(); n; n = walk.nextNode()) {
      for (let i = 0; i < (n as Text).data.length; i++) {
        r.setStart(n, i)
        r.setEnd(n, i + 1)
        const b = r.getBoundingClientRect()
        if (b.width && b.left >= v.left && b.right <= v.right) {
          ;(window as unknown as { kept: Range }).kept = r
          return
        }
      }
    }
  })
  const held = () => sc.evaluate((el) => {
    const b = (window as unknown as { kept: Range }).kept.getBoundingClientRect()
    const v = el.getBoundingClientRect()
    return { shown: b.left >= v.left - 1 && b.right <= v.right + 1, whole: Math.abs(el.scrollLeft / el.clientWidth - Math.round(el.scrollLeft / el.clientWidth)) < 0.02 }
  })
  expect(await held()).toEqual({ shown: true, whole: true })
  await page.getByRole('button', { name: 'Text and display' }).click()
  const look = page.getByRole('dialog', { name: 'Text and display' })
  for (let i = 0; i < 3; i++) await look.getByRole('button', { name: 'Larger text' }).click()
  await expect.poll(held).toEqual({ shown: true, whole: true })
  await expect(page.locator('.reader-pageno')).not.toContainText(/^20 \//)
  await page.keyboard.press('Escape')
  await expect(look).toBeHidden()
  if (!isPhone(info)) {
    await openPanel(page, 'Contents')
    await expect.poll(() => sc.evaluate((el) => el.clientWidth)).toBeLessThan(room)
    await expect.poll(held).toEqual({ shown: true, whole: true })
  }
  await shot(page, info, 'reader-78-pages-held')
})

test('a chapter that cannot be fetched leaves no other text, and Try again brings it', async ({ page, baseURL }, info) => {
  const name = await reader(page, baseURL!, 'rc', info)
  const id = await uploadFile(baseURL!, name, '/book.epub', readFileSync(fx('book.epub')))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}`)
  const article = page.getByRole('article', { name: 'Chapter' })
  await expect(article.locator('img').first()).toBeVisible()
  const next = `**/api/v1/reader/${id}/chapters/*`
  await page.route(next, (r) => r.abort())
  await page.getByRole('button', { name: 'Next chapter' }).click()
  await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible()
  await expect(article).toBeEmpty()
  await page.unroute(next)
  await page.getByRole('button', { name: 'Try again' }).click()
  await expect(article).not.toBeEmpty()
  await expect(page.getByRole('button', { name: 'Try again' })).toHaveCount(0)
})
