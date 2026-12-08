// Files' views folder by folder, through the changes a folder goes
// through (docs/manual/user/photos.md, "The Timeline view"; files.md):
// List or Grid is kept for every folder, Timeline only for the folder it
// was chosen in, a subfolder included in nothing; choosing List there
// again drops it, and a reload keeps what was chosen. Then the folder is
// renamed, and a new folder takes the old name. Desktop, phone and the
// iPhone (WebKit).
import { expect, test, type Page } from '@playwright/test'
import { api, chooseView, makeUser, shot, password, signIn, signedIn, unique } from './helpers'

test.setTimeout(180_000)

// shown says which view a folder opens in, once its listing is in: the
// Timeline button's pressed state (in the head on a computer, kept in the
// page on a phone, whose menu shows the same views).
async function shown(page: Page, path: string): Promise<'timeline' | 'list or grid'> {
  await page.goto('/files/all' + path)
  await expect(page.getByRole('navigation', { name: 'Folder' })).toContainText(path.split('/').pop()!)
  await page.waitForTimeout(500)
  const pressed = await page.locator('button[aria-label="Timeline"]').first().getAttribute('aria-pressed')
  return pressed === 'true' ? 'timeline' : 'list or grid'
}

test('Timeline stays with its folder through views, reloads, a rename and a new folder of the old name', async ({ page, baseURL }, info) => {
  const who = unique(info, 'fvw')
  await makeUser(baseURL!, who)
  const a = await api(baseURL!, who, password)
  for (const p of ['/Trip', '/Trip/Day1', '/Docs']) await a.call('POST', '/files/folder', { path: p })
  await signIn(page, who, password)
  await signedIn(page)

  await page.goto('/files/all/Trip')
  await chooseView(page, 'Timeline')
  expect(await shown(page, '/Docs')).toBe('list or grid')
  expect(await shown(page, '/Trip/Day1')).toBe('list or grid')
  expect(await shown(page, '/Trip')).toBe('timeline')
  await page.reload()
  expect(await shown(page, '/Trip')).toBe('timeline')

  // Renamed: the folder is the same one.
  await a.call('POST', '/files/move', { from: '/Trip', to: '/Journey' })
  const renamed = await shown(page, '/Journey')
  await shot(page, info, 'files-views-renamed')
  // A new folder under the old name is another folder.
  await a.call('POST', '/files/folder', { path: '/Trip' })
  const newcomer = await shown(page, '/Trip')
  expect(renamed, 'a renamed folder keeps its Timeline').toBe('timeline')
  expect(newcomer, 'a new folder of the old name does not take its Timeline').toBe('list or grid')

  // List chosen there again drops Timeline for good.
  await page.goto('/files/all/Journey')
  await chooseView(page, 'List')
  await page.reload()
  expect(await shown(page, '/Journey')).toBe('list or grid')
  await a.dispose()
})
