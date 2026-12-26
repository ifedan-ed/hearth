// Administration, Mailboxes, Limits (internal/mailadmin limits.go)
// against the throwaway Hearth Mail: the four values read from the
// server (one it does not have shown as unavailable), a largest
// attachment below Hearth's link size refused in plain words, a new
// value saved and still there after a reload. The server's value is put
// back at the end, also when a step fails. Screenshots maillimits-*.
import { expect, test } from '@playwright/test'
import { adminPassword, api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { needMail } from './mail'

type Limits = { dailyRecipients?: number; recipientsPerMessage?: number; attachmentMb?: number; messagesPerConnection?: number }

test('an admin changes the mail limits in one place', async ({ page, baseURL }, info) => {
  needMail(!process.env.MAIL_TEST_JMAP_URL || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
  const admin = await api(baseURL!, 'admin', adminPassword())
  const before = await admin.call('GET', '/admin/mail/limits') as Limits
  expect(before.recipientsPerMessage).toBeGreaterThan(0)
  // Each browser project its own value: both may run at once on one server.
  const next = before.recipientsPerMessage! + (info.project.name === 'phone' ? 2 : 1)
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/mailboxes')
    await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Limits' }).click()

    const rcpt = page.getByLabel('Recipients per message')
    const attach = page.getByLabel('Largest attachment (MB)')
    await expect(rcpt).toHaveValue(String(before.recipientsPerMessage))
    await expect(attach).toHaveValue(String(before.attachmentMb))
    await expect(page.getByLabel('Messages per SMTP connection')).toHaveValue(String(before.messagesPerConnection))
    const daily = page.getByLabel('Recipients a day')
    if (before.dailyRecipients == null) {
      await expect(daily).toHaveValue('')
      await expect(daily).toHaveAttribute('placeholder', 'Unavailable')
    } else {
      await expect(daily).toHaveValue(String(before.dailyRecipients))
    }
    const wide = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)
    expect(wide).toBeLessThanOrEqual(0)
    await shot(page, info, 'maillimits-read')

    // Below Hearth's link size: refused, nothing written.
    await attach.fill('10')
    await page.locator('.mailadm-limits').getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('alert')).toContainText('at least 10.5 MB, the size above which files are sent as links')
    await shot(page, info, 'maillimits-refused')
    expect((await admin.call('GET', '/admin/mail/limits') as Limits).attachmentMb).toBe(before.attachmentMb)

    // A new value saved, and there after a reload.
    await attach.fill(String(before.attachmentMb))
    await rcpt.fill(String(next))
    await page.locator('.mailadm-limits').getByRole('button', { name: 'Save' }).click()
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()
    await page.reload()
    await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Limits' }).click()
    await expect(page.getByLabel('Recipients per message')).toHaveValue(String(next))
    await expect(page.locator('.toast')).toHaveCount(0, { timeout: 10_000 })
    await shot(page, info, 'maillimits-saved')
  } finally {
    await admin.call('PUT', '/admin/mail/limits', { recipientsPerMessage: before.recipientsPerMessage })
    await admin.dispose()
  }
})

test('a member has no mail limits', async ({ baseURL }, info) => {
  const name = unique(info, 'lim').toLowerCase()
  await makeUser(baseURL!, name)
  const member = await api(baseURL!, name, password)
  await expect(member.call('GET', '/admin/mail/limits')).rejects.toThrow(/: 403 /)
  await expect(member.call('PUT', '/admin/mail/limits', { recipientsPerMessage: 5 })).rejects.toThrow(/: 403 /)
  await member.dispose()
})
