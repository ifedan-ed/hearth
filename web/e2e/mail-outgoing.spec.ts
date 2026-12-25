// Administration, Mailboxes, Outgoing mail (internal/mailadmin
// outgoing.go) against the throwaway Hearth Mail: a relay typed, tested
// (nothing answers at it, said in plain words), saved and there after a
// reload without its password, then back to direct; and, with several
// domains, a relay for chosen ones. The projects share
// one mail server and its one routing, so each walks the screen with its
// own copy of the server's answers, and the desktop alone saves for
// real; TestMailAdminOutgoing sends mail through a relay. Screenshots
// mailoutgoing-*.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, isPhone, shot, signIn, signedIn } from './helpers'
import { needMail } from './mail'

const open = async (page: Page) => {
  await page.goto('/admin/mailboxes')
  await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Outgoing mail' }).click()
}

test('an admin sends people\'s mail through a relay, and directly again', async ({ page, baseURL }, info) => {
  needMail(!process.env.MAIL_TEST_JMAP_URL || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
  if (isPhone(info)) await standIn(page)
  const admin = await api(baseURL!, 'admin', adminPassword())
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await open(page)
    const goes = page.getByLabel('People\'s mail goes')
    await expect(goes).toHaveValue('direct')
    await expect(page.getByLabel('Server')).toHaveCount(0)
    await shot(page, info, 'mailoutgoing-direct')

    await goes.selectOption('Through a relay')
    await expect(page.getByLabel('Port')).toHaveValue('587')
    await page.getByLabel('Security').selectOption('TLS')
    await expect(page.getByLabel('Port')).toHaveValue('465')
    await page.getByLabel('Security').selectOption('STARTTLS')
    await expect(page.getByLabel('Port')).toHaveValue('587')
    await page.getByLabel('Server').fill('127.0.0.1')
    await page.getByLabel('Port').fill('1')
    await page.getByLabel('User name').fill('relay-user')
    await page.getByLabel('Password', { exact: true }).fill('relay-password')
    await page.getByRole('button', { name: 'Test connection' }).click()
    await expect(page.getByRole('alert')).toContainText('127.0.0.1 on port 1 refused the connection')
    await shot(page, info, 'mailoutgoing-test')

    await page.getByLabel('Server').fill('smtp.example.org')
    await page.getByLabel('Port').fill('587')
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()
    await page.reload()
    await open(page)
    await expect(goes).toHaveValue('relay')
    await expect(page.getByLabel('Server')).toHaveValue('smtp.example.org')
    await expect(page.getByLabel('User name')).toHaveValue('relay-user')
    const secret = page.getByLabel('Password', { exact: true })
    await expect(secret).toHaveValue('')
    await expect(secret).toHaveAttribute('placeholder', 'Saved')
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0)
    await expect(page.locator('.toast')).toHaveCount(0, { timeout: 10_000 })
    await shot(page, info, 'mailoutgoing-relay')

    await goes.selectOption('Directly')
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()
    await page.reload()
    await open(page)
    await expect(goes).toHaveValue('direct')
  } finally {
    if (!isPhone(info)) await admin.call('PUT', '/admin/mail/outgoing', { relays: [], replace: true })
    await admin.dispose()
  }
})

test('relays for chosen domains', async ({ page }, info) => {
  needMail(!process.env.MAIL_TEST_JMAP_URL || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
  const saved = await standIn(page, { relays: [], domains: ['example.org', 'shop.example.org', 'a-rather-long-name-for-a-school.example.org'] })
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await open(page)
  await page.getByLabel('People\'s mail goes').selectOption('Through a relay')
  await expect(page.getByLabel('For', { exact: true })).toHaveValue('all')
  await page.getByLabel('For', { exact: true }).selectOption('Chosen domains')
  await page.getByLabel('shop.example.org', { exact: true }).check()
  await page.getByLabel('Server').fill('smtp.one.example')
  await page.getByRole('button', { name: 'Add relay' }).click()
  const second = page.getByRole('region', { name: 'New relay' })
  await expect(second.getByLabel('For', { exact: true })).toHaveValue('all')
  await second.getByLabel('For', { exact: true }).selectOption('Chosen domains')
  // A domain goes through one relay.
  await expect(second.getByLabel('shop.example.org', { exact: true })).toBeDisabled()
  await second.getByLabel('For', { exact: true }).selectOption('All other domains')
  await second.getByLabel('Server').fill('smtp.two.example')
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0)
  await shot(page, info, 'mailoutgoing-domains')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  expect(saved).toMatchObject([{ relays: [
    { server: 'smtp.one.example', allDomains: false, domains: ['shop.example.org'] }, { server: 'smtp.two.example', allDomains: true, domains: [] },
  ] }])
  await page.getByRole('region', { name: 'smtp.two.example' }).getByRole('button', { name: 'Remove' }).click()
  await expect(page.getByLabel('Server')).toHaveCount(1)
  await expect(page.getByLabel('shop.example.org', { exact: true })).toBeChecked()
})

test('routing set by hand is shown, and replaced only when asked', async ({ page }, info) => {
  needMail(!process.env.MAIL_TEST_JMAP_URL || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
  const saved = await standIn(page, { relays: [], domains: ['example.org'], rules: ["rcpt_domain == 'example.net': 'partner'", "else: 'mx'"] })
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await open(page)
  await expect(page.getByText('Set by hand on the mail server')).toBeVisible()
  await expect(page.getByText("rcpt_domain == 'example.net': 'partner'")).toBeVisible()
  await expect(page.getByRole('button', { name: 'Save' })).toHaveCount(0)
  await shot(page, info, 'mailoutgoing-custom')
  await page.getByRole('button', { name: 'Replace' }).click()
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByLabel('People\'s mail goes')).toHaveValue('direct')
  await expect.poll(() => saved).toEqual([{ relays: [], replace: true }])
})

// standIn answers for the server's routing with a copy of its own, and
// gives what was saved to it.
async function standIn(page: Page, now: Record<string, unknown> = { relays: [], domains: ['example.org'] }) {
  const saved: { relays: Record<string, unknown>[] }[] = []
  await page.route('**/api/v1/admin/mail/outgoing', async (route) => {
    if (route.request().method() === 'GET') return route.fulfill({ json: now })
    const body = route.request().postDataJSON()
    saved.push(body)
    now = { domains: now.domains, relays: body.relays.map(({ password, ...r }: Record<string, unknown>, i: number) => ({ ...r, name: `hearth-relay-${i + 1}`, hasPassword: !!password })) }
    return route.fulfill({ status: 204 })
  })
  return saved
}
