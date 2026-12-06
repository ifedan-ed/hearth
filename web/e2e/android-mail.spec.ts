// Settings, App passwords, Set up Android: what a phone's own Exchange
// setup (the Gmail app) is given. The test server has no channel to
// Hearth Mail, so first the setup must not be offered at all. Then the
// server's answers are changed in the browser only, as for a person who
// has a native mailbox on a server with the channel (the server's own
// rules, the Mail scope, confirmation and revoking, are proven against
// a real channel in internal/httpapi androidmail_test.go): the screen
// asks for a Mail password through the real confirmation, shows the
// three values with copy buttons that copy exactly them, and shows the
// password once only. Screenshots android-mail-*.
import { expect, test } from '@playwright/test'
import { gotoSettings, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

test('Set up Android gives the address, the server and a Mail password, once', async ({ page, baseURL }, info) => {
  // The wait for the confirmation to lapse (CONFIRM_MINUTES is 1 in the
  // test server).
  test.slow()
  const name = unique(info, 'am')
  await makeUser(baseURL!, name)
  // What the copy buttons write, in any browser engine.
  await page.addInitScript(() => {
    const w = window as unknown as { copied: string[] }
    w.copied = []
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async (t: string) => { w.copied.push(t) } } })
  })
  await signIn(page, name, password)
  await signedIn(page)
  await gotoSettings(page, 'App passwords')

  // No channel to Hearth Mail here: not offered.
  await expect(page.getByLabel('Device name')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Set up Android' })).toHaveCount(0)
  await shot(page, info, 'android-mail-not-offered')

  // As a person with a native mailbox on a server with the channel.
  await page.route('**/api/v1/me/security', async (route) => {
    const res = await route.fetch()
    await route.fulfill({ response: res, json: { ...(await res.json()), mailScope: true, mailServer: 'mail.example.org' } })
  })
  // The made password: the server's own answers until it would make one
  // (the confirmation prompt is the real one); then the answer such a
  // person gets, since this one has no mailbox the server would accept.
  const asked: { name: string; scope: string }[] = []
  const secret = 'abcde-fghij-klmno-pqrst-uvwxy'
  await page.route('**/api/v1/me/app-passwords', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback()
    const res = await route.fetch()
    if (res.status() === 403) return route.fulfill({ response: res })
    const body = route.request().postDataJSON() as { name: string; scope: string }
    asked.push(body)
    await route.fulfill({ json: { appPassword: { id: 999, name: body.name, scope: body.scope, createdAt: new Date().toISOString() }, loginName: `${name}@example.org`, secret } })
  })
  await page.reload()
  await page.waitForTimeout(61_000)
  await page.getByRole('button', { name: 'Set up Android' }).click()
  const dialog = page.getByRole('dialog', { name: 'Set up Android' })
  await dialog.getByLabel('Device name').fill('Pixel')
  await shot(page, info, 'android-mail-name')
  await dialog.getByRole('button', { name: 'Create' }).click()

  // Only after the password is confirmed again.
  const prompt = page.getByRole('dialog', { name: 'Confirm your password' })
  await expect(prompt).toBeVisible()
  expect(asked).toHaveLength(0)
  await prompt.getByLabel('Password').fill(password)
  await prompt.getByRole('button', { name: 'Confirm' }).click()
  await expect(dialog.getByLabel('Password')).toHaveText(secret)
  expect(asked).toEqual([{ name: 'Pixel', scope: 'mail' }])

  // The three values, each copied exactly.
  await expect(dialog.getByLabel('Email')).toHaveText(`${name}@example.org`)
  await expect(dialog.getByLabel('Server')).toHaveText('mail.example.org')
  await shot(page, info, 'android-mail-values')
  for (const label of ['Email', 'Server', 'Password']) {
    await dialog.locator('.copy').filter({ has: page.getByLabel(label, { exact: true }) }).getByRole('button', { name: 'Copy' }).click()
  }
  expect(await page.evaluate(() => (window as unknown as { copied: string[] }).copied)).toEqual([`${name}@example.org`, 'mail.example.org', secret])

  // Shown once: closed, it is gone; opened again, it asks to make another.
  await dialog.getByRole('button', { name: 'Done' }).click()
  await expect(dialog).toHaveCount(0)
  await expect(page.getByText(secret)).toHaveCount(0)
  await page.getByRole('button', { name: 'Set up Android' }).click()
  await expect(dialog.getByLabel('Device name')).toHaveValue('')
  await expect(dialog.getByText(secret)).toHaveCount(0)

  // An empty name makes one named for the device kind.
  await dialog.getByRole('button', { name: 'Create' }).click()
  await expect(dialog.getByLabel('Password')).toHaveText(secret)
  expect(asked[1]).toEqual({ name: 'Android', scope: 'mail' })

  // The password made reloads the screen's security answer, whose handler
  // is still reading the server's reply when the last check passes; the
  // context closing under it disposes that reply ("Response has been
  // disposed", seen in WebKit, the slower engine). Let it finish first.
  await page.unrouteAll({ behavior: 'wait' })
})
