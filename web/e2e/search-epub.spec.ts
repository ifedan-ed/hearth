// A book found by its words opens at them: the result names the chapter,
// a tap opens the reader at the passage (not at the same word earlier in
// the chapter) with the words marked and on screen, Back returns to where
// one was reading, and following the link saves nothing. A book found by
// its name opens where one was.
import { expect, test, type Page } from '@playwright/test'
import { makeEpub } from './epubgen'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique, uploadFile, watchPolicy } from './helpers'

const filler = (n: number, words = 'The harbour was quiet and the boats lay still on the grey water that morning.') =>
  Array.from({ length: n }, (_, i) => `<p>${words} ${i + 1}.</p>`).join('')

// marked is the words shown as found, and whether all of them are on screen.
const marked = (page: Page) => page.evaluate(() => {
  const h = (CSS as unknown as { highlights: Map<string, Set<Range>> }).highlights.get('reader-found')
  const ranges = h ? [...h] : []
  return {
    words: ranges.map((r) => r.toString()),
    seen: ranges.length > 0 && ranges.every((r) => { const b = r.getBoundingClientRect(); return b.height > 0 && b.top >= 0 && b.bottom <= innerHeight && b.left >= 0 && b.right <= innerWidth }),
  }
})

test('a book found by its words opens at them, and Back returns to the place read', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'sep')
  await makeUser(baseURL!, name)
  const book = await uploadFile(baseURL!, name, '/Sea tales.epub', makeEpub('Sea tales', [
    { file: 'a.xhtml', title: 'The Calm', body: `<h1>The Calm</h1>${filler(60)}` },
    { file: 'b.xhtml', title: 'The Storm', body: `<h1>The Storm</h1>${filler(5)}<p>A kestrel sat on the lantern by day.</p>${filler(50)}<p>At midnight the kestrels tore the <em>lantern</em> from the mast.</p>${filler(30)}` },
    { file: 'c.xhtml', title: 'Landfall', body: `<h1>Landfall</h1>${filler(20)}` },
  ]))
  const me = await api(baseURL!, name, password)
  await me.call('POST', `/reader/${book}/open`)
  await me.call('PUT', `/reader/${book}/progress`, { position: { chapter: 0, at: 0.5 }, percent: 20 })
  const place = async () => (await me.call('POST', `/reader/${book}/open`) as { progress: { percent: number; position: { chapter: number } } }).progress
  await expect.poll(async () => ((await me.call('GET', '/index/search?match=words&q=midnight%20kestrels')) as { hits: unknown[] }).hits.length, { timeout: 90_000 }).toBe(1)

  await signIn(page, name, password)
  await signedIn(page)
  // From the search page.
  await page.goto('/search?q=midnight%20lantern')
  const row = page.locator('.search-list li', { hasText: 'Sea tales.epub' })
  await expect(row.locator('.found-facts')).toContainText('The Storm')
  await expect(row.locator('.found-passage')).toContainText('At midnight the kestrels tore the lantern')
  await shot(page, info, 'search-epub-01-result')
  await row.getByRole('link').click()
  await expect(page).toHaveURL(new RegExp(`/reader/${book}\\?chapter=1&`))
  await expect.poll(() => marked(page)).toEqual({ words: ['midnight', 'lantern'], seen: true })
  await shot(page, info, 'search-epub-02-open')

  // Followed only: the place kept is the one read. Back goes there.
  expect((await place()).position.chapter).toBe(0)
  await page.getByRole('button', { name: 'Back to The Calm · 20%' }).click()
  await expect(page.getByRole('article', { name: 'Chapter' })).toContainText('The Calm')
  await expect(page.getByRole('button', { name: /^Back to / })).toHaveCount(0)

  // From the header's box, the same place.
  await page.goto('/files')
  if (isPhone(info)) await page.getByRole('button', { name: 'Search', exact: true }).click()
  await page.getByRole('combobox', { name: 'Search' }).fill('midnight lantern')
  const option = page.getByRole('option').filter({ hasText: 'Sea tales.epub' })
  await expect(option).toContainText('The Storm')
  await option.click()
  await expect.poll(() => marked(page)).toEqual({ words: ['midnight', 'lantern'], seen: true })

  // By its name: no chapter to go to, the book's own address.
  await page.goto('/search?q=sea%20tales')
  await expect(row.getByRole('link')).toHaveAttribute('href', '/files/all/Sea%20tales.epub')
  expect(policy).toEqual([])
  await me.dispose()
})
