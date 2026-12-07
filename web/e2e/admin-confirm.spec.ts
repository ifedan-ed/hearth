// Admin confirmations (docs/manual/admin/users.md): once the last
// confirmation is older than CONFIRM_MINUTES (1 in the test server), an
// admin change asks "Confirm your password" first, and the change goes
// through after it. An admin with a passkey may confirm with the passkey
// instead of typing the password (Chromium's virtual authenticator);
// without one, the password confirms.
import { expect, test, type Page } from '@playwright/test'
import { gotoSettings, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

async function virtualAuthenticator(page: Page) {
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('WebAuthn.enable')
  await cdp.send('WebAuthn.addVirtualAuthenticator', {
    options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
  })
}

// createGroup makes a group in Administration > Groups: an admin change
// that needs a recent confirmation (AdminFresh).
async function createGroup(page: Page, name: string) {
  await page.goto('/admin/groups')
  await page.getByLabel('Group name').fill(name)
  await page.getByRole('button', { name: 'Create' }).click()
}

for (const way of ['passkey', 'password'] as const) {
  test(`admin confirmation with a ${way}`, async ({ page, baseURL, browserName }, info) => {
    test.skip(way === 'passkey' && browserName !== 'chromium', 'the virtual authenticator is Chromium only')
    test.setTimeout(180_000)
    const policy = watchPolicy(page)
    const name = unique(info, 'adc')
    await makeUser(baseURL!, name, { isAdmin: true })
    await page.goto('/')
    if (way === 'passkey') await virtualAuthenticator(page)
    await signIn(page, name, password)
    await signedIn(page)
    const confirmedAt = Date.now()
    if (way === 'passkey') {
      await gotoSettings(page, 'Two-factor and passkeys')
      await page.getByRole('button', { name: 'Add passkey' }).click()
      await expect(page.getByText('Passkey added')).toBeVisible()
    }
    // Fresh from signing in: no question.
    const first = unique(info, 'Fresh ')
    await createGroup(page, first)
    await expect(page.getByRole('button', { name: first })).toBeVisible()

    // Once the confirmation is old, the change asks first.
    await page.waitForTimeout(Math.max(0, confirmedAt + 62_000 - Date.now()))
    const later = unique(info, 'Later ')
    await createGroup(page, later)
    const prompt = page.getByRole('dialog', { name: 'Confirm your password' })
    await expect(prompt).toBeVisible()
    await expect(prompt.getByLabel('Password')).toBeVisible()
    if (way === 'passkey') {
      await expect(prompt.getByRole('button', { name: 'Use a passkey' })).toBeVisible()
      await shot(page, info, 'admin-confirm-passkey')
      await prompt.getByRole('button', { name: 'Use a passkey' }).click()
    } else {
      await expect(prompt.getByRole('button', { name: 'Use a passkey' })).toHaveCount(0)
      await prompt.getByLabel('Password').fill('not the password')
      await prompt.getByRole('button', { name: 'Confirm' }).click()
      await expect(prompt.getByText('Wrong password')).toBeVisible()
      await prompt.getByLabel('Password').fill(password)
      await prompt.getByRole('button', { name: 'Confirm' }).click()
    }
    await expect(prompt).toHaveCount(0)
    // The change asked for goes through after the confirmation.
    await expect(page.getByRole('button', { name: later })).toBeVisible()
    expect(policy).toEqual([])
  })
}
