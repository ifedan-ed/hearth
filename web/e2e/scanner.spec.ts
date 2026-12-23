// The virus scan as people and admins see it. Needs the stand-in clamd
// (E2E_CLAMD=1: web/playwright.config.ts picks its two ports,
// scripts/e2e-server.sh starts it).
//
// - The outage: the notice appears by itself when clamd stays silent past
//   the wait (CLAMAV_RETRY_SECONDS, 3 s here), leads to Administration's
//   Virus scan section, and goes by itself when clamd is back; ordinary
//   people never see it; in strict mode an upload during the outage is
//   refused while one after it goes through.
// - The background mode (the default): a file is everyone's at once,
//   whether its check has run or not; a virus found after the upload
//   warns (the owner told, a mark everyone sees) and holds nothing back;
//   the owner deletes from the file's details (to the trash, marked there,
//   marked again when restored), admins delete or ignore in the Virus scan
//   section, and set the mode and the largest file.
import { expect, test, request, type Page, type TestInfo } from '@playwright/test'
import { adminPassword, api, makeUser, password, shot, signIn, signedIn, unique, placeShare } from './helpers'

const EICAR = String.raw`X5O!P%@AP[4\PZX54(P^)7CC)7}$EICAR-STANDARD-ANTIVIRUS-TEST-FILE!$H+H*`

// scanMode sets the scan's mode as the admin (the largest file at 100 MB).
async function scanMode(baseURL: string, mode: 'off' | 'background' | 'strict') {
  const admin = await api(baseURL, 'admin', adminPassword())
  await admin.call('PUT', '/admin/scan/settings', { mode, maxBytes: 100 * 1024 * 1024 })
  await admin.dispose()
}

// person makes an account and signs it in through the API, for setting up.
async function person(baseURL: string, info: TestInfo, base: string) {
  const name = unique(info, base)
  const u = await makeUser(baseURL, name)
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })
  const h = { 'X-CSRF-Token': (await res.json()).csrf as string }
  return {
    name, id: u.id,
    mkdir: (path: string) => ctx.post('/api/v1/files/folder', { data: { path }, headers: h }),
    put: async (path: string, body: string | Buffer) => {
      const r = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data: body, headers: h })
      expect(r.status(), await r.text()).toBe(200)
      return r.json() as Promise<{ checking?: string }>
    },
    share: async (body: Record<string, unknown>) => {
      const r = await ctx.post('/api/v1/shares', { data: body, headers: h })
      expect(r.status(), await r.text()).toBe(201)
      return (await r.json()) as { id: number; url: string }
    },
    notes: async () => (await (await ctx.get('/api/v1/notifications')).json()) as { items: { subject: string }[] },
    dispose: () => ctx.dispose(),
  }
}

// row is a file's row in the Files list.
const row = (page: Page, name: string) => page.getByRole('row').filter({ has: page.getByRole('link', { name, exact: true }) })

const port = Number(process.env.E2E_CLAMD_PORT ?? 0)
const control = Number(process.env.E2E_CLAMD_CONTROL_PORT ?? 0)

// clamd switches the stand-in clamd off or on.
async function clamd(on: boolean) {
  const ctx = await request.newContext()
  const r = await ctx.post(`http://127.0.0.1:${control}/${on ? 'on' : 'off'}`)
  expect(r.ok()).toBe(true)
  await ctx.dispose()
}

// upload puts a small file through the API as the person, and returns the
// answer's status.
async function upload(baseURL: string, login: string, path: string) {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const r = await ctx.post('/api/v1/auth/signin', { data: { login, password } })
  const csrf = (await r.json()).csrf as string
  const res = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, {
    // Each upload its own content: a content scanned before is not
    // scanned again (the verdict memory), so it would not need clamd.
    data: Buffer.from('a small test file ' + path + ' ' + Date.now()), headers: { 'X-CSRF-Token': csrf, 'Content-Type': 'text/plain' } })
  await ctx.dispose()
  return res.status()
}

test.skip(!port, 'E2E_CLAMD=1 not set: no stand-in clamd')

test.afterEach(async ({ baseURL }) => {
  await clamd(true)
  await scanMode(baseURL!, 'background')
})

test('admins see the scanner outage come and go', async ({ browser, page, baseURL }, info) => {
  // Strict mode: uploads wait for clamd and are refused without it.
  await scanMode(baseURL!, 'strict')
  const name = unique(info, 'sam')
  await makeUser(baseURL!, name)
  const person = await browser.newPage({ viewport: page.viewportSize()! })
  await signIn(person, name, password)
  await signedIn(person)

  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  const banner = page.getByRole('alert').filter({ hasText: 'Virus scanner not answering' })
  await expect(banner).toBeHidden()

  await clamd(false)
  // The watch looks every 10 s and declares after the 3 s wait.
  await expect(banner).toBeVisible({ timeout: 30_000 })
  await expect(banner.getByRole('link', { name: 'Details' })).toBeVisible()
  await shot(page, info, 'scanner-1-banner')
  // Not for ordinary people.
  await expect(person.getByText('Virus scanner not answering')).toBeHidden()

  // An upload now is refused at once.
  const t0 = Date.now()
  expect(await upload(baseURL!, name, '/during.txt')).toBeGreaterThanOrEqual(500)
  expect(Date.now() - t0).toBeLessThan(5_000)

  // The notice survives a reload (the event stream's hello) and leads to
  // the section.
  await page.reload()
  await expect(banner).toBeVisible()
  await banner.getByRole('link', { name: 'Details' }).click()
  await expect(page.getByRole('heading', { name: 'Virus scan', level: 1 })).toBeVisible()
  await expect(page.getByText('Not answering: uploads refused')).toBeVisible()
  await expect(page.getByText('Silent since')).toBeVisible()
  await shot(page, info, 'scanner-2-section-out')

  await clamd(true)
  await expect(banner).toBeHidden({ timeout: 30_000 })
  await page.reload()
  await expect(page.getByText('Answering', { exact: true })).toBeVisible()
  await expect(page.getByText('ClamAV stand-in/1')).toBeVisible()
  await shot(page, info, 'scanner-3-section-back')
  expect(await upload(baseURL!, name, '/after.txt')).toBeLessThan(300)
  await person.close()
})

test('a file is everyone\'s at once, its check run or not', async ({ browser, page, baseURL }, info) => {
  test.setTimeout(150_000)
  const dan = await person(baseURL!, info, 'dan')
  const eve = await person(baseURL!, info, 'eve')
  await dan.mkdir('/Plans')
  const toEve = await dan.share({ path: '/Plans', type: 'user', withId: eve.id, permissions: 31 })
  await placeShare(baseURL!, eve.name, toEve.id)
  const link = await dan.share({ path: '/Plans', type: 'link' })
  // clamd away: the check cannot run.
  await clamd(false)
  const body = 'Agenda for Monday ' + Date.now()
  await dan.put('/Plans/agenda.txt', body)

  await signIn(page, eve.name, password)
  await signedIn(page)
  await page.goto('/files/all/Plans')
  await expect(row(page, 'agenda.txt')).toBeVisible()
  await expect(row(page, 'agenda.txt').locator('.badge-warn')).toHaveCount(0)
  await row(page, 'agenda.txt').getByRole('link', { name: 'agenda.txt', exact: true }).click()
  await expect(page.getByText(body)).toBeVisible()
  await shot(page, info, 'scan-1-other-opens-at-once')
  const visitor = await browser.newPage({ viewport: page.viewportSize()! })
  await visitor.goto(link.url)
  await expect(visitor.getByText('agenda.txt').first()).toBeVisible()
  await shot(visitor, info, 'scan-2-link-at-once')
  await Promise.all([visitor.close(), dan.dispose(), eve.dispose()])
})

test('a virus found: warned, readable, deleted or ignored', async ({ browser, page, baseURL }, info) => {
  test.setTimeout(150_000)
  const dan = await person(baseURL!, info, 'dan')
  const eve = await person(baseURL!, info, 'eve')
  await dan.mkdir('/Box')
  const toEve = await dan.share({ path: '/Box', type: 'user', withId: eve.id, permissions: 1 })
  await placeShare(baseURL!, eve.name, toEve.id)
  // Contents of their own (the stand-in finds EICAR anywhere).
  await dan.put('/Box/report.pdf', EICAR + ' ' + dan.name)
  await dan.put('/Box/holiday.jpg', EICAR + ' holiday ' + dan.name)
  await expect.poll(async () => (await dan.notes()).items.filter((n) => n.subject.startsWith('A virus was found')).length, { timeout: 90_000 }).toBe(2)

  // Another person who sees the folder sees the mark, and can still open the file.
  const other = await browser.newPage({ viewport: page.viewportSize()!, colorScheme: 'dark' })
  await signIn(other, eve.name, password)
  await signedIn(other)
  await other.goto('/files/all/Box')
  await expect(row(other, 'report.pdf').getByText('Virus found')).toBeVisible()
  await shot(other, info, 'scan-3-other-sees-the-mark-dark')

  // The owner: told, marked, and deletes from the file's details.
  await signIn(page, dan.name, password)
  await signedIn(page)
  await page.goto('/files/all/Box')
  await expect(row(page, 'report.pdf').getByText('Virus found')).toBeVisible()
  await expect(page.getByRole('button', { name: /Notifications, \d+ unread/ })).toBeVisible()
  await shot(page, info, 'scan-4-owner-marked')
  await row(page, 'report.pdf').getByRole('button', { name: 'Actions for report.pdf' }).click()
  await page.getByRole('menuitem', { name: /Details/ }).click()
  const details = page.getByRole('complementary', { name: 'Details' })
  await expect(details.getByText('Virus found')).toBeVisible()
  await shot(page, info, 'scan-5-owner-details')
  await details.getByRole('button', { name: 'Delete' }).click()
  await expect(row(page, 'report.pdf')).toHaveCount(0)
  // In the trash, marked; restored, marked again.
  await page.goto('/files/trash')
  // The trash lists its items as rows of a grid since it selects as
  // every list does (ui/selection).
  const trashed = page.getByRole('grid', { name: 'Trash' }).getByRole('row').filter({ hasText: 'report.pdf' })
  await expect(trashed.getByText('Virus found')).toBeVisible()
  await shot(page, info, 'scan-5b-trash-marked')
  await trashed.getByRole('button', { name: 'Restore report.pdf' }).click()
  // The row leaves the trash only once the restore has answered (the
  // trash reloads after it). Wait for that before leaving: a page load
  // cancels a request still in flight, and Safari's engine did ("Load
  // request cancelled" in the trace), so the file stayed in the trash.
  await expect(trashed).toHaveCount(0)
  await page.goto('/files/all/Box')
  await expect(row(page, 'report.pdf').getByText('Virus found')).toBeVisible()
  // Deleted again, so the admins' list below has only holiday.jpg.
  await row(page, 'report.pdf').getByRole('button', { name: 'Actions for report.pdf' }).click()
  await page.getByRole('menuitem', { name: /Details/ }).click()
  await page.getByRole('complementary', { name: 'Details' }).getByRole('button', { name: 'Delete' }).click()
  await expect(row(page, 'report.pdf')).toHaveCount(0)

  // Admins: the section, in light and dark; Ignore the other finding.
  const admin = await browser.newPage({ viewport: page.viewportSize()! })
  await signIn(admin, 'admin', adminPassword())
  await signedIn(admin)
  await admin.goto('/admin/scan')
  const found = admin.getByRole('region', { name: 'Viruses found' })
  const item = (name: string) => found.getByRole('listitem').filter({ hasText: dan.name }).filter({ has: admin.getByText(name, { exact: true }) })
  await expect(item('holiday.jpg')).toBeVisible()
  await expect(item('report.pdf')).toHaveCount(0)
  await shot(admin, info, 'scan-6-admin')
  await admin.emulateMedia({ colorScheme: 'dark' })
  await shot(admin, info, 'scan-7-admin-dark')
  await admin.emulateMedia({ colorScheme: 'light' })
  await item('holiday.jpg').getByRole('button', { name: 'Ignore' }).click()
  await expect(item('holiday.jpg')).toHaveCount(0)
  await other.reload()
  await expect(row(other, 'holiday.jpg')).toBeVisible()
  await expect(row(other, 'holiday.jpg').getByText('Virus found')).toHaveCount(0)
  await Promise.all([admin.close(), other.close(), dan.dispose(), eve.dispose()])
})

test('admins set the mode and the largest file to scan', async ({ page }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/scan')
  const mode = page.getByLabel('Scan uploads')
  await expect(mode).toHaveValue('background')
  await mode.selectOption('strict')
  await page.getByLabel('Largest file to scan, in MB').fill('250')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  await page.reload()
  await expect(page.getByLabel('Scan uploads')).toHaveValue('strict')
  await expect(page.getByLabel('Largest file to scan, in MB')).toHaveValue('250')
  await expect(page.getByRole('button', { name: 'Save' })).toBeHidden()
  await shot(page, info, 'scan-9-admin-settings')
})
