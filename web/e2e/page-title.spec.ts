// The browser tab's title (Maintainer, 2026-12-27: it kept the name of a file
// already closed): a file's name while it is open, its folder's under it, the
// app's on a screen with no name of its own, through closing, back and
// forward and a load that fails, with the unread count in front; and in the
// phone apps, whose own bar shows it (lib/title.ts).
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { APP_UA } from './app-mode'
import { api, makeUser, password, signIn, signedIn, unique, uploadFile } from './helpers'
import { makePng } from './png'

async function person(baseURL: string, info: TestInfo) {
  const name = unique(info, 'ttl')
  await makeUser(baseURL, name, { displayName: 'Tia Title' })
  const a = await api(baseURL, name, password)
  await a.call('POST', '/files/folder', { path: '/Trips' })
  await a.call('POST', '/files/folder', { path: '/Trips/Rome' })
  await a.dispose()
  await uploadFile(baseURL, name, '/Trips/Beach.png', makePng())
  await uploadFile(baseURL, name, '/Trips/Castle.png', makePng(64, 64))
  await uploadFile(baseURL, name, '/Trips/Route.md', Buffer.from('# Route'))
  await uploadFile(baseURL, name, '/Trips/Packing.txt', Buffer.from('socks'))
  return { name }
}
const titled = (page: Page, name: string) => expect(page).toHaveTitle(`${name} - Hearth Suite`)
const file = (page: Page, name: string) => page.locator('.files-main').getByRole('link', { name, exact: true })
const close = (page: Page) => page.getByRole('dialog').getByRole('button', { name: 'Close', exact: true }).click()

test('the title is of what is on screen', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const { name } = await person(baseURL!, info)
  await signIn(page, name, password)
  await signedIn(page)
  await titled(page, 'Dashboard')

  await page.goto('/files')
  await titled(page, 'Files')
  await file(page, 'Trips').click()
  await titled(page, 'Trips')

  // Opened over the folder and closed: a text, a picture and the next one.
  await file(page, 'Packing.txt').click()
  await titled(page, 'Packing.txt')
  await close(page)
  await titled(page, 'Trips')
  await file(page, 'Beach.png').click()
  await titled(page, 'Beach.png')
  // The title is there before the picture's viewer, which takes the keys.
  await page.getByRole('dialog').locator('img.pic').waitFor()
  await page.keyboard.press('ArrowRight')
  await titled(page, 'Castle.png')
  await close(page)
  await titled(page, 'Trips')

  // Back and forward.
  await file(page, 'Rome').click()
  await titled(page, 'Rome')
  await page.goBack()
  await titled(page, 'Trips')
  await page.goForward()
  await titled(page, 'Rome')

  // A file with an address of its own, left by the browser's Back.
  await page.goto('/files/recent')
  await titled(page, 'Recent')
  await page.getByRole('link', { name: 'Route.md', exact: true }).click()
  await titled(page, 'Route.md')
  await page.goBack()
  await titled(page, 'Recent')
  await page.goForward()
  await titled(page, 'Route.md')

  // One that does not open: what the screen says, and nothing of it after.
  await page.goto('/files/all/Trips/Gone.txt')
  await expect(page.locator('[data-no-access]')).toBeVisible()
  await expect(page).not.toHaveTitle(/Gone\.txt|Trips/)
  await page.locator('[data-no-access]').getByRole('link', { name: 'Files' }).click()
  await titled(page, 'Files')

  // Screens with no name of their own.
  await page.goto('/calendar')
  await titled(page, 'Calendar')
  await page.goto('/settings/security')
  await expect(page).toHaveTitle(/ - Settings - Hearth Suite$/)
})

test('the unread count stays in front', async ({ page, baseURL }, info) => {
  const { name } = await person(baseURL!, info)
  await page.route('**/api/v1/events', (r) => r.fulfill({ contentType: 'text/event-stream', body: 'event: hello\ndata: {}\n\nevent: mail.unread\ndata: {"total":3}\n\n' }))
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files/all/Trips')
  await expect(page).toHaveTitle('(3) Trips - Hearth Suite')
  await file(page, 'Packing.txt').click()
  await expect(page).toHaveTitle('(3) Packing.txt - Hearth Suite')
  await close(page)
  await expect(page).toHaveTitle('(3) Trips - Hearth Suite')
})

test.describe('in the phone apps', () => {
  test.use({ userAgent: APP_UA })

  test('the title ends as the apps know it', async ({ page, baseURL }, info) => {
    const { name } = await person(baseURL!, info)
    await signIn(page, name, password)
    await expect(page).toHaveTitle('Dashboard - Hearth')
    await page.goto('/files/all/Trips')
    await expect(page).toHaveTitle('Trips - Hearth')
    await file(page, 'Packing.txt').click()
    await expect(page).toHaveTitle('Packing.txt - Hearth')
    await close(page)
    await expect(page).toHaveTitle('Trips - Hearth')
  })
})
