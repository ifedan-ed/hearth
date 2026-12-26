// Administration, Mailboxes, Mail flow (internal/mailadmin) against the
// throwaway Hearth Mail, with real mail: a message that cannot go out is
// listed with its reason, tried now and cancelled; what happened to a
// message is found by address; a domain's check names the records to set;
// a blocked address is let in and always allowed; the alarm is switched.
// A mail server that does not answer is said to be so. Each project uses
// addresses of its own, as they share one mail server. Screenshots
// mailflow-*.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, isPhone, shot, shotThemes, signIn, signedIn } from './helpers'
import { boxes, jmap, jmapBase, jmapSession, needHearthMail, needMail } from './mail'

const open = async (page: Page, view?: string) => {
  await page.goto('/admin/mailboxes?tab=flow')
  await expect(page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Mail flow' })).toHaveAttribute('aria-selected', 'true')
  if (view) await page.getByRole('tablist', { name: 'Mail flow' }).getByRole('tab', { name: view }).click()
}

/** One call of the mail server's own management API. */
async function manage(method: string, args: Record<string, unknown>) {
  const r = await fetch(`${jmapBase()}/jmap/`, {
    method: 'POST', headers: { Authorization: `Bearer ${process.env.MAIL_TEST_ADMIN_TOKEN}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ using: ['urn:ietf:params:jmap:core', 'urn:hearth-mail:jmap'], methodCalls: [[method, args, '0']] }),
  })
  return (await r.json()).methodResponses[0][1]
}

const sideways = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth - innerWidth)

test.beforeEach(async ({ page }) => {
  needMail(!process.env.MAIL_TEST_JMAP_URL || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
  needHearthMail('the queue, the records of delivery and the check are its own')
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
})

test('mail that waits, and what happened to it', async ({ page }, info) => {
  const [from, , to] = boxes()
  const mark = `${info.project.name}-${Date.now().toString(36)}`
  const late = `late-${mark}@late.example.net`
  // Sent as a person's mail program does, to a mailbox here and to a
  // server that never answers.
  const accountId = await jmapSession(from!)
  const ids = await jmap(from!, [
    ['Identity/get', { accountId, ids: null }, 'i'],
    ['Mailbox/get', { accountId, ids: null, properties: ['role'] }, 'm'],
  ])
  const inbox = ids.m.list.find((m: { role: string }) => m.role === 'inbox').id
  await jmap(from!, [
    ['Email/set', { accountId, create: { e: { mailboxIds: { [inbox]: true }, from: [{ email: from!.login }], to: [{ email: to!.login }, { email: late }], subject: `Secret ${mark}`,
      bodyStructure: { type: 'text/plain', partId: 't' }, bodyValues: { t: { value: 'Hello' } } } } }, 'e'],
    ['EmailSubmission/set', { accountId, create: { s: { emailId: '#e', identityId: ids.i.list[0].id } } }, 's'],
  ])

  await open(page)
  const item = page.getByRole('listitem').filter({ hasText: late })
  await expect(async () => {
    await page.getByRole('button', { name: 'Refresh' }).click()
    await expect(item).toContainText(/mx\.late|time|connect/i, { timeout: 2_000 })
  }).toPass({ timeout: 60_000 })
  expect(await sideways(page)).toBeLessThanOrEqual(0)
  await shotThemes(page, info, 'mailflow-waiting')
  await item.getByRole('button').click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByRole('list', { name: 'Recipients' })).toContainText('Tried')
  await shot(page, info, 'mailflow-waiting-one')

  // On record: delivered here, waiting there, and never its subject.
  await dialog.getByRole('button', { name: isPhone(info) ? 'Back' : 'Close' }).click()
  await page.getByRole('tab', { name: 'Messages' }).click()
  await page.getByLabel('Address').fill(late)
  await expect(async () => {
    await page.getByRole('button', { name: 'Search', exact: true }).last().click()
    await expect(page.getByRole('listitem').filter({ hasText: late })).toContainText('Waiting', { timeout: 3_000 })
  }).toPass({ timeout: 60_000 })
  await expect(page.locator('body')).not.toContainText('Secret')
  await shotThemes(page, info, 'mailflow-messages')
  await page.getByRole('listitem').filter({ hasText: late }).getByRole('button').click()
  await expect(dialog.getByRole('list', { name: 'Recipients' })).toContainText('Delivered')
  await expect(dialog.getByRole('region', { name: 'Steps' })).toContainText('mx.late.example.net')
  await shot(page, info, 'mailflow-message')
  await dialog.getByRole('button', { name: isPhone(info) ? 'Back' : 'Close' }).click()
  await page.getByLabel('Address').fill('nobody-ever@example.org')
  await page.getByRole('button', { name: 'Search', exact: true }).last().click()
  await expect(page.getByText('No messages')).toBeVisible()

  // Tried now, then cancelled.
  await page.getByRole('tab', { name: 'Waiting' }).click()
  await item.getByRole('button').click()
  await dialog.getByRole('button', { name: 'Try now' }).click()
  await expect(page.getByText('Trying now')).toBeVisible()
  await dialog.getByRole('button', { name: 'Cancel message' }).click()
  await page.getByRole('dialog').last().getByRole('button', { name: 'Cancel message' }).click()
  await expect(page.getByText('Message cancelled')).toBeVisible()
  await expect(item).toHaveCount(0)
})

test('a domain is checked', async ({ page }, info) => {
  await open(page, 'Domain check')
  await page.getByRole('button', { name: 'Check now' }).click()
  const found = page.getByRole('region', { name: 'Check of example.org' })
  await expect(found.getByRole('listitem', { name: 'Mail server (MX)' })).toBeVisible({ timeout: 40_000 })
  await expect(found.getByRole('listitem', { name: 'Block lists' })).toBeVisible()
  expect(await sideways(page)).toBeLessThanOrEqual(0)
  await shotThemes(page, info, 'mailflow-check')
})

test('a blocked address is let in, and always allowed', async ({ page }, info) => {
  const n = { desktop: 20, phone: 60 }[info.project.name] ?? 100
  const [one, two] = [`203.0.113.${n}`, `203.0.113.${n + 1}`]
  const expiresAt = new Date(Date.now() + 3600_000).toISOString().replace(/\.\d+Z/, 'Z')
  await manage('x:BlockedIp/set', { create: { a: { address: one, reason: 'authFailure', expiresAt }, b: { address: two, reason: 'portScanning', expiresAt } } })
  await open(page, 'Blocked')
  const row = (a: string) => page.getByRole('region', { name: 'Blocked now' }).getByRole('listitem').filter({ hasText: a })
  await expect(row(one)).toContainText('Too many wrong passwords')
  await expect(row(two)).toContainText('Looked for weak spots')
  expect(await sideways(page)).toBeLessThanOrEqual(0)
  await shotThemes(page, info, 'mailflow-blocked')
  await page.getByRole('button', { name: `Let ${one} in` }).click()
  await expect(row(one)).toHaveCount(0)
  await page.getByRole('button', { name: `Always allow ${two}` }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Always allow' }).click()
  const allowed = page.getByRole('region', { name: 'Always allowed' })
  await expect(allowed.getByRole('listitem').filter({ hasText: two })).toBeVisible()
  await expect(row(two)).toHaveCount(0)
  await page.getByRole('button', { name: `Remove ${two}` }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click()
  await expect(allowed.getByRole('listitem').filter({ hasText: two })).toHaveCount(0)
  await page.getByLabel('IP address').fill('not an address')
  await page.getByRole('button', { name: 'Add' }).click()
  await expect(page.getByRole('alert')).toContainText('Enter an IP address')
})

test('the alarm, and a mail server that does not answer', async ({ page, baseURL }, info) => {
  // The switch is one for the whole server: the desktop alone moves it.
  if (!isPhone(info)) {
    const admin = await api(baseURL!, 'admin', adminPassword())
    try {
      await open(page)
      const alarm = page.getByRole('switch', { name: 'Tell administrators when mail stops' })
      await expect(alarm).toBeChecked()
      await alarm.click()
      await expect(alarm).not.toBeChecked()
      await page.reload()
      await expect(alarm).not.toBeChecked()
    } finally {
      await admin.call('PUT', '/admin/mail/alarm', { enabled: true })
      await admin.dispose()
    }
  }
  const away = { status: 502, contentType: 'application/json', body: JSON.stringify({ status: 502, code: 'mail_unavailable', message: 'Hearth Mail did not answer' }) }
  await page.route('**/api/v1/admin/mail/waiting', (r) => r.fulfill(away))
  await page.route('**/api/v1/admin/mail/alarm', (r) => r.fulfill({ json: { enabled: true, mails: true, troubles: [
    { kind: 'down', text: 'Hearth Mail does not answer: no mail comes in or goes out', since: '2026-12-26T07:12:00Z' }] } }))
  await open(page)
  await expect(page.getByRole('list', { name: 'Troubles' })).toContainText('does not answer')
  await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible()
  expect(await sideways(page)).toBeLessThanOrEqual(0)
  await shotThemes(page, info, 'mailflow-trouble')
  await page.unroute('**/api/v1/admin/mail/waiting')
  await page.getByRole('button', { name: 'Try again' }).click()
  await expect(page.getByRole('button', { name: 'Refresh' })).toBeVisible()
})
