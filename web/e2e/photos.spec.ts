// Photos (docs/photos.md, step 1): the app in its Media group, the empty
// state, uploading, the timeline and its scrubber, the viewer (details,
// next and previous, zoom, a Live Photo, a video), selection with its
// actions (favourite, archive, hide behind the password, delete and the
// trash), and Photos settings. At desktop and phone width and on an
// iPhone (WebKit), with screenshots of each screen. Every picture is
// made up (scripts/photogen samples).
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readdirSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test, type Page } from '@playwright/test'
import { api, makeUser, nav, openApp, password, shot, signIn, signedIn, unique } from './helpers'

let samples = ''
test.beforeAll(() => {
  // Beside the test server's own folder (.work/e2e), never /tmp.
  const root = join(process.cwd(), '..', '.work', 'e2e')
  mkdirSync(root, { recursive: true })
  samples = mkdtempSync(join(root, 'photos-'))
  execFileSync('go', ['run', './scripts/photogen', 'samples', samples, '24'], { cwd: '..', stdio: 'inherit' })
})
test.afterAll(() => rmSync(samples, { recursive: true, force: true }))

const phoneLike = (name: string) => name !== 'desktop'

// waitTiles waits until n tiles show their grid pictures.
async function waitTiles(page: Page, n: number) {
  await expect.poll(async () => page.locator('.ph-tile img.in').count(), { timeout: 60_000 }).toBeGreaterThanOrEqual(n)
}

// noSideways: nothing makes the page scroll sideways (AGENTS.md, Phones).
async function noSideways(page: Page) {
  const wide = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  expect(wide).toBeLessThanOrEqual(0)
}

test('Photos: upload, timeline, viewer, selection, trash and settings', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const name = unique(info, 'pho')
  await makeUser(baseURL!, name)
  const who = await api(baseURL!, name, password)
  // A Photos folder brings the app into the menu (docs/photos.md 4.15).
  await who.call('POST', '/files/folder', { path: '/Photos' })
  await signIn(page, name, password)
  await signedIn(page)

  // The launcher: Photos under Media in "All apps" (the groups show
  // there, past the first eight apps).
  await page.getByRole('button', { name: 'Apps', exact: true }).click()
  const menu = page.getByRole('navigation', { name: 'All apps' })
  await menu.getByRole('button', { name: 'All apps' }).click()
  await expect(menu.getByText('Media', { exact: true })).toBeVisible()
  await shot(page, info, 'photos-app-menu')
  await menu.getByRole('link', { name: 'Photos' }).click()
  await expect(page).toHaveURL(/\/photos$/)
  await expect(page.getByText('No photos yet')).toBeVisible()
  await shot(page, info, 'photos-empty')

  // Upload the samples through Photos' own button.
  const files = readdirSync(samples).map((f) => join(samples, f))
  await page.locator('input[type=file]').setInputFiles(files)
  await expect(page.getByText(/uploaded/)).toBeVisible({ timeout: 60_000 })
  // The Live Photo's video and the RAW sit under their pictures: one
  // tile each.
  const shown = files.filter((f) => !/LIVE_0001\.MOV$|DSC_0001\.NEF$/.test(f)).length
  await expect.poll(async () => (await who.call('GET', '/photos/timeline')).count, { timeout: 60_000 }).toBe(shown)
  await page.reload()
  await waitTiles(page, Math.min(shown, 10))
  await expect(page.getByRole('heading', { level: 3 }).first()).toBeVisible()
  await noSideways(page)
  await shot(page, info, 'photos-timeline')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'photos-timeline-dark')
  await page.emulateMedia({ colorScheme: 'light' })

  // The scrubber names the month under the pointer (desktop).
  if (!phoneLike(info.project.name)) {
    const scrub = page.getByRole('scrollbar', { name: 'Scrub through the timeline' })
    const box = (await scrub.boundingBox())!
    await page.mouse.move(box.x + box.width / 2, box.y + box.height * 0.6)
    await expect(page.locator('.ph-scrub-label')).toHaveText(/\w+ \d{4}/)
    await shot(page, info, 'photos-scrubber')
    await page.mouse.move(box.x - 300, box.y + 50)
  }

  // The viewer: the newest still photo (the newest of all is the video),
  // its details, the next one.
  const stills = page.locator('.ph-tile:not(:has(.ph-duration)) .ph-open')
  await stills.first().click()
  const viewer = page.getByRole('dialog', { name: 'Photo' })
  await expect(viewer).toBeVisible()
  await expect(viewer.locator('img.ph-high.in')).toBeVisible()
  await shot(page, info, 'photos-viewer')
  await viewer.getByRole('button', { name: 'Details' }).click()
  const details = viewer.getByRole('complementary', { name: 'Details' })
  await expect(details.getByText(/UTC/)).toBeVisible()
  await expect(details.getByRole('link', { name: '/Photos' })).toBeVisible()
  await shot(page, info, 'photos-viewer-details')
  await details.getByRole('button', { name: 'Close details' }).click()
  const firstURL = page.url()
  if (phoneLike(info.project.name)) {
    // A swipe to the left: the next photo.
    const b = (await viewer.locator('.ph-stage').boundingBox())!
    await page.mouse.move(b.x + b.width * 0.8, b.y + b.height / 2)
    await page.mouse.down()
    await page.mouse.move(b.x + b.width * 0.2, b.y + b.height / 2, { steps: 6 })
    await page.mouse.up()
  } else {
    await page.keyboard.press('ArrowRight')
  }
  await expect(page).not.toHaveURL(firstURL)
  // Zoom by double click, back again.
  await viewer.locator('.ph-stage').dblclick()
  await expect(viewer.locator('.ph-picture')).toHaveAttribute('style', /scale\(2\.5\)/)
  await viewer.locator('.ph-stage').dblclick()
  await viewer.getByRole('button', { name: 'Back' }).click()
  await expect(viewer).toBeHidden()

  // The video plays in place.
  await page.locator('.ph-tile:has(.ph-duration) .ph-open').first().click()
  await expect(viewer.locator('video.ph-video')).toBeVisible()
  await shot(page, info, 'photos-viewer-video')
  await viewer.getByRole('button', { name: 'Back' }).click()

  // The Live Photo: its tile is marked; the viewer plays it on press.
  const live = page.locator('.ph-tile', { has: page.locator('.ph-live') })
  await expect(live).toHaveCount(1)
  await live.locator('.ph-open').click()
  await expect(viewer.getByRole('button', { name: 'Play Live Photo' })).toBeVisible()
  await shot(page, info, 'photos-viewer-live')
  await viewer.getByRole('button', { name: 'Back' }).click()

  // Select two photos: favourite them, archive one. The boxes are
  // activated as a screen reader does (their gestures are
  // selection.spec.ts's): on a phone they take no taps until selecting.
  const checks = page.locator('.ph-tile .ph-check input')
  const check = (i: number) => checks.nth(i).dispatchEvent('click')
  const selbar = page.getByRole('toolbar', { name: 'Selection' })
  // act selects photo i and runs an action. A change to the library (the
  // last action's, reaching the timeline a moment later) starts selection
  // again, since its places belong to the old timeline: select again then.
  const act = (i: number, name: string) => expect(async () => {
    if (!(await selbar.isVisible())) await check(i)
    await selbar.getByRole('button', { name }).click({ timeout: 1_000 })
  }).toPass()
  await check(0)
  await check(1)
  await expect(selbar.getByText('2 selected')).toBeVisible()
  await shot(page, info, 'photos-selection')
  await selbar.getByRole('button', { name: 'Add to favourites' }).click()
  await expect(page.locator('.ph-fav')).toHaveCount(2)
  await act(0, 'Archive')
  await expect.poll(async () => (await who.call('GET', '/photos/timeline')).count).toBe(shown - 1)
  await (await nav(page, 'Photos')).getByRole('link', { name: 'Archive' }).click()
  await waitTiles(page, 1)
  await (await nav(page, 'Photos')).getByRole('link', { name: 'Favourites' }).click()
  await waitTiles(page, 1)
  await shot(page, info, 'photos-favourites')

  // Hide one: Hidden asks for the password again.
  await (await nav(page, 'Photos')).getByRole('link', { name: 'Photos', exact: true }).click()
  await waitTiles(page, 3)
  await act(2, 'Hide')
  await expect.poll(async () => (await who.call('GET', '/photos/timeline')).count).toBe(shown - 2)

  // Delete one: it goes to the trash, and comes back.
  await act(0, 'Delete')
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await expect.poll(async () => (await who.call('GET', '/photos/timeline')).count).toBe(shown - 3)
  await (await nav(page, 'Photos')).getByRole('link', { name: 'Trash' }).click()
  const trash = page.getByRole('grid', { name: 'Deleted photos' })
  // One photo, or a pair (a RAW and its JPEG are two files).
  await expect(trash.getByRole('row').first()).toBeVisible()
  await expect(trash.locator('img').first()).toBeVisible()
  await shot(page, info, 'photos-trash')
  // Nothing in the trash opens: a click selects.
  for (const b of await trash.getByRole('row').all()) await b.click()
  await page.getByRole('button', { name: 'Put back' }).click()
  await expect(page.getByText('The trash is empty')).toBeVisible()
  await expect.poll(async () => (await who.call('GET', '/photos/timeline')).count).toBe(shown - 2)

  // Settings: the Photos folder, the library's count, the switches.
  await (await nav(page, 'Photos')).getByRole('link', { name: 'Photos settings' }).click()
  await expect(page.getByText('/Photos', { exact: true })).toBeVisible()
  await expect(page.getByTestId('photos-progress')).toHaveText(/\d+ photos and videos/)
  await expect(page.getByRole('switch', { name: 'Places and map' })).toBeVisible()
  await noSideways(page)
  await shot(page, info, 'photos-settings')
  await page.getByRole('button', { name: 'Add a folder' }).click()
  await expect(page.getByRole('dialog', { name: 'Show a folder in Photos' })).toBeVisible()
  await shot(page, info, 'photos-add-folder')
  await page.getByRole('dialog').getByRole('button', { name: 'Close' }).click()
  await who.dispose()
})

// Hidden needs a recent password (the PhotoFresh rule, tested in Go);
// right after signing in it opens at once.
test('Photos: the hidden view opens after a fresh sign-in', async ({ page, baseURL }, info) => {
  const name = unique(info, 'phh')
  await makeUser(baseURL!, name)
  const who = await api(baseURL!, name, password)
  await who.call('POST', '/files/folder', { path: '/Photos' })
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Photos')
  await expect(page.getByText('No photos yet')).toBeVisible()
  await (await nav(page, 'Photos')).getByRole('link', { name: 'Hidden' }).click()
  await expect(page.getByText('Nothing hidden')).toBeVisible()
  await shot(page, info, 'photos-hidden')
  await who.dispose()
})
