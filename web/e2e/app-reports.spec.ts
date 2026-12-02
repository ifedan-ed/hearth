// Administration, Problem reports (internal/appreports): a member's
// native app sends a report through the API with its own session (a
// Bearer token, as the apps sign in); the admin sees it in the list with
// who sent it, the app's platform, version, build and device and the text
// in monospace, and deletes it. Each project makes its own member, so
// parallel runs never see each other's reports go. Desktop, phone and
// iPhone; on phones the mobile audit's rules too. Screenshots
// app-reports-*.
import { expect, request, test } from '@playwright/test'
import { adminPassword, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { audit } from './phone-audit'

// sendReport signs in as the native app does and posts one report.
async function sendReport(baseURL: string, login: string, report: Record<string, unknown>) {
  const app = await request.newContext({ baseURL, extraHTTPHeaders: { 'X-Hearth-Client': 'app' } })
  const res = await app.post('/api/v1/auth/signin', { data: { login, password } })
  expect(res.status(), await res.text()).toBe(200)
  const token = (await res.json()).token as string
  const sent = await app.post('/api/v1/apps/native/reports', { data: report, headers: { Authorization: `Bearer ${token}` } })
  expect(sent.status(), await sent.text()).toBe(201)
  await app.dispose()
}

test('an admin reads and deletes a problem report', async ({ page, baseURL }, info) => {
  const who = unique(info, 'rp')
  await makeUser(baseURL!, who, { displayName: `Riley ${who}` })
  const text = `Sync stopped (${who})\nkind: files.upload\ncode: 507 insufficient_storage\nretries: 3`
  await sendReport(baseURL!, who, { platform: 'ios', version: '1.4.0', build: 12, device: 'iPhone', text })

  await watchPolicy(page)
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/app-reports')
  await expect(page.getByRole('heading', { name: 'Problem reports', level: 1 })).toBeVisible()
  const row = page.getByRole('list', { name: 'Problem reports' }).getByRole('listitem').filter({ hasText: `Riley ${who}` })
  await expect(row).toContainText('iOS 1.4.0 (12) · iPhone')
  // The text as sent, lines kept, in monospace.
  const block = row.locator('pre')
  await expect(block).toHaveText(text)
  expect(await block.evaluate((e) => getComputedStyle(e).fontFamily)).toMatch(/mono/i)
  await shot(page, info, 'app-reports')
  if (isPhone(info)) expect(await audit(page, info, 'admin-app-reports')).toEqual([])

  await row.getByRole('button', { name: 'Delete' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await expect(row).toHaveCount(0)
})
