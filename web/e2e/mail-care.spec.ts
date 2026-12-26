// Administration, Mailboxes against the throwaway Hearth Mail: a mailbox
// forwarded and its forwarding stopped, a domain's catch-all, spam for
// everyone, and deleted mail put back (internal/mailadmin forward.go,
// spam.go, deleted.go). Each project has mailboxes of its own; what is
// one for the whole server (the filter's strength, how long deleted mail
// is kept) the desktop alone changes for real. Screenshots mailcare-*.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, isPhone, shot, shotThemes, signIn, signedIn, unique } from './helpers'
import { deliver, jmap, jmapSession, message, needHearthMail, needMail, signInAs, type Box } from './mail'

const tab = async (page: Page, name: string) => {
  await page.goto('/admin/mailboxes')
  await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name, exact: true }).click()
}
const sideways = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth - innerWidth)

test.beforeEach(async ({ page }) => {
  needMail(!process.env.MAIL_TEST_JMAP_URL || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
  needHearthMail('forwarding and kept deleted mail are its own')
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
})

test('a mailbox is forwarded, takes a domain\'s unknown addresses, and gets deleted mail back', async ({ page, baseURL }, info) => {
  const admin = await api(baseURL!, 'admin', adminPassword())
  const name = unique(info, 'care').toLowerCase().replace(/[^a-z0-9]/g, '')
  const { domains } = await admin.call('GET', '/admin/mail/domains') as { domains: { id: string; name: string }[] }
  const domain = domains.find((d) => d.name === 'example.org')!
  const box: Box = { login: `${name}@example.org`, password: 'a-long-password-1' }
  const made = await admin.call('POST', `/admin/mail/domains/${domain.id}/mailboxes`, { name, fullName: 'Care Example', password: box.password, quotaMb: 0 }) as { id: string }
  signInAs(box)
  try {
    await admin.call('PUT', '/admin/mail/deleted-mail', { days: 30 })
    await deliver(box, message({ from: 'priya@example.net', to: box.login, subject: 'Rota for January' }))
    const accountId = await jmapSession(box)
    await jmap(box, [['Email/query', { accountId }, 'q'], ['Email/set', { accountId, '#destroy': { resultOf: 'q', name: 'Email/query', path: '/ids' } }, 's']])

    await tab(page, 'Mailboxes')
    await page.getByLabel('Domain', { exact: true }).selectOption('example.org')
    const row = page.getByRole('listitem').filter({ hasText: box.login })
    await row.getByRole('button').first().click()
    const dialog = page.getByRole('dialog')
    await dialog.getByLabel('Forward to').fill('priya@example.net')
    await dialog.getByRole('switch', { name: 'Keep a copy here' }).click()
    await dialog.getByRole('button', { name: 'Forward', exact: true }).click()
    await expect(page.getByText('Forwarded', { exact: true }).last()).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Stop forwarding' })).toBeVisible()
    expect(await sideways(page)).toBeLessThanOrEqual(0)
    await expect(page.locator('.toast')).toHaveCount(0, { timeout: 10_000 })
    await dialog.getByLabel('Forward to').scrollIntoViewIfNeeded()
    await shotThemes(page, info, 'mailcare-forward')
    await dialog.getByRole('button', { name: 'Stop forwarding' }).click()
    await expect(page.getByText('Forwarding stopped')).toBeVisible()

    await dialog.getByRole('button', { name: 'Deleted mail' }).click()
    const deleted = page.getByRole('dialog', { name: /^Deleted mail of/ })
    await expect(deleted.getByRole('listitem')).toContainText('priya@example.net')
    await expect(deleted).not.toContainText('Rota for January')
    await shotThemes(page, info, 'mailcare-deleted')
    await deleted.getByRole('button', { name: /^Put back/ }).click()
    await expect(page.getByText('Putting 1 message back')).toBeVisible()
    await expect(async () => {
      const r = await jmap(box, [['Email/query', { accountId }, 'q']])
      expect(r.q.ids).toHaveLength(1)
    }).toPass({ timeout: 30_000 })

    // The catch-all: the desktop's alone, one domain for both projects.
    if (!isPhone(info)) {
      await tab(page, 'Domains')
      await page.getByRole('button', { name: /^example\.org/ }).click()
      const unknown = page.getByLabel('Mail to unknown addresses')
      await expect(unknown).toHaveValue('')
      await unknown.selectOption(box.login)
      await expect(page.getByText('Saved', { exact: true })).toBeVisible()
      await expect(unknown).toHaveValue(box.login)
      await shot(page, info, 'mailcare-catchall')
      await unknown.selectOption('')
      await expect(unknown).toHaveValue('')
    }
  } finally {
    await admin.call('PUT', `/admin/mail/domains/${domain.id}/catch-all`, { address: '' }).catch(() => {})
    await admin.call('DELETE', `/admin/mail/mailboxes/${made.id}`).catch(() => {})
    await admin.dispose()
  }
})

test('spam for everyone', async ({ page, baseURL }, info) => {
  const admin = await api(baseURL!, 'admin', adminPassword())
  const sender = `noise-${unique(info, 's').toLowerCase().replace(/[^a-z0-9]/g, '')}@example.net`
  try {
    await tab(page, 'Spam')
    const strength = page.getByLabel('Spam filter')
    await expect(strength).toHaveValue('normal')
    if (!isPhone(info)) {
      await strength.selectOption('strict')
      await expect(page.getByText('Saved', { exact: true })).toBeVisible()
      await page.reload()
      await page.getByRole('tab', { name: 'Spam', exact: true }).click()
      await expect(strength).toHaveValue('strict')
    }
    const blocked = page.getByRole('region', { name: 'Blocked for everyone' })
    await blocked.getByLabel('Address or domain').fill(sender)
    await blocked.getByRole('button', { name: 'Add' }).click()
    await expect(blocked.getByRole('listitem').filter({ hasText: sender })).toBeVisible()
    const allowed = page.getByRole('region', { name: 'Never spam' })
    await allowed.getByLabel('Address or domain').fill(sender)
    await allowed.getByRole('button', { name: 'Add' }).click()
    await expect(allowed.getByRole('alert')).toContainText('on the other list')
    expect(await sideways(page)).toBeLessThanOrEqual(0)
    await shotThemes(page, info, 'mailcare-spam')
    await blocked.getByRole('button', { name: `Remove ${sender}` }).click()
    await expect(blocked.getByRole('listitem').filter({ hasText: sender })).toHaveCount(0)
  } finally {
    if (!isPhone(info)) await admin.call('PUT', '/admin/mail/spam', { strength: 'normal' })
    await admin.dispose()
  }
})

test('deleted mail is kept for some days, or not', async ({ page }, info) => {
  // One setting for the whole server: walked with a copy of its answers.
  let days = 0
  await page.route('**/api/v1/admin/mail/deleted-mail', async (r) => {
    if (r.request().method() === 'PUT') {
      days = (r.request().postDataJSON() as { days: number }).days
      return r.fulfill({ status: 204 })
    }
    return r.fulfill({ json: { days } })
  })
  await tab(page, 'Limits')
  const keep = page.getByRole('switch', { name: 'Keep deleted mail to put back' })
  await expect(keep).not.toBeChecked()
  await keep.click()
  await expect(keep).toBeChecked()
  await expect(page.getByLabel('Days')).toHaveValue('30')
  await page.getByLabel('Days').fill('14')
  await page.getByRole('region', { name: 'Deleted mail' }).getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('region', { name: 'Deleted mail' }).getByRole('button', { name: 'Save' })).toBeDisabled()
  expect(days).toBe(14)
  expect(await sideways(page)).toBeLessThanOrEqual(0)
  await expect(page.locator('.toast')).toHaveCount(0, { timeout: 10_000 })
  await shotThemes(page, info, 'mailcare-keep')
})
