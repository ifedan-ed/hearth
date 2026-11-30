// Passkeys on a virtual authenticator (Chromium's WebAuthn emulation):
// adding one, signing in with it alone, and as the second factor.
import { expect, test, type Page } from '@playwright/test'
import { gotoSettings, makeUser, password, shot, signIn, signedIn, signOut, unique } from './helpers'

async function virtualAuthenticator(page: Page) {
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('WebAuthn.enable')
  await cdp.send('WebAuthn.addVirtualAuthenticator', {
    options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
  })
}

test('passkey: add, sign in without a password, second factor', async ({ page, baseURL, browserName }, info) => {
  // The virtual authenticator is Chromium's (a CDP session); WebKit has none.
  test.skip(browserName !== 'chromium', 'the virtual authenticator is Chromium only')
  const name = unique(info, 'pk')
  await makeUser(baseURL!, name)
  await page.goto('/')
  await virtualAuthenticator(page)
  await signIn(page, name, password)
  await signedIn(page)
  await gotoSettings(page, 'Two-factor and passkeys')
  await page.getByRole('button', { name: 'Add passkey' }).click()
  await expect(page.getByText('Passkey added')).toBeVisible()
  const item = page.locator('.list li').first()
  await expect(item).toContainText('Last used never')
  // Rename it.
  await page.getByRole('button', { name: /^Rename / }).click()
  await page.getByRole('dialog', { name: 'Rename passkey' }).getByLabel('Name').fill('Test key')
  await page.getByRole('dialog', { name: 'Rename passkey' }).getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Test key')).toBeVisible()
  await shot(page, info, '25-passkeys')

  // A passkey alone signs in.
  await signOut(page)
  // Passkey autofill is still offered on the username box.
  await expect(page.getByLabel('Username or email')).toHaveAttribute('autocomplete', 'username webauthn')
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
  await signedIn(page)

  // With a passkey set up, the password asks for a second factor, and the
  // passkey answers it.
  await signOut(page)
  await signIn(page, name, password)
  await expect(page.getByRole('heading', { name: 'Passkey' })).toBeVisible()
  // In the sign-in page's frame, the passkey button ready under the keys.
  await expect(page.locator('.sx-split-pane')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Use passkey' })).toBeFocused()
  await shot(page, info, '26-sign-in-passkey')
  await page.getByRole('button', { name: 'Use passkey' }).click()
  await signedIn(page)
})
