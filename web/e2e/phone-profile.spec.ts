// The phone profile from web Settings (App passwords, Phone profile): the
// mailboxes offered come ticked, the download is the profile itself
// (Hearth.mobileconfig, the media type iOS installs from), its link works
// once, and the profile shows as the device's, removed whole.
import { expect, request, test } from '@playwright/test'
import { gotoSettings, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

test('phone profile download', async ({ page, baseURL }, info) => {
  const name = unique(info, 'pp')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await gotoSettings(page, 'App passwords')
  await expect(page.getByText('Phone profile', { exact: true })).toBeVisible()
  await shot(page, info, '40-phone-profile')

  // The choice as a person with mailboxes on Hearth Mail sees it (this
  // server has none to offer, so the server's answer is changed in the
  // browser only): every one ticked.
  const offered = [
    { id: 9001, address: `${name}@example.org`, chosen: true },
    { id: 9002, address: 'team@example.org', chosen: true },
    { id: 9003, address: 'office@example.org', chosen: true },
  ]
  await page.route('**/api/v1/me/dav-profile/mailboxes', (route) => route.fulfill({ json: { mailboxes: offered } }))
  await page.getByRole('button', { name: 'Download' }).click()
  const dialog = page.getByRole('dialog', { name: 'Phone profile' })
  await expect(dialog.getByRole('checkbox')).toHaveCount(3)
  for (const box of await dialog.getByRole('checkbox').all()) await expect(box).toBeChecked()
  await shot(page, info, '41-phone-profile-mailboxes')
  // Unticked, the made-up mailboxes stay out and the real download runs.
  for (const box of await dialog.getByRole('checkbox').all()) await box.uncheck()
  const [download] = await Promise.all([page.waitForEvent('download'), dialog.getByRole('button', { name: 'Download' }).click()])
  expect(download.suggestedFilename()).toBe('Hearth.mobileconfig')
  await expect(dialog).toBeHidden()

  // Its link works once: a second fetch is the expired page.
  const again = await request.newContext()
  const res = await again.get(download.url())
  expect(res.status()).toBe(404)
  expect(await res.text()).toContain('This link has expired')
  await again.dispose()

  // The profile shows as the device's, never among the app passwords to
  // revoke one by one; its one Remove takes it away whole.
  const profiles = page.getByRole('list', { name: 'Device profiles' })
  await expect(profiles.getByText(/ profile$/)).toBeVisible()
  await expect(page.getByText(/^Contacts and calendars \(/)).toHaveCount(0)
  await shot(page, info, '42-phone-profile-made')
  await profiles.getByRole('button', { name: 'Remove' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click()
  await expect(profiles).toHaveCount(0)
})
