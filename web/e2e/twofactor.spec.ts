// Two-factor with an authenticator app and backup codes, from setting it
// up to signing in with each.
import { expect, test } from '@playwright/test'
import { gotoSettings, makeUser, password, shot, signIn, signedIn, signOut, totp, unique } from './helpers'

test('authenticator app and backup codes', async ({ page, baseURL }, info) => {
  const name = unique(info, 'tf')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await gotoSettings(page, 'Two-factor and passkeys')
  await shot(page, info, '20-settings-security')

  await page.getByRole('button', { name: 'Set up' }).click()
  const dialog = page.getByRole('dialog', { name: 'Authenticator app' })
  await expect(dialog.getByRole('img', { name: 'QR code' })).toBeVisible()
  await shot(page, info, '21-totp-setup')
  const secret = (await dialog.getByLabel('Secret').textContent())!
  await dialog.getByLabel('Code').fill('000000')
  await dialog.getByRole('button', { name: 'Turn on' }).click()
  await expect(dialog.getByRole('alert')).toHaveText('Wrong code')
  await dialog.getByLabel('Code').fill(totp(secret))
  await dialog.getByRole('button', { name: 'Turn on' }).click()

  // The first second factor comes with backup codes.
  const codesDialog = page.getByRole('dialog', { name: 'Backup codes' })
  await expect(codesDialog.locator('code')).toHaveCount(10)
  await shot(page, info, '22-backup-codes')
  const codes = await codesDialog.locator('code').allTextContents()
  await codesDialog.getByRole('button', { name: 'Done' }).click()
  await expect(page.getByText('On', { exact: true })).toBeVisible()
  await expect(page.getByText('10 of 10 left')).toBeVisible()

  // Now the password alone is not enough.
  await signOut(page)
  await signIn(page, name, password)
  await expect(page.getByRole('heading', { name: 'Authenticator app' })).toBeVisible()
  // The second step is drawn in the sign-in page's frame, and its code
  // box is as phones and password managers expect a one-time code.
  await expect(page.locator('.sx-split-pane')).toBeVisible()
  await expect(page.locator('.sx-mark')).toBeVisible()
  await expect(page.getByLabel('Code')).toBeFocused()
  await expect(page.getByLabel('Code')).toHaveAttribute('autocomplete', 'one-time-code')
  await expect(page.getByLabel('Code')).toHaveAttribute('inputmode', 'numeric')
  await shot(page, info, '23-sign-in-totp')
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.waitForTimeout(400) // colours change over 150 ms
  await shot(page, info, '23-sign-in-totp-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  await page.getByLabel('Code').fill('123456')
  await page.getByRole('button', { name: 'Verify' }).click()
  await expect(page.getByRole('alert')).toHaveText('Wrong code')
  // The code that turned it on was used; the next step's code is new.
  await page.getByLabel('Code').fill(totp(secret, 1))
  await page.getByRole('button', { name: 'Verify' }).click()
  await signedIn(page)

  // A backup code, once.
  await signOut(page)
  await signIn(page, name, password)
  await page.getByRole('button', { name: 'Use a backup code' }).click()
  await expect(page.getByRole('heading', { name: 'Backup code' })).toBeVisible()
  await shot(page, info, '24-sign-in-backup-code')
  await page.getByLabel('Code').fill(codes[0])
  await page.getByRole('button', { name: 'Verify' }).click()
  await signedIn(page)
  // Using it put a notification under the bell.
  await expect(page.getByRole('button', { name: /Notifications, \d+ unread/ })).toBeVisible()
  await signOut(page)
  await signIn(page, name, password)
  await page.getByRole('button', { name: 'Use a backup code' }).click()
  await page.getByLabel('Code').fill(codes[0])
  await page.getByRole('button', { name: 'Verify' }).click()
  await expect(page.getByRole('alert')).toHaveText('Wrong code')
  // Cancel goes back to the password.
  await page.getByRole('button', { name: 'Cancel' }).click()
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
})

// With every method on an account, the one it prefers is shown and the
// other two are one press away each, in the frame without sideways
// scrolling, also on a phone. (The sign-in's answer is written here,
// naming all three as pending: only the step's own screen is under test.)
test('three methods: the others one press away', async ({ page }, info) => {
  await page.route('**/api/v1/auth/signin', (route) =>
    route.fulfill({ json: { signedIn: false, apps: [], unread: 0, mailUnread: 0, confirmed: false, pending: ['totp', 'passkey', 'backup_code'] } }))
  await signIn(page, 'anyone', password)
  await expect(page.getByRole('heading', { level: 1, name: 'Authenticator app' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Use a passkey' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Use a backup code' })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await shot(page, info, '23-sign-in-three-methods')
  await page.getByRole('button', { name: 'Use a passkey' }).click()
  await expect(page.getByRole('button', { name: 'Use passkey' })).toBeVisible()
  await page.getByRole('button', { name: 'Use a backup code' }).click()
  await expect(page.getByLabel('Code')).toBeFocused()
  await expect(page.getByRole('button', { name: 'Use the authenticator app' })).toBeVisible()
})
