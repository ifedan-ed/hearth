// Administration, System and Mail server (internal/sysinfo, the mailer's
// test): the System page's cards with this run's own server, refreshed
// every 10 s while open and never after it closes; the outgoing mail's
// settings read-only, a test message with the server's answer (when the
// run has the throwaway mail server: E2E_SMTP), a placeholder refused,
// the other mail sections one link away; both for admins only. Desktop,
// phone and iPhone (WebKit). Screenshots system-*, mail-server-*.
import { expect, test } from '@playwright/test'
import { adminPassword, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test('admin: the System page and its refresh', async ({ page }, info) => {
  const policy = watchPolicy(page)
  let reads = 0
  page.on('request', (r) => { if (new URL(r.url()).pathname === '/api/v1/admin/system') reads++ })
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/system')
  await expect(page.getByRole('heading', { name: 'System', level: 1 })).toBeVisible()
  for (const card of ['Server', 'Database', 'Background work', 'Services', 'People']) {
    await expect(page.getByRole('region', { name: card })).toBeVisible()
  }
  // This run's own process (one, or web and jobs with E2E_SPLIT), with
  // its figures: the sampler's first sample comes at the server's start.
  const proc = page.getByRole('region', { name: /^(Hearth|Web)$/ })
  await expect(proc).toBeVisible({ timeout: 20_000 })
  await expect(proc.getByText('Goroutines', { exact: false })).toBeVisible()
  const server = page.getByRole('region', { name: 'Server' })
  await expect(server.getByText(/^\d+\.\d\d · \d+\.\d\d · \d+\.\d\d$/)).toBeVisible()
  await expect(page.getByRole('region', { name: 'People' }).getByText(/^\d+ now · \d+ in 24 h · \d+ in 7 days$/)).toBeVisible()
  await expect(page.getByRole('region', { name: 'Services' }).getByText('Mail server')).toBeVisible()
  // Nothing on the page is wider than the screen (a phone's 320 to 430 px).
  const over = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  expect(over).toBeLessThanOrEqual(0)
  await shot(page, info, 'system-1')

  if (!isPhone(info) && info.project.name === 'desktop') {
    // Every 10 s while open...
    const first = reads
    await expect.poll(() => reads, { timeout: 15_000 }).toBeGreaterThan(first)
    // ...and never once the section is closed.
    await page.goto('/admin/users')
    await expect(page.getByRole('heading', { name: 'Users', level: 1 })).toBeVisible()
    const left = reads
    await page.waitForTimeout(11_000)
    expect(reads).toBe(left)
  }
  expect(policy).toEqual([])
})

test('admin: the mail server and its test', async ({ page }, info) => {
  const policy = watchPolicy(page)
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/mail-server')
  await expect(page.getByRole('heading', { name: 'Mail server', level: 1 })).toBeVisible()
  const out = page.getByRole('region', { name: 'Outgoing mail' })
  // Where the settings come from, in words true of any deployment.
  await expect(out.getByText(/^Environment variables \(for example a \.env file\), read when Hearth starts/)).toBeVisible()
  await expect(out.getByText(/SOPS/)).toHaveCount(0)
  // Read-only: no field or switch changes the settings.
  await expect(out.getByRole('textbox')).toHaveCount(0)
  await expect(out.getByRole('switch')).toHaveCount(0)
  if (process.env.E2E_SMTP) {
    await expect(out.getByText('On', { exact: true })).toBeVisible()
    await expect(out.getByText(process.env.E2E_SMTP)).toBeVisible()
    await expect(out.getByText('MAIL_SMTP_TLS')).toBeVisible()
    const to = page.getByLabel('Send test mail to')
    await expect(to).toHaveValue('admin@hearth.test')
    await page.getByRole('button', { name: 'Send test mail' }).click()
    const answer = page.getByRole('status').filter({ hasText: /Sent|Refused/ })
    await expect(answer.getByText('Sent', { exact: true })).toBeVisible({ timeout: 30_000 })
    await expect(answer.getByText(/^250 /)).toBeVisible()
    await shot(page, info, 'mail-server-1-sent')
    // A placeholder address is refused before anything is sent.
    await to.fill('someone@example.com')
    await page.getByRole('button', { name: 'Send test mail' }).click()
    await expect(page.getByText('That address cannot receive mail')).toBeVisible()
  } else {
    await expect(out.getByText('Off', { exact: true })).toBeVisible()
    await expect(page.getByLabel('Send test mail to')).toHaveCount(0)
    await shot(page, info, 'mail-server-1-off')
  }
  // The rest of mail's administration, one link away.
  await page.getByRole('region', { name: 'More mail settings' }).getByRole('link', { name: 'Mailboxes' }).click()
  await expect(page.getByRole('heading', { name: 'Mailboxes', level: 1 })).toBeVisible()
  await page.goBack()
  await page.getByRole('region', { name: 'More mail settings' }).getByRole('link', { name: 'Mail policy' }).click()
  await expect(page.getByRole('heading', { name: 'Security', level: 1 })).toBeVisible()
  expect(policy).toEqual([])
})

test('someone not an admin sees neither', async ({ page, baseURL }, info) => {
  const name = unique(info, 'sysnot')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  for (const path of ['/api/v1/admin/system', '/api/v1/admin/mail-server']) {
    expect((await page.request.get(path)).status()).toBe(403)
  }
  await page.goto('/admin/system')
  await expect(page.getByRole('region', { name: 'Server' })).toHaveCount(0)
})

test('admin: the address of the page that offered the apps opens Administration', async ({ page }) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/apps')
  // Which apps the server offers has the address now (admin-apps.spec).
  await expect(page.getByRole('heading', { name: 'Apps', level: 1 })).toBeVisible()
  await expect(page.getByRole('link', { name: 'Get the apps' })).toHaveCount(0)
})
