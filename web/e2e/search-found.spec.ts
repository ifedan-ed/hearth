// How the search shows what it finds, over made-up answers of every kind
// that arrive at their own pace (searchmock.ts): the best first, a file
// found by its name and its words once, nothing on screen moving as the
// rest arrives, the keyboard, the searches made last, one kind and a
// time kept in the address, a source that does not answer, nothing
// found, and the accessibility rules in both themes.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { audit, type Known } from './a11y'
import { api, isPhone, makeUser, password, signIn, signedIn, unique, watchPolicy } from './helpers'
import { mockSearch, usual } from './searchmock'

const field = (page: Page) => page.getByRole('combobox', { name: 'Search' })
const options = (page: Page) => page.getByRole('listbox', { name: 'Search results' }).getByRole('option')

// The foot's kinds scroll sideways and take no focus of their own: the
// field keeps it, and its arrow keys walk them and bring each into view
// (the test below does).
const known: Known[] = [{ rule: 'scrollable-region-focusable', target: /\.box-foot/, reason: 'walked and scrolled by the field\'s arrow keys' }]

async function person(page: Page, baseURL: string, info: TestInfo) {
  const who = unique(info, 'fnd')
  await makeUser(baseURL, who)
  await signIn(page, who, password)
  await signedIn(page)
}

async function open(page: Page, info: TestInfo) {
  await page.goto('/files')
  if (isPhone(info)) await page.getByRole('button', { name: 'Search', exact: true }).click()
  await field(page).click()
}

test('the box: the best first, each thing once, and nothing moves', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await person(page, baseURL!, info)
  await mockSearch(page)
  await open(page, info)
  await field(page).fill('budget')
  await expect(options(page).first()).toBeVisible()
  // Past the moment the best may still change: from here every row keeps
  // its place while the words inside files and the mail come in.
  await page.waitForTimeout(200)
  const places = () => options(page).evaluateAll((all) => all.filter((o) => o.querySelector('.found-text')).map((o) => [o.querySelector('.found-name')!.textContent, (o as HTMLElement).offsetTop]))
  const early = await places()
  expect(early.length).toBeGreaterThan(2)
  await expect(options(page).filter({ hasText: 'Budget for the workshop' })).toHaveCount(1)
  const late = await places()
  expect(late.slice(0, early.length)).toEqual(early)
  expect(late.length).toBeGreaterThan(early.length)

  // Found by its name and by its words: one result.
  await expect(options(page).filter({ hasText: 'budget 2027.txt' })).toHaveCount(1)
  await expect(options(page).first().locator('mark').first()).toHaveText(/budget/i)
  await expect(page.getByRole('option', { name: 'Files 8, show all' })).toBeVisible()
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme })
    expect((await audit(page, info, `search box, ${colorScheme}`, known, '.search')).fresh).toEqual([])
  }
  // Every row the arrows reach is in view, never under the foot, and so
  // is the last kind at the foot's end.
  const n = await options(page).count()
  for (let i = 0; i < n; i++) {
    await field(page).press('ArrowDown')
    const seen = await options(page).nth(i).evaluate((o) => {
      const r = o.getBoundingClientRect(), at = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)
      return o.contains(at)
    })
    expect(seen, `row ${i + 1} of ${n} is in view`).toBe(true)
  }
  expect(policy).toEqual([])
})

test('the keyboard, and the searches made last', async ({ page, baseURL }, info) => {
  await person(page, baseURL!, info)
  await mockSearch(page, {})
  await open(page, info)
  // Enter with nothing chosen: every result.
  await field(page).fill('budget')
  await expect(options(page).first()).toBeVisible()
  await field(page).press('Enter')
  await expect(page).toHaveURL(/\/search\?q=budget$/)

  await open(page, info)
  // Before one types: the search made last. Arrows and Enter take it.
  await expect(options(page).filter({ hasText: /^budget$/ })).toBeVisible()
  await field(page).press('ArrowDown')
  await field(page).press('Enter')
  await expect(field(page)).toHaveValue('budget')
  await expect(options(page).filter({ hasText: 'budget 2027.txt' })).toBeVisible()
  // Down to the second row and back up to the first; the field says which.
  await field(page).press('ArrowDown')
  await field(page).press('ArrowDown')
  await expect(options(page).nth(1)).toHaveAttribute('aria-selected', 'true')
  await field(page).press('ArrowUp')
  await expect(options(page).first()).toHaveAttribute('aria-selected', 'true')
  await expect(field(page)).toHaveAttribute('aria-activedescendant', (await options(page).first().getAttribute('id'))!)
  await field(page).press('Escape')
  await expect(page.locator('.search-results')).toHaveCount(0)

  // Cleared, they are gone.
  await open(page, info)
  await field(page).fill('')
  await options(page).filter({ hasText: 'Clear recent searches' }).click()
  await expect(page.locator('.search-results')).toHaveCount(0)
  expect(await page.evaluate(() => Object.keys(localStorage).filter((k) => k.startsWith('hearth.search.recent')))).toEqual([])
})

test('one kind and a time, kept in the address', async ({ page, baseURL }, info) => {
  await person(page, baseURL!, info)
  await mockSearch(page, {})
  await page.goto('/search?q=budget')
  const kinds = page.getByRole('navigation', { name: 'Search groups' }), rows = page.locator('.search-list > li')
  await expect(page.getByRole('region', { name: 'Best matches' }).locator('li')).toHaveCount(4)
  // All has answered at once, and the page still says so once its own
  // waits are over (it once went back to "Still looking").
  await page.waitForTimeout(600)
  await expect(page.getByRole('status').filter({ hasText: /^\d+ results$/ })).toBeVisible()
  await expect(kinds.getByRole('link', { name: /^Files/ })).toContainText('8')
  await expect(rows.filter({ hasText: 'budget 2027.txt' })).toHaveCount(1)

  // One kind: what was found of it already is there with no wait.
  await kinds.getByRole('link', { name: /^Files/ }).click()
  await expect(page).toHaveURL(/q=budget&group=files$/)
  await expect(rows).toHaveCount(8)
  // Found by its words: the passage, and the page it opens at.
  const inside = rows.filter({ hasText: 'Annual report.pdf' })
  await expect(inside).toContainText('Page 12')
  await expect(inside.getByRole('link')).toHaveAttribute('href', '/pdf/21?page=12')
  await expect(inside.locator('mark')).toHaveText('budget')
  // A time: the older files leave.
  await page.getByRole('combobox', { name: 'When' }).selectOption('week')
  await expect(page).toHaveURL(/group=files&when=week$/)
  await expect(rows).toHaveCount(3)
  await expect(rows.filter({ hasText: '2026 final' })).toHaveCount(0)
  await page.goBack()
  await expect(rows).toHaveCount(8)
  await expect(page.getByRole('combobox', { name: 'When' })).toHaveValue('')
  // Back at everything, nothing is asked again.
  await page.evaluate(() => { (window as unknown as { searchAsked: string[] }).searchAsked.length = 0 })
  await page.goBack()
  await expect(page.getByRole('region', { name: 'Best matches' })).toBeVisible()
  expect(await page.evaluate(() => (window as unknown as { searchAsked: string[] }).searchAsked)).toEqual([])

  // Not in Firefox: axe's target-size rule crashes Playwright's Firefox
  // when it runs within a second of these rows being drawn (2026-12-24;
  // it passes after 1.5 s, and nothing the page does itself crashes it).
  for (const colorScheme of info.project.name === 'desktop-firefox' ? [] : ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme })
    expect((await audit(page, info, `search page, ${colorScheme}`, [], '.app-page')).fresh).toEqual([])
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1)
})

test('the same word again after the field was emptied', async ({ page, baseURL }, info) => {
  await person(page, baseURL!, info)
  await mockSearch(page, {})
  await page.goto('/search?q=budget')
  const best = page.getByRole('region', { name: 'Best matches' }).locator('li'), word = page.getByRole('searchbox', { name: 'Search' })
  await expect(best).toHaveCount(4)
  await word.fill('')
  await expect(best).toHaveCount(0)
  await word.fill('budget')
  await expect(best).toHaveCount(4)
})

test('a source that does not answer, and nothing found', async ({ page, baseURL }, info) => {
  await person(page, baseURL!, info)
  await mockSearch(page, usual, { fails: 'mail' })
  await page.goto('/search?q=budget')
  await expect(page.getByRole('status').filter({ hasText: /^Still looking: / })).toBeVisible()
  await expect(page.getByRole('status').filter({ hasText: 'Mail did not answer' })).toBeVisible()
  await expect(page.getByRole('status').filter({ hasText: /^\d+\+? results$/ })).toBeVisible()
  await page.evaluate(() => { (window as unknown as { searchAsked: string[] }).searchAsked.length = 0 })
  await page.getByRole('button', { name: 'Try again' }).click()
  await expect.poll(() => page.evaluate(() => (window as unknown as { searchAsked: string[] }).searchAsked)).toContain('mail')

  // Nothing: one thing to try, which here finds something.
  await page.goto('/search?q=budget%20of')
  await expect(page.getByRole('region', { name: 'Best matches' })).toBeVisible()
  await page.goto('/search?q=my%20budget')
  await expect(page.getByText('Nothing found for “my budget”')).toBeVisible()
  await page.getByRole('link', { name: 'Search for “budget” alone' }).click()
  await expect(page).toHaveURL(/\/search\?q=budget$/)
  await expect(page.getByRole('region', { name: 'Best matches' })).toBeVisible()
})

// The real server: a file whose name and words both match is one result,
// and When narrows the index by date.
test('from the server: one result for a file, and only what is recent', async ({ page, baseURL }, info) => {
  const who = unique(info, 'fnr')
  await makeUser(baseURL!, who)
  const c = await api(baseURL!, who, password)
  await c.call('PUT', '/files/content?path=' + encodeURIComponent('/marlinspike list.txt'), 'One marlinspike, two fids.')
  await expect.poll(async () => ((await c.call('GET', '/index/search?q=marlinspike')) as { hits: unknown[] }).hits.length, { timeout: 60_000 }).toBe(1)
  const hits = async (after: number) => ((await c.call('GET', `/index/search?q=marlinspike&after=${encodeURIComponent(new Date(Date.now() + after).toISOString())}`)) as { hits: unknown[] }).hits.length
  expect(await hits(-86400_000)).toBe(1)
  expect(await hits(86400_000)).toBe(0)
  await c.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/search?q=marlinspike&when=week')
  const row = page.locator('.search-list li').filter({ hasText: 'marlinspike list.txt' })
  await expect(row.locator('.found-passage')).toContainText('two fids')
  await expect(row).toHaveCount(1)
})
