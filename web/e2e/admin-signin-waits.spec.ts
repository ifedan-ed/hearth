// Administration, People: Clear sign-in waits. A person held back after
// wrong passwords is let in again at once, and the audit log says so.
import { expect, request, test } from '@playwright/test'
import { adminPassword, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

test('an admin clears a person\'s sign-in waits', async ({ page, baseURL }, info) => {
  const name = unique(info, 'waits')
  await makeUser(baseURL!, name, { displayName: 'Wade Waits' })
  const signin = async (pw: string) => {
    const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
    const status = (await ctx.post('/api/v1/auth/signin', { data: { login: name, password: pw } })).status()
    await ctx.dispose()
    return status
  }
  // Three wrong passwords: the third earns a wait, which refuses the right one.
  for (let i = 0; i < 3; i++) await signin('not the password')
  expect(await signin(password)).toBe(429)

  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/users')
  await page.getByLabel('Search users').fill(name)
  await page.getByRole('button', { name: new RegExp(name) }).click()
  const ud = page.getByRole('dialog', { name: 'Wade Waits' })
  const row = ud.locator('.setting').filter({ hasText: 'Sign-in waits' })
  await expect(row.getByRole('button', { name: 'Clear' })).toBeVisible()
  await shot(page, info, '48-admin-user-signin-waits')
  await row.getByRole('button', { name: 'Clear' }).click()
  await expect(page.getByText('Sign-in waits cleared')).toBeVisible()

  // In at once with the right password.
  expect(await signin(password)).toBe(200)

  await ud.getByRole('button', { name: 'Close' }).click()
  await page.goto('/admin/audit')
  await page.getByRole('tab', { name: 'Admin' }).click()
  await expect(page.getByText('Sign-in waits cleared').first()).toBeVisible()
  await shot(page, info, '49-admin-audit-waits-cleared')
})
