// Photos as an app of its own (screens/photos/Photos.tsx; Maintainer,
// 2026-12-28): its place in the launcher and its name, the addresses that
// lead to it, Back, Upload into the Photos folder or a chosen one, a person
// without a picture, and an administrator turning it off. And Files'
// side of it: no Timeline at the top, and New in a folder's Timeline makes
// the file in that folder. Desktop, phone and iPhone (WebKit).
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { adminPassword, api, chooseView, makeUser, password, shot, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

const fixture = (name: string) => join(import.meta.dirname, 'fixtures', name)
const tiles = (page: Page) => page.locator('.ph-tile')
const upload = (page: Page) => page.locator('.ph-upload')

// person makes an account with one picture in each of the folders named.
async function person(page: Page, baseURL: string, info: TestInfo, tag: string, folders: string[]) {
  const name = unique(info, tag)
  await makeUser(baseURL, name)
  const who = await api(baseURL, name, password)
  for (const [i, f] of folders.entries()) {
    await who.call('POST', '/files/folder', { path: f })
    const from = ['sunset.png', 'photo.png'][i % 2]
    await who.raw('PUT', `/files/content?path=${encodeURIComponent(`${f}/${from}`)}`, readFileSync(fixture(from)), 'image/png')
  }
  await expect.poll(async () => (await who.call('GET', '/photos/timeline?folder=/')).count, { timeout: 60_000 }).toBe(folders.length)
  await signIn(page, name, password)
  await signedIn(page)
  return who
}

async function noSideways(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
}

test('Photos in the launcher, the old addresses, and Back', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const who = await person(page, baseURL!, info, 'pap', ['/Photos', '/Trip'])
  await page.goto('/tasks')
  await page.getByRole('button', { name: 'Apps', exact: true }).click()
  const launcher = page.getByRole('dialog', { name: 'Apps' })
  const all = launcher.getByRole('button', { name: 'All apps' })
  if (await all.isVisible()) await all.click()
  await launcher.getByRole('link', { name: 'Photos', exact: true }).first().click()
  await expect(page).toHaveURL(/\/photos$/)
  await expect(tiles(page)).toHaveCount(2)
  await expect(page).toHaveTitle('Photos - Hearth Suite')
  await expect(page.getByRole('heading', { name: 'Photos', level: 1 })).toHaveCount(1)
  // Nothing of Files around it.
  await expect(page.getByRole('button', { name: 'New', exact: true })).toHaveCount(0)
  await expect(page.getByRole('navigation', { name: 'Files' })).toHaveCount(0)
  await noSideways(page)
  await shotThemes(page, info, 'papp-1-photos')
  await page.goBack()
  await expect(page).toHaveURL(/\/tasks$/)

  for (const old of ['/files?view=timeline', '/files/all?view=timeline', '/photos/favourites']) {
    await page.goto('/tasks')
    await page.goto(old)
    await expect(page, old).toHaveURL(/\/photos$/)
    await expect(tiles(page), old).toHaveCount(2)
    await page.goBack()
    await expect(page, `Back from ${old}`).toHaveURL(/\/tasks$/)
  }
  // A photo's old address opens the photo; its Back is the timeline.
  await page.goto('/files?view=timeline&photo=1')
  await expect(page).toHaveURL(/\/photos\?photo=1$/)
  const viewer = page.getByRole('dialog', { name: 'Photo', exact: true })
  await viewer.getByRole('button', { name: 'Back', exact: true }).click()
  await expect(viewer).toHaveCount(0)
  await expect(page).toHaveURL(/\/photos$/)
  expect(policy).toEqual([])
  await who.dispose()
})

test('Upload goes to the Photos folder, or to one chosen', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const who = await person(page, baseURL!, info, 'pau', ['/Photos', '/Trip'])
  const names = async (path: string) => ((await who.call('GET', `/files/list?path=${encodeURIComponent(path)}`)).children as { name: string }[]).map((f) => f.name).sort()
  await page.goto('/photos')
  await expect(tiles(page)).toHaveCount(2)
  await upload(page).click()
  await expect(page.getByRole('menuitem', { name: 'Upload to Files › Photos' })).toBeVisible()
  await shot(page, info, 'papp-2-upload-menu')
  let chooser = page.waitForEvent('filechooser')
  await page.getByRole('menuitem', { name: 'Upload to Files › Photos' }).click()
  expect((await chooser).isMultiple()).toBe(true)
  await (await chooser).setFiles([fixture('bg-light.jpg'), fixture('bg-dark.jpg')])
  await expect(page.getByRole('region', { name: 'Transfers' }).locator('li.done')).toHaveCount(2, { timeout: 30_000 })
  await expect(tiles(page)).toHaveCount(4, { timeout: 60_000 })
  expect(await names('/Photos')).toEqual(['bg-dark.jpg', 'bg-light.jpg', 'sunset.png'])
  await shot(page, info, 'papp-3-uploaded')

  await upload(page).click()
  await page.getByRole('menuitem', { name: 'Choose folder…' }).click()
  const pick = page.getByRole('dialog', { name: 'Upload photos and videos to' })
  await pick.getByRole('button', { name: 'Trip' }).click()
  await expect(pick.getByText('No folders inside')).toBeVisible()
  chooser = page.waitForEvent('filechooser')
  await pick.getByRole('button', { name: 'Choose', exact: true }).click()
  await (await chooser).setFiles(fixture('bg-busy.jpg'))
  await expect(tiles(page)).toHaveCount(5, { timeout: 60_000 })
  expect(await names('/Trip')).toEqual(['bg-busy.jpg', 'photo.png'])
  // A name already there is asked about, as in Files.
  await upload(page).click()
  chooser = page.waitForEvent('filechooser')
  await page.getByRole('menuitem', { name: 'Upload to Files › Photos' }).click()
  await (await chooser).setFiles(fixture('sunset.png'))
  await page.getByRole('dialog', { name: 'sunset.png already exists' }).getByRole('button', { name: 'Skip' }).click()
  expect(await names('/Photos')).toEqual(['bg-dark.jpg', 'bg-light.jpg', 'sunset.png'])

  // The connection drops as the files are chosen: said, and sent on the
  // next try without choosing them again.
  const listing = (u: URL) => u.pathname.endsWith('/files/list')
  await page.route(listing, (r) => r.abort())
  await upload(page).click()
  chooser = page.waitForEvent('filechooser')
  await page.getByRole('menuitem', { name: 'Upload to Files › Photos' }).click()
  await (await chooser).setFiles(fixture('photo.png'))
  await expect(page.getByText('Nothing was uploaded: Hearth could not be reached')).toBeVisible()
  await page.unroute(listing)
  await page.getByRole('button', { name: 'Try again' }).click()
  await expect(tiles(page)).toHaveCount(6, { timeout: 60_000 })
  expect(await names('/Photos')).toContain('photo.png')
  expect(policy).toEqual([])
  await who.dispose()
})

test('No picture and no Photos folder: an empty Photos, whose Upload asks for the folder first', async ({ page, baseURL }, info) => {
  const who = await person(page, baseURL!, info, 'pae', [])
  // A new account may come with the folder (Folders for new accounts).
  await who.call('DELETE', '/files?path=/Photos').catch(() => {})
  await page.goto('/photos')
  await expect(page.getByText('No photos or videos')).toBeVisible()
  await noSideways(page)
  await shotThemes(page, info, 'papp-4-empty')
  await page.locator('.empty').getByRole('button', { name: 'Upload', exact: true }).click()
  const pick = page.getByRole('dialog', { name: 'Upload photos and videos to' })
  await expect(pick).toBeVisible()
  await shot(page, info, 'papp-5-choose-folder')
  const chooser = page.waitForEvent('filechooser')
  await pick.getByRole('button', { name: 'Choose', exact: true }).click()
  await (await chooser).setFiles(fixture('sunset.png'))
  await expect(tiles(page)).toHaveCount(1, { timeout: 60_000 })
  expect((await who.call('GET', '/files/stat?path=/sunset.png')).name).toBe('sunset.png')
  await who.dispose()
})

test("Files: no Timeline at the top; New in a folder's Timeline makes the file in that folder", async ({ page, baseURL }, info) => {
  const who = await person(page, baseURL!, info, 'pan', ['/Trip'])
  // The top was shown as a Timeline before Photos was an app: it is the list.
  await page.evaluate(() => localStorage.setItem('hearth-files-timelines', JSON.stringify([{ id: 0, path: '/' }])))
  await page.goto('/files')
  await expect(page.getByRole('grid', { name: 'Files' })).toBeVisible()
  await expect(tiles(page)).toHaveCount(0)
  await expect(page.locator('.files-views button')).toHaveCount(2)
  const more = page.getByRole('button', { name: 'Folder actions' })
  if (await more.isVisible()) {
    await more.click()
    await expect(page.getByRole('menuitem', { name: 'Timeline' })).toHaveCount(0)
    await page.keyboard.press('Escape')
  }
  await shot(page, info, 'papp-6-files-top')

  await page.goto('/files/all/Trip')
  await chooseView(page, 'Timeline')
  await expect(tiles(page)).toHaveCount(1)
  await expect(page.locator('.ph-tile img.in')).toHaveCount(1, { timeout: 30_000 })
  await expect(upload(page)).toHaveCount(0)
  await shotThemes(page, info, 'papp-7-folder-timeline')
  await page.getByRole('button', { name: 'New', exact: true }).click()
  await page.getByRole('menuitem', { name: 'New text file' }).click()
  const dialog = page.getByRole('dialog', { name: 'New text file' })
  await dialog.getByLabel('Name').fill('Packing')
  await dialog.getByRole('button', { name: 'Create' }).click()
  await expect.poll(async () => ((await who.call('GET', '/files/list?path=/Trip')).children as { name: string }[]).map((f) => f.name)).toContain('Packing.txt')
  await who.dispose()
})

test.describe('turned off by an administrator', () => {
  const turn = async (baseURL: string, on: boolean) => {
    const admin = await api(baseURL, 'admin', adminPassword())
    await admin.call('PUT', '/admin/apps/photos', { on })
    await admin.dispose()
  }
  test.afterEach(({ baseURL }) => turn(baseURL!, true))

  test('Photos is gone, and Files works', async ({ page, baseURL }, info) => {
    const who = await person(page, baseURL!, info, 'paf', ['/Trip'])
    await turn(baseURL!, false)
    await page.goto('/photos')
    await expect(page.getByRole('heading', { name: 'Photos is turned off on this server' })).toBeVisible()
    await page.goto('/files?view=timeline')
    await expect(page.getByRole('grid', { name: 'Files' })).toBeVisible()
    await expect(page.getByRole('link', { name: 'Trip', exact: true })).toBeVisible()
    await page.goto('/files/all/Trip')
    await expect(page.getByRole('link', { name: 'sunset.png', exact: true })).toBeVisible()
    await expect(page.locator('button[aria-label="Timeline"]')).toHaveCount(0)
    await who.dispose()
  })
})
