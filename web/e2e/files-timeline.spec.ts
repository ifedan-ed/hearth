// Files' Timeline view and Immich (Maintainer, 2026-12-04): the view beside
// List and Grid for a folder and its subfolders (and all of Files), the
// scrubber, the viewer with a video, Edit with Replace (undone from the
// toast) or Save as copy; archive and hide, and Hidden behind a fresh
// confirmation (a passkey or the password); then a person's own Immich, connected in
// Settings with its key to the stand-in Immich (scripts/standin-immich, a
// made-up library), its photos picked in Notes and Talk, and Send to
// Immich on a picture in Files and Photos. At desktop and phone
// width and on an iPhone (WebKit), with screenshots of each screen.
// Every picture is made up (scripts/photogen samples, the stand-in's
// drawings).
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, chooseView, gotoSettings, isPhone, makeUser, password, shot, shotThemes, signIn, signedIn, unique } from './helpers'
import { connectDovecot, openMail } from './mail'
import { client } from './selection-setup'
import { person, plus } from './talkpair'

let samples = ''
test.beforeAll(() => {
  // Beside the test server's own folder (.work/e2e), never /tmp.
  const root = join(process.cwd(), '..', '.work', 'e2e')
  mkdirSync(root, { recursive: true })
  samples = mkdtempSync(join(root, 'timeline-'))
  execFileSync('go', ['run', './scripts/photogen', 'samples', samples, '16'], { cwd: '..', stdio: 'inherit' })
})
test.afterAll(() => rmSync(samples, { recursive: true, force: true }))

// The stand-in Immich's key (internal/immichlive/standin).
const IMMICH_KEY = 'standin-immich-key'

const enc = encodeURIComponent

// waitTiles waits until n tiles show their grid pictures.
async function waitTiles(page: Page, n: number) {
  await expect.poll(async () => page.locator('.ph-tile img.in').count(), { timeout: 60_000 }).toBeGreaterThanOrEqual(n)
}

// noSideways: nothing makes the page scroll sideways (AGENTS.md, Phones).
async function noSideways(page: Page) {
  const wide = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  expect(wide).toBeLessThanOrEqual(0)
}

// withPhotos makes a person with the samples in /Holiday and one more
// picture elsewhere (/Other), and waits until the index has them.
async function withPhotos(baseURL: string, info: TestInfo, tag: string) {
  const name = unique(info, tag)
  await makeUser(baseURL, name)
  const c = await client(baseURL, name)
  const files = readdirSync(samples)
  for (const f of ['/Holiday', '/Other']) await c.call('POST', '/files/folder', { path: f })
  for (const f of files) await c.put(`/api/v1/files/content?path=${enc('/Holiday/' + f)}`, readFileSync(join(samples, f)))
  await c.put(`/api/v1/files/content?path=${enc('/Other/elsewhere.jpg')}`, readFileSync(join(samples, 'IMG_0001.JPG')))
  // A Live Photo's video and a RAW sit under their pictures: one tile each.
  const shown = files.filter((f) => !/LIVE_0001\.MOV$|DSC_0001\.NEF$/.test(f)).length
  await expect.poll(async () => (await c.call('GET', `/photos/timeline?folder=${enc('/Holiday')}`)).count, { timeout: 90_000 }).toBe(shown)
  await c.dispose()
  return { name, shown, video: files.some((f) => f.endsWith('.MP4')) }
}

test('Files timeline: the view, the scrubber, a video, Edit with Replace or a copy', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const { name, shown, video } = await withPhotos(baseURL!, info, 'ftl')
  const who = await api(baseURL!, name, password)
  // The whole of Files holds one more than the folder.
  expect((await who.call('GET', '/photos/timeline?folder=/')).count).toBe(shown + 1)
  await signIn(page, name, password)
  await signedIn(page)

  // The folder in Files, then its Timeline view.
  await page.goto('/files/all/Holiday')
  await expect(page.getByRole('grid', { name: 'Files' })).toBeVisible()
  await shot(page, info, 'ftl-1-list')
  await chooseView(page, 'Timeline')
  await waitTiles(page, Math.min(shown, 8))
  await expect(page.getByRole('heading', { level: 3 }).first()).toBeVisible()
  await noSideways(page)
  await shot(page, info, 'ftl-2-timeline')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'ftl-3-timeline-dark')
  await page.emulateMedia({ colorScheme: 'light' })

  // Timeline is this folder's: Files itself (the menu's Files) opens in
  // the list, with List the view shown as on (Maintainer, 2026-12-08: Files
  // opened as a Timeline after one folder had been shown so).
  await page.goto('/files')
  await expect(page.getByRole('grid', { name: 'Files' })).toBeVisible()
  await expect(page.locator('.ph-tile')).toHaveCount(0)
  if (!isPhone(info)) {
    const views = page.getByRole('group', { name: 'View' })
    await expect(views.getByRole('button', { name: 'List', exact: true })).toHaveAttribute('aria-pressed', 'true')
    await expect(views.getByRole('button', { name: 'Timeline', exact: true })).toHaveAttribute('aria-pressed', 'false')
    await shot(page, info, 'ftl-1b-views')
  }
  // The Photos entry opens the timeline of all of Files, for that visit
  // only. The address keeps the view, so a reload (or a tab the browser
  // dropped) is still the Timeline (review 2026-12-15, U1); choosing
  // List takes it out, and Files from the menu afterwards is the list.
  await page.goto('/photos')
  await expect(page).toHaveURL(/\/files\?view=timeline$/)
  await waitTiles(page, Math.min(shown + 1, 8))
  await expect.poll(async () => page.locator('.ph-tile').count()).toBe(shown + 1)
  await page.reload()
  await waitTiles(page, Math.min(shown + 1, 8))
  await expect.poll(async () => page.locator('.ph-tile').count()).toBe(shown + 1)
  await shotThemes(page, info, 'ftl-1c-photos-reloaded')
  await page.goto('/files')
  await expect(page.getByRole('grid', { name: 'Files' })).toBeVisible()
  await expect(page.locator('.ph-tile')).toHaveCount(0)
  await page.goto('/photos')
  await waitTiles(page, Math.min(shown + 1, 8))
  await chooseView(page, 'List')
  await expect(page).toHaveURL(/\/files$/)
  await page.reload()
  await expect(page.getByRole('grid', { name: 'Files' })).toBeVisible()
  await expect(page.locator('.ph-tile')).toHaveCount(0)
  // The folder chosen as a Timeline stays one.
  await page.goto('/files/all/Holiday')
  await waitTiles(page, 4)

  // The scrubber names the month under the pointer (desktop).
  if (!isPhone(info)) {
    const scrub = page.getByRole('scrollbar', { name: 'Scrub through the timeline' })
    const box = (await scrub.boundingBox())!
    await page.mouse.move(box.x + box.width / 2, box.y + box.height * 0.6)
    await expect(page.locator('.ph-scrub-label')).toHaveText(/\w+ \d{4}/)
    await shot(page, info, 'ftl-4-scrubber')
    await page.mouse.move(box.x - 300, box.y + 50)
  }

  // A video plays in the viewer.
  const viewer = page.getByRole('dialog', { name: 'Photo' })
  if (video) {
    await page.locator('.ph-tile:has(.ph-duration) .ph-open').first().click()
    await expect(viewer.locator('video.ph-video')).toBeVisible()
    await expect.poll(() => viewer.locator('video.ph-video').evaluate((v: HTMLVideoElement) => v.readyState), { timeout: 20_000 }).toBeGreaterThanOrEqual(2)
    await shot(page, info, 'ftl-5-video')
    await viewer.getByRole('button', { name: 'Back' }).click()
    await expect(viewer).toBeHidden()
  }

  // A picture: its details, then Edit.
  await page.locator('.ph-tile:not(:has(.ph-duration)):not(:has(.ph-live)):not(:has(.ph-raw)) .ph-open').first().click()
  await expect(viewer.locator('img.ph-high.in')).toBeVisible()
  await shot(page, info, 'ftl-6-viewer')
  const boot = await (await page.request.get('/api/v1/auth/me')).json()
  if (!boot.pictures) {
    test.info().annotations.push({ type: 'note', description: 'no picture engine on this test server: Edit not tried' })
    return
  }
  const fileName = (await viewer.locator('.ph-viewer-title small').textContent())!
  await viewer.getByRole('button', { name: 'More', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
  const ed = page.getByRole('dialog', { name: `Edit ${fileName}` })
  await expect(ed.locator('canvas.ed-canvas')).toBeVisible()
  await ed.getByRole('button', { name: 'Turn right' }).click()
  await ed.getByRole('slider', { name: 'Straighten' }).fill('6')
  await shot(page, info, 'ftl-7-editor')
  // Save asks: Replace or Save as copy.
  await ed.getByRole('button', { name: 'Save', exact: true }).click()
  const ask = page.getByRole('dialog', { name: 'Save' })
  await expect(ask.getByRole('button', { name: 'Replace' })).toBeVisible()
  await expect(ask.getByRole('button', { name: 'Save as copy' })).toBeVisible()
  await shot(page, info, 'ftl-8-save-asks')
  // A copy: a new file beside it.
  await ask.getByRole('button', { name: 'Save as copy' }).click()
  const copyName = fileName.replace(/\.JPG$/i, ' (edited).jpg')
  const saveAs = page.getByRole('dialog', { name: 'Save as copy' })
  await expect(saveAs.getByLabel('Name')).toHaveValue(copyName)
  await saveAs.getByRole('button', { name: 'Save' }).click()
  await expect(ed).toHaveCount(0, { timeout: 30_000 })
  await expect.poll(async () => (await who.call('GET', `/files/stat?path=${enc('/Holiday/' + copyName)}`)).name, { timeout: 10_000 }).toBe(copyName)
  // The viewer now shows the copy (taken at the same time, the newer
  // file first), as Google Photos does after saving a copy.
  await expect(viewer.locator('.ph-viewer-title small')).toHaveText(copyName)
  // Replace, on the copy: the picture before is kept as a version; Undo
  // puts it back.
  await viewer.getByRole('button', { name: 'Edit' }).click()
  const ed2 = page.getByRole('dialog', { name: `Edit ${copyName}` })
  await ed2.getByRole('tab', { name: 'Adjust' }).click()
  await ed2.getByRole('slider', { name: 'Exposure', exact: true }).fill('40')
  await ed2.getByRole('button', { name: 'Save', exact: true }).click()
  await ask.getByRole('button', { name: 'Replace' }).click()
  await expect(ed2).toHaveCount(0, { timeout: 30_000 })
  const path = `/Holiday/${copyName}`
  const before = await who.call('GET', `/files/versions?path=${enc(path)}`)
  expect(before.versions.length).toBe(1)
  const toast = page.getByRole('status').filter({ hasText: 'Replaced' })
  await expect(toast).toBeVisible()
  await shot(page, info, 'ftl-9-replaced')
  const edited = (await who.call('GET', `/files/stat?path=${enc(path)}`)).etag
  await toast.getByRole('button', { name: 'Undo' }).click()
  await expect(page.getByText('Put back')).toBeVisible()
  await expect.poll(async () => (await who.call('GET', `/files/stat?path=${enc(path)}`)).etag).not.toBe(edited)
  await who.dispose()
})

// barAction runs a selection bar's action: in the bar, or under More
// actions on a narrow screen.
async function barAction(page: Page, label: string) {
  const b = page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: label, exact: true })
  if (await b.isVisible()) return b.click()
  await page.getByRole('button', { name: 'More actions' }).click()
  await page.getByRole('menuitem', { name: label, exact: true }).click()
}

// chooseMode picks All, Archived or Hidden in the timeline's menu.
async function chooseMode(page: Page, from: string, to: string) {
  await page.locator('.ft-mode').filter({ hasText: from }).click()
  await page.getByRole('menuitemcheckbox', { name: to, exact: true }).click()
}

// A day's photos archived (and the archive undone from the toast), the
// Archived view and Unarchive; a photo hidden from the viewer's More, and
// Hidden opened only after confirming it is you once the last
// confirmation is old (CONFIRM_MINUTES is 1 in the test server): with a
// passkey where the browser has a virtual one (Chromium), else with the
// password.
test('Files timeline: archive and hide; Hidden asks to confirm it is you', async ({ page, baseURL, browserName }, info) => {
  test.setTimeout(300_000)
  const { name, shown } = await withPhotos(baseURL!, info, 'fah')
  const passkey = browserName === 'chromium'
  if (passkey) {
    await page.goto('/')
    const cdp = await page.context().newCDPSession(page)
    await cdp.send('WebAuthn.enable')
    await cdp.send('WebAuthn.addVirtualAuthenticator', {
      options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
    })
  }
  await signIn(page, name, password)
  await signedIn(page)
  const confirmedAt = Date.now()
  if (passkey) {
    await gotoSettings(page, 'Two-factor and passkeys')
    await page.getByRole('button', { name: 'Add passkey' }).click()
    await expect(page.getByText('Passkey added')).toBeVisible()
  }
  await page.goto('/files/all/Holiday')
  await chooseView(page, 'Timeline')
  await waitTiles(page, Math.min(shown, 8))
  const tiles = page.locator('.ph-tile')
  await expect.poll(() => tiles.count()).toBe(shown)

  // A day archived, then put back from the toast.
  const day = page.getByRole('button', { name: /^Select / }).first()
  await day.click()
  const n = await page.locator('.ph-tile.selected').count()
  expect(n).toBeGreaterThan(0)
  await shot(page, info, 'fah-1-selected')
  await barAction(page, 'Archive')
  await expect.poll(() => tiles.count()).toBe(shown - n)
  const archived = page.getByRole('status').filter({ hasText: 'archived' })
  await expect(archived).toBeVisible()
  await shot(page, info, 'fah-2-archived')
  await archived.getByRole('button', { name: 'Undo' }).click()
  await expect.poll(() => tiles.count()).toBe(shown)

  // Archived again: the Archived view has them, Unarchive returns them.
  await page.getByRole('button', { name: /^Select / }).first().click()
  await barAction(page, 'Archive')
  await expect.poll(() => tiles.count()).toBe(shown - n)
  await page.locator('.ft-mode').click()
  await expect(page.getByRole('menuitemcheckbox', { name: 'All', exact: true })).toHaveAttribute('aria-checked', 'true')
  await shot(page, info, 'fah-3-menu')
  await page.getByRole('menuitemcheckbox', { name: 'Archived', exact: true }).click()
  await expect.poll(() => tiles.count()).toBe(n)
  await shot(page, info, 'fah-4-archived-view')
  await page.getByRole('button', { name: /^Select / }).first().click()
  await barAction(page, 'Unarchive')
  await expect(page.getByText('Nothing archived')).toBeVisible()
  await chooseMode(page, 'Archived', 'All')
  await expect.poll(() => tiles.count()).toBe(shown)

  // Hide one from the viewer's More.
  const viewer = page.getByRole('dialog', { name: 'Photo' })
  await page.locator('.ph-tile:not(:has(.ph-duration)) .ph-open').first().click()
  await expect(viewer.locator('img.ph-high.in')).toBeVisible()
  await viewer.getByRole('button', { name: 'More' }).click()
  await expect(page.getByRole('menuitem', { name: 'Hide' })).toBeVisible()
  await shot(page, info, 'fah-5-viewer-more')
  await page.getByRole('menuitem', { name: 'Hide' }).click()
  await expect(viewer).toHaveCount(0)
  await expect.poll(() => tiles.count()).toBe(shown - 1)

  // Hidden, once the confirmation is old: it asks first.
  await page.waitForTimeout(Math.max(0, confirmedAt + 62_000 - Date.now()))
  await chooseMode(page, 'All', 'Hidden')
  const prompt = page.getByRole('dialog', { name: 'Confirm your password' })
  await expect(prompt).toBeVisible()
  if (passkey) {
    await expect(prompt.getByRole('button', { name: 'Use a passkey' })).toBeVisible()
    await shot(page, info, 'fah-6-confirm')
    await prompt.getByRole('button', { name: 'Use a passkey' }).click()
  } else {
    await shot(page, info, 'fah-6-confirm')
    await prompt.getByLabel('Password').fill(password)
    await prompt.getByRole('button', { name: 'Confirm' }).click()
  }
  await expect(prompt).toHaveCount(0)
  await expect.poll(() => tiles.count()).toBe(1)
  await shot(page, info, 'fah-7-hidden')
  await page.getByRole('button', { name: /^Select / }).first().click()
  await barAction(page, 'Unhide')
  await expect(page.getByText('Nothing hidden')).toBeVisible()
  await chooseMode(page, 'Hidden', 'All')
  await expect.poll(() => tiles.count()).toBe(shown)
  await noSideways(page)
})

test('Immich: connect in Settings, pick in Notes and Talk, send from Files', async ({ browser, page, baseURL }, info) => {
  test.setTimeout(240_000)
  const { name } = await withPhotos(baseURL!, info, 'fim')
  await signIn(page, name, password)
  await signedIn(page)

  // Settings, Immich: the admins' address is filled in (the stand-in's,
  // scripts/e2e-server.sh); the person gives their own key.
  await gotoSettings(page, 'Immich')
  const address = page.getByLabel('Address')
  await expect(address).toHaveValue(/^http:\/\/127\.0\.0\.1:\d+$/)
  await page.getByLabel('API key').fill('wrong-key')
  await page.getByRole('button', { name: 'Connect' }).click()
  await expect(page.getByText('Immich refused the API key')).toBeVisible()
  await page.getByLabel('API key').fill(IMMICH_KEY)
  await shot(page, info, 'fim-1-connect')
  await page.getByRole('button', { name: 'Connect' }).click()
  await expect(page.getByRole('button', { name: 'Disconnect' })).toBeVisible()
  await expect(page.getByText('Sam Example')).toBeVisible()
  await noSideways(page)
  await shot(page, info, 'fim-2-connected')

  // Notes: insert a photo from Immich into a page.
  const who = await api(baseURL!, name, password)
  const nb = await who.call('POST', '/notes/notebooks', { name: 'Trips' })
  await page.goto(`/notes`)
  // The notebooks are in the side list (a closed drawer on a phone).
  await expect(page.getByText('Trips').first()).toBeAttached()
  await who.dispose()
  const toolbar = page.getByRole('toolbar', { name: 'Formatting' })
  const newPage = page.getByRole('button', { name: /New page/ }).filter({ visible: true }).first()
  await expect(toolbar.or(newPage).first()).toBeVisible({ timeout: 15_000 })
  if (!(await toolbar.isVisible())) await newPage.click()
  await expect(toolbar).toBeVisible({ timeout: 15_000 })
  await toolbar.getByRole('button', { name: 'From Immich' }).click()
  const picker = page.getByRole('dialog', { name: 'From Immich' })
  await expect(picker.locator('.im-tile img.in').first()).toBeVisible({ timeout: 20_000 })
  await shot(page, info, 'fim-3-picker')
  await picker.locator('.im-tile').nth(0).click()
  await picker.locator('.im-tile').nth(2).click()
  await expect(picker.getByRole('button', { name: 'Insert 2' })).toBeVisible()
  await shot(page, info, 'fim-4-picker-chosen')
  // Albums and search, as Immich answers them.
  await picker.getByRole('tab', { name: 'Albums' }).click()
  await expect(picker.getByRole('button', { name: /Summer by the sea/ })).toBeVisible()
  await shot(page, info, 'fim-5-albums')
  await picker.getByRole('button', { name: /Summer by the sea/ }).click()
  await expect(picker.locator('.im-tile img.in').first()).toBeVisible({ timeout: 20_000 })
  await picker.getByRole('tab', { name: 'Search' }).click()
  await picker.getByLabel('Search').fill('beach')
  await picker.getByLabel('Search').press('Enter')
  await expect(picker.locator('.im-tile img.in').first()).toBeVisible({ timeout: 20_000 })
  await shot(page, info, 'fim-6-search')
  await picker.getByRole('button', { name: 'Insert 2' }).click()
  await expect(picker).toBeHidden({ timeout: 30_000 })
  await expect(page.locator('.note-sheet img')).toHaveCount(2, { timeout: 30_000 })
  await shot(page, info, 'fim-7-notes-inserted')

  // Favourite and Delete on a chosen photo: Delete asks first, then the
  // photo goes to Immich's trash (the stand-in's library is shared by the
  // projects, so a search result far down is the one taken).
  await toolbar.getByRole('button', { name: 'From Immich' }).click()
  await picker.getByRole('tab', { name: 'Search' }).click()
  await picker.getByLabel('Search').fill('beach')
  await picker.getByLabel('Search').press('Enter')
  const found = picker.locator('.im-tile')
  await expect(found.first()).toBeVisible({ timeout: 20_000 })
  const before = await found.count()
  const tile = found.nth(before - 1)
  await tile.click()
  const fav = picker.getByRole('button', { name: /^(Favourite|Unfavourite)$/ })
  const wasFav = (await fav.textContent())?.includes('Unfavourite') ?? false
  await fav.click()
  await expect(tile.locator('.im-fav')).toHaveCount(wasFav ? 0 : 1)
  await shot(page, info, 'fim-7b-favourite')
  await fav.click()
  await expect(tile.locator('.im-fav')).toHaveCount(wasFav ? 1 : 0)
  await picker.getByRole('button', { name: 'Delete' }).click()
  const confirm = page.getByRole('dialog', { name: 'Delete' })
  await expect(confirm.getByText(/Immich's trash/)).toBeVisible()
  await shot(page, info, 'fim-7c-delete-asks')
  await confirm.getByRole('button', { name: 'Delete' }).click()
  await expect(found).toHaveCount(before - 1)
  await picker.getByRole('button', { name: 'Cancel' }).click()
  await expect(picker).toBeHidden()
  void nb

  // Talk: From Immich in the + menu sends the photo into a chat.
  const other = unique(info, 'fio')
  await makeUser(baseURL!, other, { displayName: 'Ola Other' })
  const ada = await person(browser, info, name)
  await ada.page.goto('/talk')
  await ada.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.page.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = ada.page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Find people').fill(other)
  await dlg.getByRole('option').filter({ hasText: 'Ola Other' }).getByRole('button').click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await plus(ada.page, 'From Immich')
  const tp = ada.page.getByRole('dialog', { name: 'From Immich' })
  await expect(tp.locator('.im-tile img.in').first()).toBeVisible({ timeout: 20_000 })
  await tp.locator('.im-tile').nth(1).click()
  await tp.getByRole('button', { name: 'Send 1' }).click()
  await expect(ada.page.locator('.talk-msg img.talk-pic')).toBeVisible({ timeout: 30_000 })
  await shot(ada.page, info, 'fim-8-talk-sent')
  await ada.ctx.close()

  // Send the same picture from Files and Photos: only one asset.
  await page.goto('/files/all/Other')
  await chooseView(page, 'List')
  const row = page.getByRole('row', { name: /elsewhere\.jpg/ })
  await row.getByRole('button', { name: 'Actions for elsewhere.jpg' }).click()
  await expect(page.getByRole('menuitem', { name: 'Send to Immich' })).toBeVisible()
  await expect(page.getByRole('menuitem', { name: 'Open in Immich' })).toHaveCount(0)
  await shot(page, info, 'fim-9-send-menu')
  await page.getByRole('menuitem', { name: 'Send to Immich' }).click()
  // One stand-in Immich serves the whole run: when another project's run
  // of this test sent the same picture first, Immich already has it.
  await expect(page.getByText(/(Sent to|Already in) Immich/)).toBeVisible()
  await chooseView(page, 'Timeline')
  await page.locator('.ph-open').first().click()
  const photo = page.getByRole('dialog', { name: 'Photo', exact: true })
  await expect(photo.locator('.ph-viewer-title small')).toHaveText('elsewhere.jpg')
  await photo.getByRole('button', { name: 'More', exact: true }).click()
  await expect(page.getByRole('menuitem', { name: 'Open in Immich' })).toHaveCount(0)
  await page.getByRole('menuitem', { name: 'Send to Immich' }).click()
  await expect(page.getByText('Already in Immich', { exact: true })).toBeVisible()
  await photo.getByRole('button', { name: 'Back', exact: true }).click()

  // Disconnect: the pickers no longer offer Immich.
  await gotoSettings(page, 'Immich')
  await page.getByRole('button', { name: 'Disconnect' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Disconnect' }).click()
  await expect(page.getByLabel('API key')).toBeVisible()
})

// Mail: Attach from Immich in the composer adds the photo as an
// attachment, uploaded like any other (the throwaway Dovecot,
// MAIL_TEST_DOVECOT=1; skipped without it).
test('Immich: attach in Mail', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const who = unique(info, 'fml')
  await makeUser(baseURL!, who, { displayName: 'Mo Mail' })
  await connectDovecot(baseURL!, who, password, [`${who}@dovecot.test`])
  const a = await api(baseURL!, who, password)
  const st = await a.call('GET', '/immich')
  await a.call('PUT', '/immich', { url: st.defaultUrl, key: IMMICH_KEY })
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await (isPhone(info) ? page.getByRole('main').getByRole('button', { name: 'New message' }) : page.getByRole('navigation', { name: 'Folders' }).getByRole('button', { name: 'New message' })).click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  await compose.getByRole('button', { name: 'Attach from Immich' }).click()
  const picker = page.getByRole('dialog', { name: 'From Immich' })
  await expect(picker.locator('.im-tile img.in').first()).toBeVisible({ timeout: 20_000 })
  await picker.locator('.im-tile').nth(0).click()
  await picker.getByRole('button', { name: 'Attach 1' }).click()
  await expect(picker).toBeHidden()
  await expect(compose.locator('.mail-attach.ready')).toHaveCount(1, { timeout: 30_000 })
  await shot(page, info, 'fim-10-mail-attached')
})
