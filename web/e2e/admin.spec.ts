// Admin: users, groups and the audit log, and that others cannot reach it.
import { expect, test } from '@playwright/test'
import { adminPassword, api, makeUser, nav, openUserMenu, password, shot, signIn, signedIn, unique } from './helpers'

// Each tick sends the whole list of groups: a second made before the first
// was saved took that one away again.
test('two groups ticked quickly are both kept', async ({ page, baseURL }, info) => {
  const a = await api(baseURL!, 'admin', adminPassword())
  const groups = [unique(info, 'Quick one '), unique(info, 'Quick two ')]
  for (const name of groups) await a.call('POST', '/admin/groups', { name })
  const name = unique(info, 'quick')
  await makeUser(baseURL!, name)
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/users')
  await page.route('**/api/v1/admin/users/*', async (route) => {
    if (route.request().method() === 'PATCH') await new Promise((r) => setTimeout(r, 700))
    await route.continue()
  })
  await page.getByLabel('Search users').fill(name)
  await page.getByRole('button', { name: new RegExp(name) }).click()
  const dialog = page.getByRole('dialog')
  for (const g of groups) await dialog.getByLabel(g).click()
  for (const g of groups) await expect(dialog.getByLabel(g)).toBeChecked()
  await page.reload()
  await page.getByLabel('Search users').fill(name)
  await page.getByRole('button', { name: new RegExp(name) }).click()
  for (const g of groups) await expect(dialog.getByLabel(g)).toBeChecked()
})

test('admin manages users and groups', async ({ page, baseURL }, info) => {
  const group = unique(info, 'Family ')
  const name = unique(info, 'nu')
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  const card = await openUserMenu(page)
  await shot(page, info, '10-user-menu')
  await card.getByRole('link', { name: 'Administration' }).click()
  await expect(page.getByRole('heading', { name: 'Users', level: 1 })).toBeVisible()
  const section = async (name: string) => (await nav(page, 'Administration')).getByRole('link', { name, exact: true }).click()

  // A group first, then a user in it.
  await section('Groups')
  await page.getByLabel('Group name').fill(group)
  await page.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('button', { name: group })).toBeVisible()
  await shot(page, info, '40-admin-groups')

  await section('Users')
  await page.getByRole('button', { name: 'New user' }).click()
  const dialog = page.getByRole('dialog', { name: 'New user' })
  await dialog.getByLabel('Username').fill(name)
  await dialog.getByLabel('Display name').fill('Nora New')
  await dialog.getByLabel(group).check()
  await shot(page, info, '41-admin-new-user')
  await dialog.getByRole('button', { name: 'Create' }).click()
  const made = page.getByRole('dialog', { name: 'User created' })
  const pw = (await made.getByLabel('Password').textContent())!
  expect(pw.length).toBe(18)
  await made.getByRole('button', { name: 'Done' }).click()
  await shot(page, info, '42-admin-users')

  // Open the user: disable, re-enable, reset the password.
  await page.getByRole('button', { name: /Nora New/ }).click()
  const ud = page.getByRole('dialog', { name: 'Nora New' })
  await shot(page, info, '43-admin-user')
  await ud.getByRole('switch', { name: 'Disabled' }).click()
  await expect(ud.getByRole('switch', { name: 'Disabled' })).toHaveAttribute('aria-checked', 'true')
  await ud.getByRole('switch', { name: 'Disabled' }).click()
  await expect(ud.getByRole('switch', { name: 'Disabled' })).toHaveAttribute('aria-checked', 'false')
  await ud.getByRole('button', { name: 'Reset' }).first().click()
  await ud.getByRole('button', { name: 'Set password' }).click()
  await expect(page.getByText('Password set')).toBeVisible()
  await ud.getByRole('button', { name: 'Close' }).click()

  await section('Audit log')
  await expect(page.getByText('User created').first()).toBeVisible()
  await page.getByRole('tab', { name: 'Admin' }).click()
  await expect(page.getByText('User password reset').first()).toBeVisible()
  await shot(page, info, '44-admin-audit')

  // Delete the user.
  await section('Users')
  await page.getByRole('button', { name: /Nora New/ }).click()
  await page.getByRole('button', { name: 'Delete user' }).click()
  await page.getByRole('dialog', { name: 'Delete user' }).getByRole('button', { name: 'Delete user' }).click()
  await expect(page.getByText('User deleted')).toBeVisible()
  await expect(page.getByRole('button', { name: /Nora New/ })).toHaveCount(0)
})

test('admin is for admins only', async ({ page, baseURL }, info) => {
  const name = unique(info, 'me')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await expect((await openUserMenu(page)).getByRole('link', { name: 'Administration' })).toHaveCount(0)
  await page.goto('/admin/users')
  await expect(page.getByText('Only administrators can open this page')).toBeVisible()
  expect((await page.request.get('/api/v1/admin/users')).status()).toBe(403)
})

test('spaces and quotas', async ({ page, baseURL }, info) => {
  const member = unique(info, 'tfm')
  const u = await makeUser(baseURL!, member, { displayName: 'Tina Folder' })
  const owner = await api(baseURL!, member, password)
  const team = await owner.call('POST', '/teams', { name: unique(info, 'Crew ') })
  await owner.dispose()
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  // Administration, Spaces (team folders became spaces): the team's space
  // with its managers; a quota on its library.
  await page.goto('/admin/spaces')
  const row = page.getByRole('list', { name: 'Spaces' }).getByRole('listitem').filter({ hasText: team.team.name })
  await expect(row).toContainText(`${team.team.name} owners`)
  await row.getByRole('button').click()
  const d = page.getByRole('dialog', { name: team.team.name })
  await d.getByLabel(/^Documents: .* used, quota in GB$/).fill('5')
  await shot(page, info, '45-admin-space')
  await d.getByRole('button', { name: 'Save' }).click()
  await expect(d).toHaveCount(0)
  await row.getByRole('button').click()
  await expect(page.getByRole('dialog', { name: team.team.name }).getByLabel(/^Documents: /)).toHaveValue('5')
  await expect(page.getByRole('dialog', { name: team.team.name }).getByRole('button', { name: 'Delete' })).toHaveCount(0)
  await page.keyboard.press('Escape')
  await shot(page, info, '46-admin-spaces')

  // Found by search, as an admin with many accounts does: the list
  // shows the first 200, and a whole browser run makes more than that
  // before this test's phone run (it failed there every time).
  await page.goto('/admin/users')
  await page.getByLabel('Search users').fill(member)
  await page.getByRole('button', { name: new RegExp(member) }).click()
  const ud = page.getByRole('dialog', { name: 'Tina Folder' })
  await ud.getByLabel('Quota', { exact: true }).selectOption('own')
  await ud.getByLabel('Quota in GB').fill('2')
  // Their longest meeting has a Save of its own.
  await ud.locator('form').filter({ has: page.getByLabel('Quota in GB') }).getByRole('button', { name: 'Save' }).click()
  await expect(ud.getByLabel('Quota in GB')).toHaveValue('2')
  await shot(page, info, '47-admin-user-quota')
  const admin = await api(baseURL!, 'admin', adminPassword())
  const got = await admin.call('GET', `/admin/users/${u.id}`)
  expect(got.quota).toBe(2_000_000_000)
  await admin.dispose()
})

test('scheduled jobs', async ({ page }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/jobs')
  // The recurring housekeeping is waiting for its next run. A run that
  // falls on its period's boundary during the test also lists the finished
  // one beside the next, so two rows of a kind are fine.
  // Found by search: the list is in the order they are due, in pages, and
  // which page has them depends on the hour.
  await page.getByLabel('Search jobs').fill('files.')
  await expect(page.getByText('files.trash_expiry').first()).toBeVisible()
  await expect(page.getByText('files.scan').first()).toBeVisible()
  await shot(page, info, '4b-admin-jobs')
})
