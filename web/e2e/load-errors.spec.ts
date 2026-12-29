// A screen whose first read fails says so and offers Try again, which
// brings it: it does not say Loading for ever (ui/waiting.tsx).
import { expect, test, type Locator, type Page } from '@playwright/test'
import { adminPassword, makeUser, password, shotThemes, signIn, signedIn, unique } from './helpers'

const failed = 'Hearth could not load this just now'

async function fails(page: Page, at: string, asked: string, there: Locator) {
  await page.route(asked, (r) => r.fulfill({ status: 500, json: { code: 'internal', message: 'No' } }))
  await page.goto(at)
  const says = page.getByText(failed).first()
  await expect(says, at).toBeVisible()
  await expect(there, at).toHaveCount(0)
  await page.unroute(asked)
  await page.getByRole('button', { name: 'Try again' }).first().click()
  await expect(there.first(), at).toBeVisible()
  await expect(page.getByText(failed), at).toHaveCount(0)
}

test('a person\'s screens that could not load say so, and Try again brings them', async ({ page, baseURL }, info) => {
  const name = unique(info, 'lderr')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await fails(page, '/settings/devices', '**/api/v1/security/devices', page.getByText('No devices'))
  await fails(page, '/spaces', '**/api/v1/spaces/news?*', page.getByText('No news yet.'))
  // The bell's list, open over any page.
  await page.route('**/api/v1/notifications?*', (r) => r.abort())
  await page.goto('/files')
  await page.getByRole('button', { name: /^Notifications/ }).click()
  const bell = page.getByRole('dialog', { name: 'Notifications' })
  await expect(bell.getByText(failed)).toBeVisible()
  await shotThemes(page, info, 'load-errors-bell')
  await page.unroute('**/api/v1/notifications?*')
  await bell.getByRole('button', { name: 'Try again' }).click()
  await expect(bell.getByText('No notifications')).toBeVisible()
})

test('Administration\'s lists that could not load say so, and Try again brings them', async ({ page }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await fails(page, '/admin/users', '**/api/v1/admin/users?*', page.locator('.list-title'))
  await fails(page, '/admin/security', '**/api/v1/admin/security', page.getByRole('button', { name: 'Regulated preset' }))
  // A refusal has the server's own words.
  await page.route('**/api/v1/admin/groups', (r) => r.fulfill({ status: 403, json: { code: 'forbidden', message: 'Not yours to see' } }))
  await page.goto('/admin/groups')
  await expect(page.getByText('Not yours to see')).toBeVisible()
  await shotThemes(page, info, 'load-errors-groups')
})
