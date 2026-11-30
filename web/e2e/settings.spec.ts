// Settings: profile, password, app passwords, sessions, and the password
// prompt that comes back for security changes.
import { expect, request, test } from '@playwright/test'
import { gotoSettings, makeUser, password, shot, signIn, signedIn, signOut, unique } from './helpers'

test('profile and password', async ({ page, baseURL }, info) => {
  const name = unique(info, 'pr')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await gotoSettings(page, 'Profile')
  await page.getByLabel('Display name').fill('Grace Hopper')
  await page.getByLabel('Email').fill(`${name}@example.org`)
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved')).toBeVisible()
  await shot(page, info, '30-settings-profile')

  await gotoSettings(page, 'Password')
  await page.getByLabel('Current password').fill(password)
  await page.getByLabel('New password', { exact: true }).fill('the new long password')
  await page.getByLabel('New password again').fill('the new long passwordX')
  await expect(page.getByText('Does not match')).toBeVisible()
  await shot(page, info, '31-settings-password')
  await page.getByLabel('New password again').fill('the new long password')
  await page.getByRole('button', { name: 'Change password' }).click()
  await expect(page.getByText('Password changed')).toBeVisible()
  await signOut(page)
  await signIn(page, name, 'the new long password')
  await signedIn(page)
})

test('app passwords and sessions', async ({ page, browser, baseURL }, info) => {
  const name = unique(info, 'ap')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await gotoSettings(page, 'App passwords')
  await shot(page, info, '32-app-passwords-empty')
  await page.getByLabel('Device name').fill('Laptop sync')
  await page.getByRole('button', { name: 'Create' }).click()
  const dialog = page.getByRole('dialog', { name: 'Laptop sync' })
  const secret = (await dialog.getByLabel('App password').textContent())!
  expect(secret).toMatch(/^[a-z2-7]{5}(-[a-z2-7]{5}){4}$/)
  await shot(page, info, '33-app-password-made')
  await dialog.getByRole('button', { name: 'Done' }).click()

  // A device (no cookie) signs in with it.
  const device = await request.newContext({ baseURL })
  const res = await device.get('/api/v1/auth/me', { headers: { Authorization: 'Basic ' + Buffer.from(`${name}:${secret}`).toString('base64') } })
  expect(res.status()).toBe(200)
  await device.dispose()
  await page.reload()
  await expect(page.getByText(/Used just now/)).toBeVisible()
  await shot(page, info, '34-app-passwords')
  await page.getByRole('button', { name: 'Revoke' }).click()
  await page.getByRole('dialog', { name: 'Revoke' }).getByRole('button', { name: 'Revoke' }).click()
  await expect(page.getByText('No app passwords')).toBeVisible()

  // A second browser shows in the sessions list and can be signed out.
  const other = await browser.newContext()
  const p2 = await other.newPage()
  await signIn(p2, name, password)
  await signedIn(p2)
  await gotoSettings(page, 'Sessions')
  await expect(page.locator('.list li')).toHaveCount(2)
  await shot(page, info, '35-sessions')
  await page.getByRole('button', { name: 'Sign out all other browsers' }).click()
  await expect(page.locator('.list li')).toHaveCount(1)
  // The other browser's open tab hears it and goes back to sign-in.
  await expect(p2.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  await other.close()
})

test('the password prompt comes back for security changes', async ({ page, baseURL }, info) => {
  test.slow()
  const name = unique(info, 'cf')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await gotoSettings(page, 'App passwords')
  // CONFIRM_MINUTES is 1 in the test server.
  await page.waitForTimeout(61_000)
  await page.getByLabel('Device name').fill('Phone')
  await page.getByRole('button', { name: 'Create' }).click()
  const prompt = page.getByRole('dialog', { name: 'Confirm your password' })
  await expect(prompt).toBeVisible()
  await shot(page, info, '36-confirm-password')
  await prompt.getByLabel('Password').fill('wrong password')
  await prompt.getByRole('button', { name: 'Confirm' }).click()
  await expect(prompt.getByRole('alert')).toHaveText('Wrong password')
  await prompt.getByLabel('Password').fill(password)
  await prompt.getByRole('button', { name: 'Confirm' }).click()
  await expect(page.getByRole('dialog', { name: 'Phone' })).toBeVisible()
})
