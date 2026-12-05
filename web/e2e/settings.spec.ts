// Settings: profile, password, app passwords, sessions, and the password
// prompt that comes back for security changes.
import { execFileSync } from 'node:child_process'
import { expect, request, test } from '@playwright/test'
import { api, gotoSettings, makeUser, password, shot, signIn, signedIn, signOut, unique } from './helpers'

const imap = process.env.MAIL_TEST_DOVECOT_IMAP ?? ''
const mailOn = !!process.env.E2E_SMTP && !!imap

// newest is the newest mail in a test mailbox (any address signs in to
// the throwaway Dovecot with "pass") whose subject matches, or "".
function newest(addr: string, subject: RegExp): string {
  const list = execFileSync('curl', ['-s', `imap://${imap}/INBOX`, '-u', `${addr}:pass`, '-X', 'SEARCH ALL'], { encoding: 'utf8' })
  for (const id of (list.match(/\d+/g) ?? []).reverse()) {
    const msg = execFileSync('curl', ['-s', `imap://${imap}/INBOX;MAILINDEX=${id}`, '-u', `${addr}:pass`], { encoding: 'utf8' })
    const subj = msg.match(/^Subject: (.*)$/m)?.[1] ?? ''
    if (subject.test(subj)) return msg
  }
  return ''
}

test('profile and password', async ({ page, baseURL }, info) => {
  const name = unique(info, 'pr')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await gotoSettings(page, 'Profile')
  await page.getByLabel('Display name').fill('Grace Hopper')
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

// A new address is not the account's until the code mailed to it comes
// back (the identity audit of 2026-12-04): Save mails the code and shows
// its field, the code sets the address. Needs the throwaway mail server
// (MAIL_TEST_DOVECOT=1, E2E_SMTP); skipped without it.
test('a new address is confirmed with the code mailed to it', async ({ page, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  const name = unique(info, 'em')
  const addr = `${name}@hearth.test`
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await gotoSettings(page, 'Profile')
  // Exact: the Profile page also has the switch "Email me mentions"
  // (Spaces' comments), whose label begins with the same word.
  await page.getByLabel('Email', { exact: true }).fill(addr)
  await page.getByRole('button', { name: 'Save' }).click()
  const codeField = page.getByLabel(`Code sent to ${addr}`)
  await expect(codeField).toBeVisible()
  await shot(page, info, '30b-settings-profile-code')
  // Not the account's yet.
  const a = await api(baseURL!, name, password)
  expect((await a.call('GET', '/auth/me')).user.email).toBe('')
  let mail = ''
  await expect.poll(() => (mail = newest(addr, /is your Hearth code/)), { timeout: 20_000 }).not.toBe('')
  const code = mail.match(/Your code is (\d{6})/)?.[1] ?? ''
  expect(code).not.toBe('')
  await codeField.fill(code)
  await page.getByRole('button', { name: 'Confirm' }).click()
  await expect(page.getByText('Saved')).toBeVisible()
  await expect(codeField).toHaveCount(0)
  await expect(page.getByLabel('Email', { exact: true })).toHaveValue(addr)
  expect((await a.call('GET', '/auth/me')).user.email).toBe(addr)
  await a.dispose()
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

  // Mail passwords are offered only to a person with a Hearth Mail
  // mailbox on a server whose channel to it is set up (mailScope): not
  // here, so there is no choice.
  await expect(page.getByLabel('For')).toHaveCount(0)
  // The choice as such a person sees it (the server's answer changed in
  // the browser only). The server still decides: it refuses a Mail
  // password to this person, and the screen says why.
  await page.route('**/api/v1/me/security', async (route) => {
    const res = await route.fetch()
    await route.fulfill({ response: res, json: { ...(await res.json()), mailScope: true } })
  })
  await page.reload()
  await page.getByLabel('Device name').fill('Phone mail')
  await page.getByLabel('For').selectOption({ label: 'Mail' })
  await shot(page, info, '35-app-password-scope')
  await page.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByText('Mail app passwords need a Hearth Mail mailbox')).toBeVisible()
  await shot(page, info, '36-app-password-mail-refused')
  await page.unroute('**/api/v1/me/security')
  await page.reload()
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
