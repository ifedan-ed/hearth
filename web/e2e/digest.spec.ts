// Administration, Weekly summary: the settings saved and shown again, and
// a preview sent to the admin's own address (when the run has a mail
// server: E2E_SMTP, a throwaway Dovecot).
import { expect, test } from '@playwright/test'
import { adminPassword, nav, shot, signIn, signedIn } from './helpers'

test('admin sets the weekly summary and sends a preview', async ({ page }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/digest')
  await expect(page.getByRole('heading', { name: 'Weekly summary', level: 1 })).toBeVisible()
  // The defaults the migration wrote.
  await expect(page.getByLabel('Send the weekly summary')).toBeChecked()
  await expect(page.getByLabel('Day')).toHaveValue('1')
  await expect(page.getByLabel('Hour')).toHaveValue('8')
  await expect(page.getByLabel('Time zone')).toHaveValue('UTC')
  await expect(page.getByText(/^Next: /)).toBeVisible()
  await shot(page, info, 'digest-1-settings')

  await page.getByLabel('Day').selectOption('5')
  await page.getByLabel('Hour').selectOption('18')
  await page.getByLabel('Time zone').selectOption('Europe/Berlin')
  await page.getByLabel('Send to').selectOption('addresses')
  await page.getByLabel('Addresses').fill('ops@example.org\nnight@example.org')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  await page.reload()
  await expect(page.getByLabel('Day')).toHaveValue('5')
  await expect(page.getByLabel('Time zone')).toHaveValue('Europe/Berlin')
  await expect(page.getByLabel('Addresses')).toHaveValue('ops@example.org\nnight@example.org')
  await shot(page, info, 'digest-2-addresses')

  // Back to the defaults, so a second run starts the same.
  await page.getByLabel('Day').selectOption('1')
  await page.getByLabel('Hour').selectOption('8')
  await page.getByLabel('Time zone').selectOption('UTC')
  await page.getByLabel('Send to').selectOption('admins')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()

  const preview = page.getByRole('button', { name: 'Send a preview now' })
  if (process.env.E2E_SMTP) {
    await preview.click()
    await expect(page.getByText('Sent to admin@hearth.test')).toBeVisible({ timeout: 30_000 })
  } else {
    await expect(page.getByText('Mail is not set up on this server.')).toBeVisible()
    await expect(preview).toBeDisabled()
  }
  await shot(page, info, 'digest-3-preview')
  await expect((await nav(page, 'Administration')).getByRole('link', { name: 'Weekly summary', exact: true })).toBeVisible()
})
