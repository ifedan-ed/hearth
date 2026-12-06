// Search never leaves a blank page, whatever the admins set and whatever
// was deployed since the page loaded (2026-12-06: after search by meaning
// was switched off, a search from a page opened before a deploy went
// blank; the search screen's file was gone and nothing caught it).
//
// - A page from before a deploy: the search's files are missing (404)
//   until the page is loaded again. Searching loads the page and shows
//   the results; were the files to stay missing, the screen says so with
//   Reload under a header that is still there.
// - Each state of the index (Administration, Search index): search by
//   meaning off with the cutoff 0, the index off, and a backlog. From the
//   header's box and by address; names are always found, and In contents
//   says when it is off or still indexing.
// - The settings screen names the two finders alike, and the meaning's
//   choice rests on the index.
//
// The server's side of the backlog (what counts as one, and that what is
// ready is found) is Go's TestIndexSearchStates; here its answer is
// marked "indexing" on the way to the page, since a real backlog of
// fifty waiting documents is not this spec's to build.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

// The settings are the server's, shared by every test: one at a time,
// and put back whatever happens.
test.describe.configure({ mode: 'serial' })

// The search's own files, as a build names them.
const SCREEN = /\/assets\/SearchScreen-[\w-]+\.js$/
const ASKING = /\/assets\/remotes-[\w-]+\.js$/

const gone = { status: 404, contentType: 'text/plain; charset=utf-8', body: '404 page not found' }

// person makes an account with one file, found by its name ("quillname")
// and by a word inside it ("tarnword"), and waits for the index.
async function person(baseURL: string, info: TestInfo) {
  const who = unique(info, 'sst')
  await makeUser(baseURL, who)
  const c = await api(baseURL, who, password)
  await c.call('POST', '/files/folder', { path: '/Boats' })
  await c.call('PUT', `/files/content?path=${encodeURIComponent('/Boats/quillname ledger.txt')}`, 'The tarnword budget for the boat house roof.')
  await expect.poll(async () => ((await c.call('GET', '/index/search?q=tarnword')) as { hits: unknown[] }).hits.length, { timeout: 60_000, intervals: [500] }).toBe(1)
  await c.dispose()
  return who
}

// type puts a term in the header's box (behind the magnifying glass on a phone).
async function type(page: Page, info: TestInfo, term: string) {
  if (isPhone(info)) await page.getByRole('button', { name: 'Search', exact: true }).click()
  const box = page.getByRole('combobox', { name: 'Search' })
  await box.fill(term)
  return box
}

test('a page from before a deploy searches after loading itself again', async ({ page, baseURL }, info) => {
  const who = await person(baseURL!, info)
  await signIn(page, who, password)
  await signedIn(page)

  // The deploy: the files this page would ask for are gone; a page
  // loaded after it gets the new ones.
  let refused = 0
  let loads = 0
  page.on('request', (r) => { if (r.isNavigationRequest() && r.frame() === page.mainFrame()) loads++ })
  for (const file of [SCREEN, ASKING]) {
    await page.route(file, (route) => {
      if (loads > 0) return route.continue()
      refused++
      return route.fulfill(gone)
    })
  }

  const box = await type(page, info, 'quillname')
  await expect.poll(() => refused).toBeGreaterThan(0)
  await box.press('Enter')

  await expect(page).toHaveURL(/\/search\?q=quillname$/)
  await expect(page.getByRole('banner')).toBeVisible()
  await expect(page.getByRole('heading', { name: 'Search', level: 1 })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Files' }).getByRole('link', { name: /quillname ledger\.txt/ })).toBeVisible()
  expect(loads, 'the page loaded itself again').toBe(1)
})

test('a search screen that cannot be fetched says so under the header', async ({ page, baseURL }, info) => {
  const who = await person(baseURL!, info)
  await signIn(page, who, password)
  await signedIn(page)

  // Missing for good: the one load of the page does not bring it.
  let loads = 0
  page.on('request', (r) => { if (r.isNavigationRequest() && r.frame() === page.mainFrame()) loads++ })
  await page.route(SCREEN, (route) => route.fulfill(gone))
  await type(page, info, 'quillname')
  const results = page.getByRole('listbox', { name: 'Search results' })
  await expect(results.getByRole('group', { name: 'Files' }).getByRole('option', { name: /quillname ledger/ })).toBeVisible()
  await results.getByRole('option', { name: 'All results' }).click()

  const said = page.getByRole('alert').filter({ hasText: 'This page could not be shown' })
  await expect(said).toBeVisible()
  await expect(page.getByRole('banner')).toBeVisible()
  expect(loads, 'one load of the page, not a loop').toBe(1)
  await shot(page, info, 'search-states-01-not-shown')

  // The file back, Reload shows the search.
  await page.unroute(SCREEN)
  await said.getByRole('button', { name: 'Reload' }).click()
  await expect(page.getByRole('region', { name: 'Files' }).getByRole('link', { name: /quillname ledger\.txt/ })).toBeVisible()
})

test('search in each state of the index', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(e.message))
  const who = await person(baseURL!, info)
  const admin = await api(baseURL!, 'admin', adminPassword())
  const was = ((await admin.call('GET', '/admin/index')) as { settings: Record<string, unknown> }).settings
  const set = (change: Record<string, unknown>) => admin.call('PUT', '/admin/index', { ...was, ...change })

  const files = page.getByRole('region', { name: 'Files' })
  const contents = page.getByRole('region', { name: 'In contents' })
  const byName = files.getByRole('link', { name: /quillname ledger\.txt/ })
  const byWord = contents.getByRole('link', { name: /quillname ledger\.txt/ })
  const off = page.getByRole('status').filter({ hasText: 'Search in contents is off' })
  const behind = page.getByRole('status').filter({ hasText: 'Still indexing: not everything is found yet' })
  const shell = async () => {
    await expect(page.getByRole('banner')).toBeVisible()
    await expect(page.getByRole('heading', { name: 'Search', level: 1 })).toBeVisible()
  }

  try {
    await signIn(page, who, password)
    await signedIn(page)

    // 1. Search by meaning off, the cutoff 0, the index on (the live
    // server's settings that day). Words and names are found, from the
    // header's box and by address, and nothing is said: nothing is off
    // that this search uses.
    await set({ enabled: true, embedModel: '', minScore: 0 })
    await type(page, info, 'tarnword')
    const results = page.getByRole('listbox', { name: 'Search results' })
    await expect(results.getByRole('group', { name: 'In contents' }).getByRole('option', { name: /quillname ledger/ })).toBeVisible()
    await results.getByRole('option', { name: 'All results' }).click()
    await expect(page).toHaveURL(/\/search\?q=tarnword$/)
    await shell()
    await expect(byWord).toBeVisible()
    await expect(byWord.locator('mark', { hasText: 'tarnword' })).toBeVisible()
    await expect(page.locator('.search-note')).toHaveCount(0)
    await shot(page, info, 'search-states-02-meaning-off')
    await page.goto('/search?q=quillname')
    await shell()
    await expect(byName).toBeVisible()
    await expect(page.locator('.search-note')).toHaveCount(0)

    // 2. A backlog: what is ready is found, and In contents says the
    // index is still behind (the answer marked on its way; see above).
    await page.route('**/api/v1/index/search?*', async (route) => {
      const answer = await route.fetch()
      await route.fulfill({ response: answer, json: { ...(await answer.json()), contents: 'indexing' } })
    })
    await page.goto('/search?q=tarnword')
    await shell()
    await expect(byWord).toBeVisible()
    await expect(contents.locator(behind)).toBeVisible()
    await shot(page, info, 'search-states-03-indexing')
    await page.unroute('**/api/v1/index/search?*')

    // 3. The index off. By address: nothing in contents, said so; the
    // name still found. In contents' own page says it too.
    await set({ enabled: false, embedModel: '', minScore: 0 })
    await page.goto('/search?q=tarnword')
    await shell()
    await expect(contents.locator(off)).toBeVisible()
    await expect(byWord).toHaveCount(0)
    await expect(page.getByText('No results')).toBeVisible()
    await shot(page, info, 'search-states-04-index-off')
    await page.goto('/search?q=quillname')
    await shell()
    await expect(byName).toBeVisible()
    await expect(contents.locator(off)).toBeVisible()
    await shot(page, info, 'search-states-05-index-off-names')
    await page.goto('/search?q=tarnword&group=contents')
    await shell()
    await expect(off).toBeVisible()
    await expect(page.getByText('No results')).toBeVisible()
    // From the header's box: the name, and on to the search page.
    await page.goto('/')
    await signedIn(page)
    await type(page, info, 'quillname')
    await expect(results.getByRole('group', { name: 'Files' }).getByRole('option', { name: /quillname ledger/ })).toBeVisible()
    await expect(results.getByRole('group', { name: 'In contents' })).toHaveCount(0)
    await results.getByRole('option', { name: 'All results' }).click()
    await expect(page).toHaveURL(/\/search\?q=quillname$/)
    await shell()
    await expect(byName).toBeVisible()
    await expect(contents.locator(off)).toBeVisible()
    // No sideways scroll with the note, at any width.
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1)
  } finally {
    await set({})
    await admin.dispose()
  }
  expect(errors).toEqual([])
  expect(policy).toEqual([])
})

test('the settings name the two finders alike', async ({ page, baseURL }, info) => {
  const admin = await api(baseURL!, 'admin', adminPassword())
  const was = ((await admin.call('GET', '/admin/index')) as { settings: Record<string, unknown> }).settings
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/index')
    const words = page.getByRole('switch', { name: 'Search contents by words' })
    const meaning = page.getByRole('combobox', { name: 'Search contents by meaning' })
    await expect(words).toHaveAttribute('aria-checked', 'true')
    await expect(meaning.getByRole('option', { name: 'Off' })).toBeAttached()
    await shot(page, info, 'search-states-06-admin')

    // The index off: the meaning's choice rests on it, and the screen
    // and a search from it still draw.
    await admin.call('PUT', '/admin/index', { ...was, enabled: false })
    await page.reload()
    await expect(words).toHaveAttribute('aria-checked', 'false')
    await expect(meaning).toBeDisabled()
    await shot(page, info, 'search-states-07-admin-off')
    await page.goto('/search?q=index')
    await expect(page.getByRole('banner')).toBeVisible()
    await expect(page.getByRole('heading', { name: 'Search', level: 1 })).toBeVisible()
  } finally {
    await admin.call('PUT', '/admin/index', was)
    await admin.dispose()
  }
})
