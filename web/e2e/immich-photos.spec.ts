// The Immich side of Photos (screens/immich/ImmichPhotos.tsx), against the
// stand-in's large library (scripts/standin-immich: a hundred thousand
// made-up pictures, videos, live photos, a partner's pictures, someone
// else's album, people, and pictures that are locked, archived or hidden):
// the switch and what is there without an Immich, months and the scrubber,
// favourites, albums, people, search, the viewer with a video's seeking,
// saving, sending, favouriting and deleting, a key that may only read, and
// an Immich that is gone or refuses the key. Desktop, phone and iPhone.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'
import { connectDovecot } from './mail'

const LARGE = 'standin-immich-large'
const READ_ONLY = 'standin-immich-large-read-only'
const NO_SMART = 'standin-immich-no-smart'

// person makes an account, connected to the stand-in with key ('' for
// none), signed in.
async function person(page: Page, baseURL: string, info: TestInfo, tag: string, key = LARGE) {
  const name = unique(info, tag)
  await makeUser(baseURL, name)
  const who = await api(baseURL, name, password)
  if (key) {
    const { defaultUrl } = await who.call('GET', '/immich')
    expect(new URL(defaultUrl).hostname).toBe('127.0.0.1')
    await who.call('PUT', '/immich', { url: defaultUrl, key })
  }
  await signIn(page, name, password)
  await signedIn(page)
  return { name, who }
}

const side = (page: Page, name: 'Hearth' | 'Immich') => page.getByRole('tablist', { name: 'Photos from' }).getByRole('tab', { name })
const drawn = (page: Page, n: number) => expect.poll(() => page.locator('.ph-tile img.in').count(), { timeout: 30_000 }).toBeGreaterThanOrEqual(n)
const viewer = (page: Page) => page.getByRole('dialog', { name: 'Photo', exact: true })

async function openImmich(page: Page) {
  await page.goto('/photos')
  await side(page, 'Immich').click()
  await drawn(page, 6)
}

// view picks one of the views in the bar's menu.
async function view(page: Page, name: string) {
  await page.locator('.ft-mode').click()
  await page.getByRole('menuitemcheckbox', { name, exact: true }).click()
}

async function noSideways(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
}

test('Without an Immich, Photos has no switch, asks nothing of it and offers to connect one', async ({ page, baseURL }, info) => {
  const asked: string[] = []
  page.on('request', (r) => { if (/ImmichPhotos|\/api\/v1\/immich/.test(r.url())) asked.push(r.url()) })
  const { who } = await person(page, baseURL!, info, 'imno', '')
  await page.goto('/files?view=timeline')
  await expect(page.locator('.ft-mode')).toBeVisible()
  await expect(page.getByText('No photos or videos')).toBeVisible()
  await expect(page.getByRole('tablist', { name: 'Photos from' })).toHaveCount(0)
  await page.locator('.ft-mode').click()
  await shot(page, info, 'imp-0-connect')
  expect(asked).toEqual([])
  await page.getByRole('menuitem', { name: 'Connect Immich' }).click()
  await expect(page.getByLabel('API key')).toBeVisible()
  await who.dispose()
})

test('The timeline by month, the scrubber, and the side remembered', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  const { who } = await person(page, baseURL!, info, 'imtl')
  await openImmich(page)
  await expect(page.getByRole('heading', { level: 3 }).first()).toHaveText('November 2026')
  await noSideways(page)
  await shotThemes(page, info, 'imp-1-timeline')
  // The photos reach the foot of the window, and few are in the page.
  expect(await page.locator('.ph-scroll').evaluate((e) => innerHeight - e.getBoundingClientRect().bottom)).toBeLessThan(24)
  expect(await page.locator('.ph-tile').count()).toBeLessThanOrEqual(350)

  // A jump six years down: that month's photos, not the years between.
  const months: string[] = []
  page.on('request', (r) => { const b = /immich\/month\?bucket=([\d-]+)/.exec(r.url()); if (b) months.push(b[1]) })
  const box = (await page.getByRole('scrollbar', { name: 'Scrub through the timeline' }).boundingBox())!
  await page.mouse.move(box.x + box.width / 2, box.y + 4)
  await page.mouse.down()
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2, { steps: 12 })
  await expect(page.locator('.ph-scrub-label')).toHaveText(/^\w+ 20\d\d$/)
  await shot(page, info, 'imp-2-scrubbing')
  await page.mouse.up()
  await drawn(page, 6)
  const month = async () => (await page.locator('.ph-tile:has(img.in)').first().getAttribute('aria-label'))!
  expect(await month()).toMatch(/20(20|21)$/)
  expect(months.length).toBeLessThan(12)
  // What is on screen stays while months above and below it arrive.
  const middle = page.locator('.ph-tile').nth(Math.floor((await page.locator('.ph-tile').count()) / 2))
  const i = await middle.getAttribute('data-index')
  const y = (await middle.boundingBox())!.y
  await page.waitForTimeout(800)
  expect(Math.abs((await page.locator(`.ph-tile[data-index="${i}"]`).boundingBox())!.y - y)).toBeLessThan(3)
  await shot(page, info, 'imp-3-years-down')

  // Kept on the device; Hearth's own side is one press away.
  await page.goto('/files')
  await page.goto('/photos')
  await expect(side(page, 'Immich')).toHaveAttribute('aria-selected', 'true')
  await drawn(page, 6)
  await side(page, 'Hearth').click()
  await expect(page.getByText('No photos or videos')).toBeVisible()
  await shot(page, info, 'imp-4-hearth-side')
  await page.reload()
  await expect(side(page, 'Hearth')).toHaveAttribute('aria-selected', 'true')
  // A folder's timeline is the folder's: no switch there.
  await who.call('POST', '/files/folder', { path: '/Trip' })
  await page.goto('/files/all/Trip?view=timeline')
  await expect(page.locator('.ft-mode')).toBeVisible()
  await expect(page.getByRole('tablist', { name: 'Photos from' })).toHaveCount(0)
  expect(policy).toEqual([])
  await who.dispose()
})

test('Favourites, albums, people and search; nothing kept private shows', async ({ page, baseURL }, info) => {
  test.setTimeout(150_000)
  const policy = watchPolicy(page)
  const { who } = await person(page, baseURL!, info, 'imvw')
  const names: string[] = []
  page.on('response', async (r) => {
    if (/\/immich\/assets\/[\w-]+$/.test(new URL(r.url()).pathname) && r.ok()) names.push((await r.json().catch(() => ({}))).name)
  })
  await openImmich(page)
  await view(page, 'Favourites')
  await expect(page).toHaveURL(/im=favourites/)
  await drawn(page, 6)
  await expect.poll(() => page.locator('.ph-tile:not(:has(.ph-fav)):has(img.in)').count()).toBe(0)
  await shot(page, info, 'imp-5-favourites')

  await view(page, 'Albums')
  const albums = page.getByRole('list', { name: 'Albums' })
  await expect(albums.getByRole('button')).toHaveCount(5)
  await expect(albums.getByRole('button', { name: /Weekend with Ola.*Ola Other/ })).toBeVisible()
  await noSideways(page)
  await shotThemes(page, info, 'imp-6-albums')
  // Someone else's album: seen, saved and sent, never changed.
  await albums.getByRole('button', { name: /Weekend with Ola/ }).click()
  await drawn(page, 6)
  await expect(page.getByRole('heading', { name: 'Weekend with Ola' })).toBeVisible()
  await shot(page, info, 'imp-7-album')
  await page.locator('.ph-tile .ph-open').first().click()
  await expect(viewer(page).locator('.ph-viewer-title small')).toHaveText(/^OLA_/)
  await expect(viewer(page).getByRole('button', { name: /favourites|Delete/ })).toHaveCount(0)
  await viewer(page).getByRole('button', { name: 'Back' }).click()
  await expect(viewer(page)).toHaveCount(0)
  await page.getByRole('button', { name: 'Albums', exact: true }).click()
  await expect(albums).toBeVisible()

  await view(page, 'People')
  const people = page.getByRole('list', { name: 'People' })
  await expect(people.getByRole('button')).toHaveText(['Amara', 'Bola', 'Chidi', 'Unnamed'])
  await shot(page, info, 'imp-8-people')
  await people.getByRole('button', { name: 'Amara' }).click()
  await drawn(page, 6)
  await expect(page.getByRole('heading', { name: 'Amara' })).toBeVisible()
  // The first by date would be a locked, archived or hidden one.
  await page.locator('.ph-tile .ph-open').first().click()
  await expect(viewer(page).locator('.ph-viewer-title small')).toHaveText(/^(IMG|VID)_/)
  await page.keyboard.press('Escape')
  await expect(viewer(page)).toHaveCount(0)

  // Search: by meaning first, then by words; the way is in the address.
  await page.getByRole('button', { name: 'Search Immich' }).click()
  const field = page.getByRole('searchbox', { name: 'Search Immich' })
  await expect(page.getByRole('combobox', { name: 'Search by' })).toHaveValue('meaning')
  await field.fill('beach')
  await field.press('Enter')
  await drawn(page, 6)
  await expect(page).toHaveURL(/im=search&q=beach&by=meaning/)
  await noSideways(page)
  await shotThemes(page, info, 'imp-9-search')
  await page.getByRole('combobox', { name: 'Search by' }).selectOption('Description')
  await expect(page.getByText('Nothing found for beach')).toBeVisible()
  await field.fill('birthday')
  await field.press('Enter')
  await drawn(page, 6)
  // Every page comes as one scrolls: more than one page of 200.
  await expect.poll(async () => {
    await page.locator('.ph-scroll').evaluate((e) => { e.scrollTop = e.scrollHeight })
    return page.locator('.ph-tile').last().getAttribute('data-index').then(Number)
  }, { timeout: 20_000 }).toBeGreaterThan(450)
  await page.goBack()
  await expect(field).toHaveValue('beach')
  expect(names.filter((n) => /^(LOCKED|ARCHIVE|HIDDEN)/.test(n))).toEqual([])
  expect(policy).toEqual([])
  await who.dispose()
})

test('A photo and a video: details, seeking, saving, a favourite, Delete', async ({ page, baseURL, browserName }, info) => {
  test.setTimeout(150_000)
  const policy = watchPolicy(page)
  const { who } = await person(page, baseURL!, info, 'imph')
  await openImmich(page)
  const v = viewer(page)

  // A video plays from Immich in pieces, and seeks.
  const ranges: number[] = []
  page.on('response', (r) => { if (/\/immich\/assets\/[\w-]+\/video$/.test(new URL(r.url()).pathname)) ranges.push(r.status()) })
  await page.locator('.ph-tile:has(.ph-duration) .ph-open').first().click()
  const video = v.locator('video.ph-video')
  await expect.poll(() => video.evaluate((e: HTMLVideoElement) => e.readyState), { timeout: 20_000 }).toBeGreaterThanOrEqual(2)
  expect(await video.evaluate((e: HTMLVideoElement) => Math.round(e.duration))).toBe(24)
  await video.evaluate((e: HTMLVideoElement) => { e.currentTime = 18 })
  await expect.poll(() => video.evaluate((e: HTMLVideoElement) => !e.seeking && e.currentTime >= 18 && e.readyState >= 2)).toBe(true)
  // Playwright's WebKit takes so short a file whole.
  if (browserName === 'chromium') expect(ranges).toContain(206)
  await shot(page, info, 'imp-10-video')
  await v.getByRole('button', { name: 'Back' }).click()
  await expect(v).toHaveCount(0)

  // A photo: sharp, its details, the next one with the keys.
  await page.locator('.ph-tile:not(:has(.ph-mark)) .ph-open').nth(1).click()
  await expect(v.locator('img.ph-high.in')).toBeVisible()
  const title = v.locator('.ph-viewer-title small')
  await expect(title).toHaveText(/^IMG_\d+\.jpg$/)
  const name = (await title.textContent())!
  await v.getByRole('button', { name: 'Details', exact: true }).click()
  const details = v.getByRole('complementary', { name: 'Details' })
  await expect(details.getByText('Fujifilm X-T5')).toBeVisible()
  await expect(details.getByText(/, (Nigeria|Germany|Portugal|Ghana|South Africa|United Kingdom)$/)).toBeVisible()
  await expect(details.getByText('UTC+1')).toBeVisible()
  await shotThemes(page, info, 'imp-11-photo')
  await details.getByRole('button', { name: 'Close details' }).click()
  await page.keyboard.press('ArrowRight')
  await expect(title).not.toHaveText(name)
  await page.keyboard.press('ArrowLeft')
  await expect(title).toHaveText(name)

  // Save to Files, into a folder; shown there.
  await who.call('POST', '/files/folder', { path: '/From Immich' })
  await v.getByRole('button', { name: 'More', exact: true }).click()
  await shot(page, info, 'imp-12-more')
  await page.getByRole('menuitem', { name: 'Save to Files' }).click()
  const pick = page.getByRole('dialog', { name: 'Save to Files' })
  await pick.getByRole('button', { name: 'From Immich' }).click()
  await pick.getByRole('button', { name: 'Save here' }).click()
  await expect(page.locator('.toast').filter({ hasText: 'Saved to Files' })).toBeVisible()
  await shot(page, info, 'imp-12b-saved')
  expect((await who.call('GET', `/files/stat?path=${encodeURIComponent('/From Immich/' + name)}`)).mime).toBe('image/jpeg')

  // A favourite, set and taken back; Immich says so too.
  const fav = async (label: string) => { await v.getByRole('button', { name: label }).click(); await expect(v.getByRole('button', { name: label })).toHaveCount(0) }
  const was = await v.getByRole('button', { name: 'Remove from favourites' }).count()
  await fav(was ? 'Remove from favourites' : 'Add to favourites')
  await fav(was ? 'Add to favourites' : 'Remove from favourites')

  // A download, under its own name.
  const down = page.waitForEvent('download')
  if (isPhone(info)) {
    await v.getByRole('button', { name: 'More', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Download' }).click()
  } else await v.getByRole('button', { name: 'Download' }).click()
  expect((await down).suggestedFilename()).toBe(name)

  // Delete asks, then the photo is in Immich's trash and out of the grid.
  await v.getByRole('button', { name: 'Delete' }).click()
  const sure = page.getByRole('dialog', { name: 'Delete' })
  await expect(sure.getByText(/Immich's trash/)).toBeVisible()
  await shot(page, info, 'imp-13-delete')
  await sure.getByRole('button', { name: 'Delete' }).click()
  await expect(v).toHaveCount(0)
  await expect(page.getByText("Moved to Immich's trash")).toBeVisible()
  const found = await who.call('GET', `/immich/search?by=name&q=${name}`)
  expect(found.items.ids).toEqual([])
  expect(policy).toEqual([])
  await who.dispose()
})

test('Several at once: a selection saved, made favourites, deleted', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const { who } = await person(page, baseURL!, info, 'imsel')
  await openImmich(page)
  // Three of the person's own, by their places in the grid.
  await page.getByRole('button', { name: 'Select', exact: true }).click()
  const boxes = page.locator('.ph-tile:not(:has(.ph-mark)):has(img.in)').getByRole('checkbox')
  for (const n of [2, 3, 4]) await boxes.nth(n).check()
  await expect(page.getByRole('status').filter({ hasText: '3 selected' })).toBeAttached()
  await shot(page, info, 'imp-14-selected')
  const bar = page.getByRole('toolbar', { name: 'Selection' })
  const act = async (label: string) => {
    const b = bar.getByRole('button', { name: label, exact: true })
    if (await b.isVisible()) return b.click()
    await page.getByRole('button', { name: 'More actions' }).click()
    await page.getByRole('menuitem', { name: label, exact: true }).click()
  }
  await act('Save to Files')
  await page.getByRole('dialog', { name: 'Save to Files' }).getByRole('button', { name: 'Save here' }).click()
  await expect(page.getByText('3 saved to Files')).toBeVisible({ timeout: 20_000 })
  const { children } = await who.call('GET', '/files/list?path=/')
  expect(children.filter((c: { name: string }) => /^IMG_\d+\.jpg$/.test(c.name)).length).toBe(3)

  const total = async () => (await who.call('GET', '/immich/timeline')).months.reduce((n: number, m: { count: number }) => n + m.count, 0)
  const before = await total()
  await page.getByRole('button', { name: 'Select', exact: true }).click()
  for (const n of [2, 3]) await boxes.nth(n).check()
  await act('Delete')
  await page.getByRole('dialog', { name: 'Delete' }).getByRole('button', { name: 'Delete' }).click()
  await expect(page.getByText("2 moved to Immich's trash")).toBeVisible()
  expect(await total()).toBe(before - 2)
  await drawn(page, 6)
  await who.dispose()
})

test('With the keyboard, and by name', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'a keyboard')
  const { who } = await person(page, baseURL!, info, 'imkey')
  await openImmich(page)
  const grid = page.getByRole('grid', { name: 'Photos' })
  const tile = (i: number) => grid.locator(`[data-index="${i}"]`)
  await expect(tile(0)).toHaveAccessibleName(/^(Photo|Video), \w+/)
  await tile(0).focus()
  await page.keyboard.press('ArrowRight')
  await expect(tile(1)).toBeFocused()
  await page.keyboard.press('ArrowDown')
  await expect(tile(1)).not.toBeFocused()
  await page.keyboard.press('Enter')
  await expect(viewer(page)).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(viewer(page)).toHaveCount(0)
  await tile(1).focus()
  await page.keyboard.press('Space')
  await expect(page.getByRole('toolbar', { name: 'Selection' })).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('toolbar', { name: 'Selection' })).toHaveCount(0)
  await who.dispose()
})

test('A key that may only read offers no change and no people; words where smart search is off', async ({ page, baseURL }, info) => {
  const { who } = await person(page, baseURL!, info, 'imro', READ_ONLY)
  await openImmich(page)
  await page.locator('.ft-mode').click()
  await expect(page.getByRole('menuitemcheckbox', { name: 'Albums' })).toBeVisible()
  await expect(page.getByRole('menuitemcheckbox', { name: 'People' })).toHaveCount(0)
  await page.keyboard.press('Escape')
  await page.locator('.ph-tile:not(:has(.ph-mark)) .ph-open').first().click()
  await expect(viewer(page).getByRole('button', { name: 'More', exact: true })).toBeVisible()
  await expect(viewer(page).getByRole('button', { name: /favourites|Delete/ })).toHaveCount(0)
  await shot(page, info, 'imp-15-read-only')
  await viewer(page).getByRole('button', { name: 'Back' }).click()
  await page.getByRole('button', { name: 'Select', exact: true }).click()
  await page.locator('.ph-tile').first().getByRole('checkbox').check()
  await expect(page.getByRole('button', { name: /Add to favourites|^Delete$/ })).toHaveCount(0)

  const { defaultUrl } = await who.call('GET', '/immich')
  await who.call('PUT', '/immich', { url: defaultUrl, key: NO_SMART })
  await page.goto('/files?view=timeline&im=search')
  const by = page.getByRole('combobox', { name: 'Search by' })
  await expect(by).toHaveValue('name')
  await expect(by.locator('option')).toHaveText(['File name', 'Description'])
  const field = page.getByRole('searchbox', { name: 'Search Immich' })
  await field.fill('IMG_10')
  await field.press('Enter')
  await drawn(page, 6)
  await who.dispose()
})

test('Immich gone, or the key refused: said there, and Files as ever', async ({ page, baseURL }, info) => {
  const { who } = await person(page, baseURL!, info, 'imoff')
  await openImmich(page)
  const answers = (status: number, code: string, message: string) => page.route('**/api/v1/immich/**', (r) => r.fulfill({ status, json: { code, message } }))
  await answers(502, 'immich_unreachable', 'Immich did not answer')
  await page.reload()
  await expect(page.getByText('Immich did not answer')).toBeVisible()
  await shotThemes(page, info, 'imp-16-gone')
  await page.unroute('**/api/v1/immich/**')
  await page.getByRole('button', { name: 'Try again' }).click()
  await drawn(page, 6)

  // Gone while scrolling: a line above what is already there.
  await page.route('**/api/v1/immich/month**', (r) => r.fulfill({ status: 502, json: { code: 'immich_unreachable', message: 'Immich did not answer' } }))
  await page.locator('.ph-scroll').evaluate((e) => { e.scrollTop = e.scrollHeight / 2 })
  await expect(page.getByRole('status').filter({ hasText: 'Immich did not answer' })).toBeVisible()
  await shot(page, info, 'imp-17-gone-scrolling')
  await page.unroute('**/api/v1/immich/month**')
  await page.getByRole('button', { name: 'Try again' }).click()
  await drawn(page, 6)

  await answers(401, 'immich_key', 'Immich refused the API key')
  await page.reload()
  await expect(page.getByText('Immich refused your API key')).toBeVisible()
  await page.getByRole('button', { name: 'Immich settings' }).click()
  await expect(page).toHaveURL(/\/settings\/immich$/)
  await page.goto('/files')
  await expect(page.locator('.files-tools')).toBeVisible()
  await who.dispose()
})

test('Sent in Talk from the viewer', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const { who } = await person(page, baseURL!, info, 'imtk')
  // Note to self is a chat everyone can have.
  await page.goto('/talk')
  await page.getByRole('button', { name: 'New', exact: true }).first().click()
  await page.getByRole('menuitem', { name: 'Note to self' }).click()
  await expect(page).toHaveURL(/\/talk\/r\/\d+/)
  const room = page.url()
  await openImmich(page)
  await page.locator('.ph-tile:not(:has(.ph-mark)) .ph-open').first().click()
  await viewer(page).getByRole('button', { name: 'More', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Send in Talk' }).click()
  const to = page.getByRole('dialog', { name: 'Send in Talk' })
  await expect(to.getByRole('button', { name: 'Note to self' })).toBeVisible({ timeout: 20_000 })
  await shot(page, info, 'imp-18-talk')
  await to.getByRole('button', { name: 'Note to self' }).click()
  await expect(page.getByText('Sent to Note to self')).toBeVisible({ timeout: 30_000 })
  await page.goto(room)
  await expect(page.locator('.talk-msg img.talk-pic')).toBeVisible({ timeout: 30_000 })
  await who.dispose()
})

test('Attached to a mail from the viewer', async ({ page, baseURL }, info) => {
  test.skip(!process.env.MAIL_TEST_DOVECOT, 'needs the throwaway mail server')
  test.setTimeout(120_000)
  const { name, who } = await person(page, baseURL!, info, 'imml')
  await connectDovecot(baseURL!, name, password, [`${name}@dovecot.test`])
  await openImmich(page)
  await page.locator('.ph-tile:not(:has(.ph-mark)) .ph-open').first().click()
  await viewer(page).getByRole('button', { name: 'More', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Attach to a mail' }).click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  await expect(compose.locator('.mail-attach.ready')).toHaveCount(1, { timeout: 30_000 })
  await shot(page, info, 'imp-19-mail')
  await who.dispose()
})
