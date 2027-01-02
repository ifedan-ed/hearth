// Saved pages (internal/savedpages) against the stand-in ArchiveBox: a
// person connecting their own with a key, its test, a key refused and
// disconnecting; the address the administrators offer; the list with its
// search, tags, pages and the search inside pages, cancelled too; a
// page as clean text, as all its text, as it was saved (sandboxed: a page
// that tries to run scripts, load from elsewhere and leave does none of
// it), its picture, PDF and video; words selected into Notes; an address
// sent to the archive; an archive that is down; and nothing of it in
// Hearth's own search or for anyone else. Desktop, phone and iPhone
// (WebKit). Screenshots saved-*.
import { expect, test, type Page, type Request } from '@playwright/test'
import { adminPassword, makeUser, nav, password, shot, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'
import { ARCHIVE, ARCHIVE_KEY, archiveServer, savedPagesFor } from './savedpages'

const GARDEN = 'A year in a small garden'
const THREAD = 'Which bread flour do you use? : baking'
const FILM = 'How a lighthouse lamp turns'
const POSTER = 'Harbour festival programme'
const LEAFLET = 'Tide tables for the spring'
const HARM = 'Free prizes'

async function reader(page: Page, baseURL: string, name: string) {
  await makeUser(baseURL, name)
  await savedPagesFor(baseURL, name)
  await signIn(page, name, password)
  await signedIn(page)
}

const list = (page: Page) => page.getByRole('list', { name: 'Saved pages' })
const find = (page: Page) => page.getByRole('searchbox', { name: 'Find in Saved pages' })

async function open(page: Page, title: string) {
  await page.goto('/files/saved?q=' + encodeURIComponent(title))
  await list(page).getByRole('link', { name: title }).first().click()
  await expect(page.getByRole('heading', { name: title, level: 1 })).toBeVisible()
}

const within = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)

test('the list: search, tags, more, and Back where it was', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await reader(page, baseURL!, unique(info, 'sv'))
  await page.goto('/files')
  await (await nav(page, 'Files')).getByRole('link', { name: 'Saved pages' }).click()
  await expect(page.getByRole('heading', { name: 'Saved pages', level: 1 })).toBeVisible()
  const rows = list(page).getByRole('listitem')
  // Pages the other projects sent a moment ago may stand above it.
  await expect(list(page).getByRole('link', { name: GARDEN })).toBeVisible()
  await shotThemes(page, info, 'saved-1-list')
  expect(await within(page)).toBeLessThanOrEqual(0)
  const first = await list(page).textContent()
  const next = page.getByRole('button', { name: 'Next', exact: true })
  await next.click()
  await expect(page).toHaveURL(/page=2/)
  await expect(list(page)).not.toHaveText(first!)

  // Down the second page, a page and back: the same rows, the same place.
  const far = rows.nth(20).getByRole('link')
  const name = (await far.locator('.list-title').textContent())!
  await far.scrollIntoViewIfNeeded()
  await far.click()
  await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible()
  await page.getByRole('main').getByRole('button', { name: 'Saved pages' }).click()
  await expect(page).toHaveURL(/page=2/)
  await expect(rows.nth(20)).toContainText(name)
  await expect(rows.nth(20)).toBeInViewport()

  // Words, a tag, both; in the address.
  await find(page).fill('smallgard')
  await expect(rows).toHaveCount(1)
  await expect(rows.first()).toContainText(GARDEN)
  await expect(page).toHaveURL(/q=smallgard/)
  // The whole list from the navigation, and Back: the search again.
  await (await nav(page, 'Files')).getByRole('link', { name: 'Saved pages' }).click()
  await expect(find(page)).toHaveValue('')
  await page.goBack()
  await expect(find(page)).toHaveValue('smallgard')
  await expect(rows).toHaveCount(1)
  await find(page).fill('')
  await page.getByRole('combobox', { name: 'Tag' }).selectOption('video')
  await expect(rows).toHaveCount(1)
  await expect(rows.first()).toContainText(FILM)
  await page.reload()
  await expect(rows).toHaveCount(1)

  // Words of the text only: the archive finds them when asked to.
  await page.goto('/files/saved?q=quince+blossom')
  await expect(page.getByText('No pages found')).toBeVisible()
  await page.getByRole('button', { name: 'Search inside pages' }).click()
  await expect(page.getByRole('list', { name: 'Inside pages' }).getByRole('link', { name: GARDEN })).toBeVisible()
  await shot(page, info, 'saved-2-inside')
  expect(policy).toEqual([])
})

test('a page: its text, and words into Notes', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await reader(page, baseURL!, unique(info, 'st'))
  await open(page, GARDEN)
  const text = page.getByRole('article', { name: GARDEN })
  await expect(text.getByRole('heading', { name: 'The quiet months' })).toBeVisible()
  await expect(text.getByRole('link', { name: 'climbing kinds' })).toHaveAttribute('href', 'https://www.smallgardens.example/plants/beans')
  await shotThemes(page, info, 'saved-3-text')
  expect(await within(page)).toBeLessThanOrEqual(0)

  await page.evaluate(() => {
    const p = [...document.querySelectorAll('.saved-text p')].find((x) => x.textContent!.includes('nine days'))!
    p.scrollIntoView({ block: 'center' })
    const r = document.createRange()
    r.selectNodeContents(p)
    getSelection()!.removeAllRanges()
    getSelection()!.addRange(r)
  })
  const save = page.getByRole('button', { name: 'Save to Notes' })
  await expect(save).toBeVisible()
  await expect(save).toBeInViewport()
  await shot(page, info, 'saved-4-selected')
  await save.click()
  const dialog = page.getByRole('dialog', { name: 'Save to Notes' })
  await expect(dialog.getByLabel('Title')).toHaveValue(GARDEN)
  await shotThemes(page, info, 'saved-5-to-notes')
  await dialog.getByRole('button', { name: 'Save', exact: true }).click()
  await page.getByRole('button', { name: 'Open', exact: true }).click()
  await expect(page).toHaveURL(/\/notes\/p\//)
  const note = page.getByRole('main')
  await expect(note.locator('blockquote')).toContainText('quince blossom for nine days')
  await expect(note.getByRole('textbox', { name: 'Page text' })).toContainText('www.smallgardens.example/essays/a-year')

  // A forum's clean text is its first line, so it opens on all of it and
  // says so; an article does not.
  await expect(page.getByText('Showing all the text')).toHaveCount(0)
  await open(page, THREAD)
  await expect(page.getByRole('tab', { name: 'All text' })).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByRole('article')).toContainText('stone ground')
  await expect(page.getByText('Showing all the text: the clean version leaves out most of this page.')).toBeVisible()
  await shotThemes(page, info, 'saved-18-all-text')
  await page.getByRole('tab', { name: 'Text', exact: true }).click()
  await expect(page.getByRole('article')).toHaveText('Which flour do you use?')
  expect(policy).toEqual([])
})

test('a page as it was saved, and what it cannot do', async ({ page, baseURL }, info) => {
  await reader(page, baseURL!, unique(info, 'sa'))
  // Anything asked of another site, by the page or its frame. Chromium
  // tells of a request the page's policy stopped too, as failed for "csp"
  // before it is sent; one that failed otherwise, or was answered, left.
  const asked: Request[] = []
  page.on('request', (r) => { if (!r.url().startsWith(baseURL!) && /^https?:/.test(r.url())) asked.push(r) })
  await open(page, GARDEN)
  await page.getByRole('tab', { name: 'As saved' }).click()
  const frame = page.frameLocator('iframe.saved-frame')
  await expect(frame.getByRole('heading', { name: GARDEN })).toBeVisible()
  await shotThemes(page, info, 'saved-6-as-saved')

  await open(page, HARM)
  // Its text: the words, and nothing that acts.
  const text = page.getByRole('article', { name: HARM })
  await expect(text).toContainText('You have won')
  await expect(text.locator('script, img, iframe, form, input, svg, [onclick], [style], a[href^="javascript"], a[href^="data"]')).toHaveCount(0)
  await page.getByRole('tab', { name: 'As saved' }).click()
  await expect(frame.getByText('Scripts are off')).toBeVisible()
  const f = page.frames().find((x) => x.url().includes('/saved/page'))!
  expect(await f.evaluate(() => origin).catch(() => 'null')).toBe('null')
  // Long enough for its refresh to have gone somewhere.
  await page.waitForTimeout(1500)
  await expect(frame.getByText('Scripts are off')).toBeVisible()
  await expect(page).toHaveTitle(/Free prizes/)
  expect(asked.filter((r) => r.failure()?.errorText !== 'csp').map((r) => `${r.url()} ${r.failure()?.errorText}`)).toEqual([])

  // Alone in a tab it is as locked in.
  const src = await page.locator('iframe.saved-frame').getAttribute('src')
  const res = await page.request.get(baseURL! + src!)
  expect(res.headers()['content-security-policy']).toMatch(/^sandbox; default-src 'none'/)

  await open(page, POSTER)
  const picture = page.getByRole('img', { name: POSTER })
  await expect.poll(() => picture.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBeGreaterThan(0)
  await shot(page, info, 'saved-7-picture')
  await open(page, LEAFLET)
  await expect(page.getByRole('region', { name: 'PDF' }).locator('canvas').first()).toBeVisible()
  await shot(page, info, 'saved-8-pdf')
  expect(await within(page)).toBeLessThanOrEqual(0)
})

test('a video kept with a page plays and seeks', async ({ page, baseURL }, info) => {
  await reader(page, baseURL!, unique(info, 'sm'))
  await open(page, FILM)
  await page.getByRole('tab', { name: 'Video' }).click()
  const video = page.locator('.saved-media video')
  const gone = page.getByText('This browser cannot play it.')
  await expect.poll(async () => (await gone.isVisible()) || (await video.evaluate((v: HTMLVideoElement) => v.readyState).catch(() => 0)) > 0, { timeout: 15_000 }).toBe(true)
  // Playwright's WebKit on Linux may lack the codec: the file is offered.
  if (await gone.isVisible()) await expect(page.getByRole('link', { name: 'Download' })).toHaveAttribute('href', /media\/0\?download=true$/)
  await shotThemes(page, info, 'saved-9-video')
  const src = page.url().replace(/.*\/files\/saved\//, `${baseURL}/api/v1/saved-pages/`) + '/media/0'
  const part = await page.request.get(src, { headers: { Range: 'bytes=0-99' } })
  expect(part.status()).toBe(206)
  expect((await part.body()).length).toBe(100)
})

test('an address sent to the archive', async ({ page, baseURL }, info) => {
  await reader(page, baseURL!, unique(info, 'sn'))
  await page.goto('/files/saved')
  await page.getByRole('button', { name: 'Save a link' }).click()
  const dialog = page.getByRole('dialog', { name: 'Save a link' })
  await dialog.getByLabel('Address').fill('http://127.0.0.1/admin')
  await dialog.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(dialog.getByRole('alert')).toContainText("Give a web page's address")
  const at = `https://example.org/${unique(info, 'new')}`
  await dialog.getByLabel('Address').fill(at)
  await shot(page, info, 'saved-10-add')
  await dialog.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  await expect(page.getByText('Sent to the archive')).toBeVisible()
  await find(page).fill(at)
  const row = list(page).getByRole('listitem')
  await expect(row).toHaveCount(1)
  // Sent again, it is the page there is, and it is saved in a moment.
  await page.getByRole('button', { name: 'Save a link' }).click()
  await dialog.getByLabel('Address').fill(at)
  await dialog.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page).toHaveURL(/\/files\/saved\/[0-9a-f-]{36}$/)
  await expect(page.getByRole('heading', { name: 'A page just saved', level: 1 })).toBeVisible({ timeout: 30_000 })

  // The clipper's tab offers the archive too.
  await page.goto('/notes/clip#' + encodeURIComponent(JSON.stringify({ u: 'https://example.org/clipped', t: 'Clipped', h: '<p>Words</p>', s: false })))
  await page.getByRole('button', { name: 'Save to archive' }).click()
  await expect(page.getByRole('button', { name: 'Sent to the archive' })).toBeDisabled()
  await shot(page, info, 'saved-11-clip')
})

test('a search inside pages can be cancelled, and a down archive is said here alone', async ({ page, baseURL }, info) => {
  await reader(page, baseURL!, unique(info, 'sd'))
  // Held back until cancelled.
  await page.route(/\/saved-pages\/inside\?/, () => {})
  await page.goto('/files/saved?q=quince')
  await page.getByRole('button', { name: 'Search inside pages' }).click()
  const gone = page.waitForEvent('requestfailed', (r) => r.url().includes('/saved-pages/inside'))
  await shot(page, info, 'saved-12-searching')
  await page.getByRole('button', { name: 'Cancel' }).click()
  await gone
  await expect(page.getByRole('button', { name: 'Search inside pages' })).toBeEnabled()
  await expect(page.getByRole('alert')).toHaveCount(0)

  // The server's own handling is internal/httpapi's TestSavedPagesDown;
  // here, what the screen makes of its answer (the archive is shared).
  const down = { status: 502, contentType: 'application/problem+json', json: { status: 502, code: 'saved_pages_down', message: 'The page archive does not answer' } }
  await page.route(/\/api\/v1\/saved-pages(\/tags)?(\?|$)/, (r) => r.fulfill(down))
  await page.goto('/files/saved')
  await expect(page.getByRole('alert')).toContainText('The page archive does not answer')
  await shotThemes(page, info, 'saved-13-down')
  await page.goto('/files/all')
  await expect(page.getByText('The page archive does not answer')).toHaveCount(0)
  await page.unroute(/\/api\/v1\/saved-pages(\/tags)?(\?|$)/)
  await page.goto('/files/saved')
  await expect(list(page).getByRole('listitem').first()).toBeVisible()
})

test('connecting: one\'s own key, its test, and nothing of it for anyone else', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const who = unique(info, 'sc')
  await makeUser(baseURL!, who)
  await savedPagesFor(baseURL!)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files')
  await expect(page.getByRole('link', { name: 'Saved pages' })).toHaveCount(0)
  await page.goto('/settings/saved-pages')
  // The offered address is filled in; what a key opens is said beside it.
  await expect(page.getByLabel('Address')).toHaveValue(ARCHIVE)
  await expect(page.getByText(/for you alone\. An ArchiveBox administrator's key can read everything in that ArchiveBox/)).toBeVisible()
  const key = page.getByLabel('API key', { exact: true })
  await key.fill('wrong')
  await page.getByRole('button', { name: 'Connect', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('The key is wrong or has expired')
  await shotThemes(page, info, 'saved-14-connect')
  expect(await within(page)).toBeLessThanOrEqual(0)
  // A key goes to no plain address a person typed, and to no private one.
  await page.getByLabel('Address').fill(archiveServer())
  await key.fill(ARCHIVE_KEY)
  await page.getByRole('button', { name: 'Connect', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('Give an address that starts with https://')
  await page.getByLabel('Address').fill(archiveServer().replace('http:', 'https:'))
  await page.getByRole('button', { name: 'Connect', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('private network')
  await page.getByLabel('Address').fill(ARCHIVE)
  await page.getByRole('button', { name: 'Connect', exact: true }).click()
  const box = page.getByRole('region', { name: 'ArchiveBox' })
  await box.getByRole('button', { name: 'Test connection' }).click()
  await expect(box.getByRole('status')).toContainText('ArchiveBox 0.9.72')
  await expect(box.getByText('OK', { exact: true })).toBeVisible()
  await shotThemes(page, info, 'saved-15-connected')
  await page.goto('/files/saved')
  await expect(list(page).getByRole('link', { name: GARDEN })).toBeVisible()

  // Hearth's own search has nothing of it.
  await page.goto('/search?q=garden')
  await expect(page.getByText('Nothing found for “garden”')).toBeVisible()
  await expect(page.getByText(GARDEN)).toHaveCount(0)

  await page.goto('/settings/saved-pages')
  await box.getByRole('button', { name: 'Disconnect' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Disconnect' }).click()
  await expect(key).toBeVisible()
  await page.goto('/files/saved')
  await expect(page.getByText(GARDEN)).toHaveCount(0)
  expect(policy).toEqual([])
})

test('administration: the address offered', async ({ page, baseURL }, info) => {
  await savedPagesFor(baseURL!)
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/saved-pages')
  await expect(page.getByLabel('Suggested address')).toHaveValue(ARCHIVE)
  const server = page.getByLabel(/^Address for Hearth's server/)
  await expect(server).toHaveValue(archiveServer())
  await shotThemes(page, info, 'saved-16-admin')
  expect(await within(page)).toBeLessThanOrEqual(0)
  await server.fill(archiveServer() + '/path')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText("Give the archive's address")
  await server.fill(archiveServer())
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
})
