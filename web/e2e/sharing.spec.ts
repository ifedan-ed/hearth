// The Sharing section of a file's details: share a folder with a person,
// change their role (Can view, Can edit; under More, May share on), see
// who has access and why (on the folder and on a file inside it), make a
// link with a password, an expiry and as an upload drop, see the people
// and globe marks in the list, the Shared view's three tabs as both
// sides, copy the internal link and follow it as the recipient; a share
// is in the recipient's files at once, unless they add shares by hand
// (Settings, Files). Fails on any Content Security Policy or Trusted
// Types violation.
import { expect, request, test } from '@playwright/test'
import { api, gotoSettings, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test('sharing a folder', async ({ page, browser, baseURL }, info) => {
  const owner = unique(info, 'sho')
  const friend = unique(info, 'shf')
  await makeUser(baseURL!, owner, { displayName: 'Sharon Sharer' })
  await makeUser(baseURL!, friend, { displayName: 'Felix Friend' })
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: owner, password } })).json()).csrf as string
  await ctx.post('/api/v1/files/folder', { data: { path: '/Holiday' }, headers: { 'X-CSRF-Token': csrf } })
  await ctx.put('/api/v1/files/content?path=%2FHoliday%2Fplan.txt', { data: 'beach', headers: { 'X-CSRF-Token': csrf } })
  await ctx.dispose()

  const bad = watchPolicy(page)
  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto('/files')
  await page.getByRole('button', { name: 'Actions for Holiday' }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const details = page.getByRole('complementary', { name: 'Details' })
  // Sharing is open when the pane opens.
  const sharing = details.getByRole('region', { name: 'Sharing' })
  await expect(sharing).toBeVisible()
  await expect(sharing.getByRole('list', { name: 'People with access' }).getByText('Sharon Sharer')).toBeVisible()
  // By username: earlier runs left other people called Felix Friend.
  await sharing.getByRole('combobox').fill(friend)
  await sharing.getByRole('option', { name: new RegExp(friend) }).click()
  await expect(sharing.getByRole('listitem').filter({ hasText: 'Felix Friend' })).toBeVisible()
  const rights = sharing.getByLabel('Role of Felix Friend')
  await expect(rights).toHaveValue('view')
  await expect(rights.locator('option')).toHaveText(['Can view', 'Can edit'])
  await rights.selectOption('edit')
  await expect(rights).toHaveValue('edit')
  const felixRow = sharing.getByRole('listitem').filter({ hasText: 'Felix Friend' })
  await expect(felixRow).toContainText('Shared by you')
  // No single rights any more: under More, only whether they may share on.
  await sharing.getByRole('button', { name: 'More for Felix Friend' }).click()
  await expect(sharing.getByLabel('Edit', { exact: true })).toHaveCount(0)
  await sharing.getByLabel('May share on').check()
  await expect(sharing.getByLabel('May share on')).toBeChecked()
  // The folder is marked shared with people in its list.
  // (By its class: on a phone the details sheet keeps the list from the
  // accessibility tree while it is open.)
  await expect(page.locator('.frow', { hasText: 'Holiday' }).locator('.share-mark[aria-label="Shared"]').first()).toBeAttached()

  await sharing.getByRole('button', { name: 'Create link', exact: true }).click()
  const link = sharing.getByRole('article', { name: 'Link' })
  await expect(link.getByLabel('Link address')).toContainText('/s/')
  await link.getByRole('button', { name: 'Add' }).click()
  await link.getByLabel('New link password').fill('summer')
  await link.getByRole('button', { name: 'Set' }).click()
  await expect(link.getByText('On', { exact: true })).toBeVisible()
  const soon = new Date(Date.now() + 7 * 864e5).toISOString().slice(0, 10)
  await link.getByLabel('Expiry date').fill(soon)
  await link.getByLabel('Link access').selectOption('upload')
  await expect(link.getByLabel('Link access')).toHaveValue('upload')
  await shot(page, info, '87-sharing')

  // What the server holds now.
  const check = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
  await check.post('/api/v1/auth/signin', { data: { login: owner, password } })
  const held = (await (await check.get('/api/v1/shares?path=%2FHoliday')).json()).shares as { type: string; permissions: number; expiresAt?: string; hasPassword: boolean }[]
  expect(held.find((x) => x.type === 'user')!.permissions).toBe(1 | 2 | 4 | 8 | 16)
  const l = held.find((x) => x.type === 'link')!
  expect([l.permissions, l.hasPassword, new Date(l.expiresAt!).toISOString().slice(0, 10)]).toEqual([4, true, soon])
  // The field shows the day chosen, after the server's answer too (it
  // once showed the day after: the server writes its own offset).
  await expect(link.getByLabel('Expiry date')).toHaveValue(soon)
  await check.dispose()

  // With a link the folder is marked as reachable by anyone.
  await expect(page.locator('.frow', { hasText: 'Holiday' }).locator('.share-mark.public').first()).toBeAttached()

  // A file inside: who has access and why, all through the folder.
  await page.goto('/files/all/Holiday')
  await page.getByRole('button', { name: 'Actions for plan.txt' }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const inner = details.getByRole('region', { name: 'Sharing' }).getByRole('list', { name: 'People with access' })
  await expect(inner.getByRole('listitem').first()).toContainText('Sharon Sharer')
  await expect(inner.getByRole('listitem').first()).toContainText('Owner')
  await expect(inner.getByRole('listitem').filter({ hasText: 'Felix Friend' })).toContainText('Through Holiday')
  await expect(inner.getByRole('listitem').filter({ hasText: 'Felix Friend' })).toContainText('Can edit')
  await expect(inner.getByRole('listitem').filter({ hasText: 'Upload only' })).toContainText('Through Holiday')
  await shot(page, info, 'sharing-why')

  // Shared, By you and Links, as the owner.
  await page.goto('/files/shared/by-you')
  await expect(page.getByRole('link', { name: 'By you' })).toHaveAttribute('aria-current', 'page')
  await expect(page.getByRole('list', { name: 'Shared by you' }).getByRole('listitem').filter({ hasText: 'Holiday' })).toContainText('Felix Friend · Can edit')
  await shot(page, info, 'shared-by-you')
  await page.getByRole('link', { name: 'Links', exact: true }).click()
  await expect(page.getByRole('list', { name: 'Links' }).getByRole('listitem').filter({ hasText: 'Holiday' })).toContainText('Upload only')
  await shot(page, info, 'shared-links')
  await page.goto('/files')
  await page.getByRole('button', { name: 'Actions for Holiday' }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()

  // The internal link, followed by Felix, opens the folder's details.
  const internal = (await sharing.getByLabel('Internal link').textContent())!
  expect(internal).toMatch(/\/files\/id\/\d+$/)

  // Felix: in his files at once, as in Nextcloud, and listed under
  // Shared with its place, nothing to add.
  const other = await browser.newContext()
  const fp = await other.newPage()
  await signIn(fp, friend, password)
  await signedIn(fp)
  await fp.goto('/files')
  await expect(fp.locator('.frow', { hasText: 'Holiday' }).first()).toBeVisible()
  await fp.goto('/files/shared')
  const withYou = fp.getByRole('list', { name: 'Shared with you' }).getByRole('listitem').filter({ hasText: 'Holiday' })
  await expect(withYou).toContainText('Sharon Sharer · Can edit')
  await expect(withYou.getByRole('button', { name: 'Add to My files' })).toHaveCount(0)
  await shot(fp, info, 'shared-with-you')
  await withYou.getByRole('button', { name: 'Holiday' }).click()
  await expect(fp).toHaveURL(/\/files\/all\/Holiday/)
  await fp.goto('/files')
  await expect(fp.locator('.frow', { hasText: 'Holiday' }).first()).toBeVisible()
  await fp.goto(new URL(internal).pathname)
  const fd = fp.getByRole('complementary', { name: 'Details' })
  await expect(fd.getByRole('heading', { name: 'Holiday' })).toBeVisible()
  // Felix sees the owner and his own access, never the owner's link.
  const fl = fd.getByRole('region', { name: 'Sharing' }).getByRole('list', { name: 'People with access' })
  await expect(fl.getByRole('listitem').first()).toContainText('Sharon Sharer')
  await expect(fl.getByRole('listitem').first()).toContainText('Owner')
  await expect(fl.getByRole('listitem').filter({ hasText: 'Felix Friend' })).toContainText('Shared by Sharon Sharer')
  await expect(fl.getByRole('listitem').filter({ hasText: 'Upload only' })).toHaveCount(0)
  await other.close()

  // Stop sharing with Felix.
  await sharing.getByRole('button', { name: 'Stop sharing with Felix Friend' }).click()
  await expect(sharing.getByRole('listitem').filter({ hasText: 'Felix Friend' })).toHaveCount(0)
  expect(bad).toEqual([])
})

// Settings, Files: a person who adds shares by hand finds a new share
// under Shared only, adds it there, and it is in their files; switched
// back, the next share is in their files at once.
test('adding shares by hand', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'sbo')
  const friend = unique(info, 'sbf')
  await makeUser(baseURL!, owner, { displayName: 'Hana Owner' })
  const them = await makeUser(baseURL!, friend, { displayName: 'Ike Hand' })
  const o = await api(baseURL!, owner, password)
  await o.call('POST', '/files/folder', { path: '/Waiting' })
  await o.call('POST', '/files/folder', { path: '/Straight' })

  const bad = watchPolicy(page)
  await signIn(page, friend, password)
  await signedIn(page)
  await gotoSettings(page, 'Files')
  const auto = page.getByRole('switch', { name: 'Add shares to My files automatically' })
  await expect(auto).toHaveAttribute('aria-checked', 'true')
  await auto.click()
  await expect(auto).toHaveAttribute('aria-checked', 'false')
  await expect(page.getByText('Saved').first()).toBeVisible()
  await shot(page, info, 'files-settings-shares')

  await o.call('POST', '/shares', { path: '/Waiting', type: 'user', withId: them.id, permissions: 1 })
  await page.goto('/files')
  await expect(page.getByRole('grid', { name: 'Files' }).or(page.getByText('Empty folder'))).toBeVisible()
  await expect(page.locator('.frow', { hasText: 'Waiting' })).toHaveCount(0)
  await page.goto('/files/shared')
  const row = page.getByRole('list', { name: 'Shared with you' }).getByRole('listitem').filter({ hasText: 'Waiting' })
  // Who and what role are read whole, and Add to My files stands clear of
  // them (on a phone it goes under the text): never cut off or overlapped.
  const sub = row.locator('.shared-sub')
  await expect(sub).toHaveText(/Hana Owner · Can view/)
  expect(await sub.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true)
  const add = row.getByRole('button', { name: 'Add to My files' })
  const [t, b] = [(await row.locator('.shared-text').boundingBox())!, (await add.boundingBox())!]
  const apart = b.y >= t.y + t.height || b.x >= t.x + t.width
  expect(apart, `button ${JSON.stringify(b)} over the text ${JSON.stringify(t)}`).toBe(true)
  if (isPhone(info)) {
    expect(b.y).toBeGreaterThanOrEqual(t.y + t.height)
    expect(b.height).toBeGreaterThanOrEqual(44)
  }
  await shot(page, info, 'shared-with-you-waiting')
  // In the report too, so the row is looked at from any run (GitHub keeps
  // no screenshots of passing tests otherwise).
  await info.attach('shared-with-you-waiting', { path: `screenshots/${info.project.name}/shared-with-you-waiting.png`, contentType: 'image/png' })
  await row.getByRole('button', { name: 'Add to My files' }).click()
  await expect(row.getByRole('button', { name: 'Add to My files' })).toHaveCount(0)
  await page.goto('/files')
  await expect(page.locator('.frow', { hasText: 'Waiting' }).first()).toBeVisible()

  // Back to the default: the next share is there at once.
  await gotoSettings(page, 'Files')
  await auto.click()
  await expect(auto).toHaveAttribute('aria-checked', 'true')
  await o.call('POST', '/shares', { path: '/Straight', type: 'user', withId: them.id, permissions: 1 })
  await page.goto('/files')
  await expect(page.locator('.frow', { hasText: 'Straight' }).first()).toBeVisible()
  await o.dispose()
  expect(bad).toEqual([])
})
