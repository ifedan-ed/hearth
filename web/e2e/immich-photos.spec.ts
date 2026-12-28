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
  await page.goto('/photos')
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
  // What Hearth sends Immich comes from Files: Upload is on its own side only.
  await expect(page.getByRole('button', { name: 'Upload', exact: true }).first()).toBeVisible()
  await side(page, 'Immich').click()
  await drawn(page, 6)
  await expect(page.getByRole('button', { name: 'Upload', exact: true })).toHaveCount(0)
  await side(page, 'Hearth').click()
  // A folder's timeline is the folder's: no switch there.
  await who.call('POST', '/files/folder', { path: '/Trip' })
  await page.goto('/files/all/Trip?view=timeline')
  await expect(page.locator('.ft-mode')).toBeVisible()
  await expect(page.getByRole('tablist', { name: 'Photos from' })).toHaveCount(0)
  expect(policy).toEqual([])
  await who.dispose()
})

// holdMonths keeps every month's answer back until arrive(bucket), as a slow
// Immich does, and makes its pictures narrow, so that the month is laid
// out quite differently from the guess that stood for it. The last month
// has only a few, so that the timeline's end shows the one above it too.
const LAST = 12
async function holdMonths(page: Page) {
  const free = new Map<string, { promise: Promise<void>; open: () => void }>()
  const door = (bucket: string) => {
    let d = free.get(bucket)
    if (!d) {
      let open = () => {}
      const promise = new Promise<void>((done) => { open = done })
      free.set(bucket, d = { promise, open })
    }
    return d
  }
  let last = ''
  await page.route(/immich\/timeline/, async (route) => {
    const answer = await route.fetch()
    const all = await answer.json()
    last = all.months.at(-1).bucket
    all.months.at(-1).count = LAST
    await route.fulfill({ response: answer, json: all })
  })
  await page.route(/immich\/month\?bucket=/, async (route) => {
    const answer = await route.fetch()
    const bucket = new URL(route.request().url()).searchParams.get('bucket')!
    const month: Record<string, unknown[]> = await answer.json()
    month.ratios = month.ratios.map(() => 0.5)
    if (bucket === last) for (const k in month) if (Array.isArray(month[k])) month[k] = month[k].slice(0, LAST)
    await door(bucket).promise
    await route.fulfill({ response: answer, json: month })
  })
  return (bucket: string) => door(bucket).open()
}

// headings are the months in the page, and where they are below the top of
// the photos; bucketOf is a month's name as Immich's bucket.
const headings = (page: Page) => page.locator('.ph-day').evaluateAll((all) => all.map((e) => ({
  month: e.querySelector('h3')!.textContent ?? '',
  y: e.getBoundingClientRect().top - e.closest('.ph-scroll')!.getBoundingClientRect().top,
})))
const bucketOf = (month: string) => new Date(month + ' 1 UTC').toISOString().slice(0, 10)

// placed is the first photo on screen that is drawn with its picture (or
// photo i): its place in the timeline and on the screen, read at once.
const placed = (page: Page, i?: string) => page.evaluate((i) => {
  const box = document.querySelector('.ph-scroll')!.getBoundingClientRect()
  const tile = i ? document.querySelector(`.ph-tile[data-index="${i}"]`)
    : [...document.querySelectorAll('.ph-tile:has(img.in)')].find((t) => t.getBoundingClientRect().top >= box.top && t.getBoundingClientRect().bottom <= box.bottom)
  return tile ? { i: tile.getAttribute('data-index')!, y: tile.getBoundingClientRect().top } : null
}, i)

// frames lets the page draw what the last thing done to it brought about:
// a scroll is told of in the next frame, and drawn in the one after.
const frames = (page: Page) => page.evaluate(() => new Promise<void>((done) => {
  let n = 4
  const next = () => (n-- ? requestAnimationFrame(next) : done())
  next()
}))

async function stays(page: Page, was: { i: string; y: number }, what: string) {
  await frames(page)
  const now = await placed(page, was.i)
  expect(now, `${what}: photo ${was.i} is still in the page`).not.toBeNull()
  expect(Math.abs(now!.y - was.y), what).toBeLessThan(3)
}

test('The photos on screen stay where they are as months arrive, and as the scrubber is let go', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const { who } = await person(page, baseURL!, info, 'imst')
  const arrive = await holdMonths(page)
  await openImmich(page)
  const scroller = page.locator('.ph-scroll')
  const onScreen = async () => {
    await expect.poll(() => placed(page)).not.toBeNull()
    return (await placed(page))!
  }

  // Where two months meet: the lower one's photos come first, then the
  // upper one's, of which only the end is on screen.
  await scroller.evaluate((e) => { e.scrollTop = e.scrollHeight / 3 })
  await expect.poll(async () => {
    await frames(page)
    const height = await scroller.evaluate((e) => e.clientHeight)
    const y = (await headings(page)).find((h) => h.y > 0)?.y
    // Down a screen until a heading is in the page, then to it.
    await scroller.evaluate((e, by) => { e.scrollTop += by }, y === undefined ? height : Math.round(y - height / 2))
    return y !== undefined && Math.abs(y - height / 2) < 2
  }, { timeout: 60_000, intervals: [0] }).toBe(true)
  const meet = async () => {
    const all = await headings(page)
    expect(all.length).toBeGreaterThan(1)
    return all.slice(-2).map((h) => bucketOf(h.month))
  }
  const [upper, lower] = await meet()
  arrive(lower)
  let was = await onScreen()
  arrive(upper)
  const tilesAbove = (i: string) => page.locator('.ph-tile:has(img)').evaluateAll((all, i) => all.filter((t) => Number(t.getAttribute('data-index')) < i).length, Number(i))
  await expect.poll(() => tilesAbove(was.i)).toBeGreaterThan(0)
  await stays(page, was, 'the month above arrived')
  await shot(page, info, 'imp-3a-months-meet')

  // The same at the timeline's end, which comes up as the month above the
  // last turns out shorter.
  await scroller.evaluate((e) => { e.scrollTop = e.scrollHeight })
  await frames(page)
  const [before, last] = await meet()
  arrive(last)
  was = await onScreen()
  arrive(before)
  await expect.poll(() => tilesAbove(was.i)).toBeGreaterThan(0)
  await stays(page, was, 'the month above the last arrived')

  // The scrubber held still until its month is there, then let go.
  const box = (await page.getByRole('scrollbar', { name: 'Scrub through the timeline' }).boundingBox())!
  const press = async (part: number) => {
    await page.mouse.move(box.x + box.width / 2, box.y + box.height * part)
    await page.mouse.down()
    await frames(page)
    const month = await page.locator('.ph-scrub-label').textContent()
    arrive(bucketOf(month ?? ''))
    return onScreen()
  }
  was = await press(0.5)
  await page.mouse.up()
  await stays(page, was, 'the scrubber was let go')
  // Taken over by the system, as by its back gesture: no jump to the top.
  was = await press(0.7)
  await page.getByRole('scrollbar', { name: 'Scrub through the timeline' }).dispatchEvent('pointercancel', { clientX: 0, clientY: 0 })
  await stays(page, was, 'the drag was taken over')
  await page.mouse.up()
  await stays(page, was, 'the finger left after it')
  await page.unrouteAll({ behavior: 'ignoreErrors' })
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
  await page.goto('/photos?im=search')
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
