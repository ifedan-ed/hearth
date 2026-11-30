// Sync devices: a device connected through the browser (docs/sync-api.md
// section 3), from a signed-out browser through sign-in to the "Connect a
// device" page: allowed with one press (the ordinary way), or with the
// code a device without a browser shows; and Settings, Devices listing
// and removing it.
import { createHash, randomBytes } from 'node:crypto'
import { expect, request, test, type APIRequestContext, type Page } from '@playwright/test'
import { gotoSettings, makeUser, password, shot, signedIn, unique } from './helpers'

const sync = { 'X-Hearth-Sync-Api': '1' }

// startGrant is the device's first step: a grant bound to a verifier it
// keeps. A browser grant has no code; a code grant (approval left out, as
// a device without a browser asks) has one.
async function startGrant(device: APIRequestContext, name: string, approval?: 'browser') {
  const verifier = randomBytes(32).toString('base64url')
  const challenge = createHash('sha256').update(verifier).digest('base64url')
  const res = await device.post('/api/v1/sync/device/grants', { headers: sync, data: { name, platform: 'linux', client: 'hearth-sync/0.1.0', challenge, approval } })
  expect(res.status(), await res.text()).toBe(201)
  const g = await res.json()
  return { grant: g.grant as string, code: g.code as string | undefined, path: new URL(g.verifyUrl).pathname, verifier }
}

// collect polls for the token as the device does.
async function collect(device: APIRequestContext, grant: string, verifier: string) {
  const res = await device.post('/api/v1/sync/device/token', { headers: sync, data: { grant, verifier } })
  expect(res.status(), await res.text()).toBe(200)
  return (await res.json()).token as string
}

// refused polls a grant that was cancelled or denied: the device hears
// so, and the grant no longer counts against the five an address may have
// open (every project of a run comes from one address).
async function refused(device: APIRequestContext, grant: string, verifier: string) {
  const res = await device.post('/api/v1/sync/device/token', { headers: sync, data: { grant, verifier } })
  expect(res.status(), await res.text()).toBe(403)
  expect((await res.json()).code).toBe('grant_denied')
}

// signIn fills the sign-in page a signed-out visitor is sent through.
async function signIn(page: Page, name: string) {
  await page.getByLabel('Username or email').fill(name)
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
}

// inside: nothing of the card sticks out of it or the window, and the two
// buttons do not overlap (a long device name, a narrow phone).
async function inside(page: Page) {
  const card = (await page.locator('.connect-card').boundingBox())!
  const width = page.viewportSize()!.width
  expect(card.x).toBeGreaterThanOrEqual(0)
  expect(card.x + card.width).toBeLessThanOrEqual(width)
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)
  const boxes = await Promise.all(['Cancel', 'Allow'].map(async (n) => (await page.getByRole('button', { name: n, exact: true }).boundingBox())!))
  for (const b of boxes) {
    expect(b.x).toBeGreaterThanOrEqual(card.x)
    expect(b.x + b.width).toBeLessThanOrEqual(card.x + card.width + 0.5)
    expect(b.height).toBeGreaterThanOrEqual(page.viewportSize()!.width < 720 ? 44 : 30)
  }
  expect(boxes[0].x + boxes[0].width).toBeLessThanOrEqual(boxes[1].x)
}

test('allow a device in the browser', async ({ page, baseURL }, info) => {
  const name = unique(info, 'ab')
  await makeUser(baseURL!, name)
  const device = await request.newContext({ baseURL })
  const g = await startGrant(device, 'Daniels-Laptop', 'browser')
  expect(g.code).toBeUndefined()
  // The device opens the browser at its page; signed out, the person signs
  // in first, then lands on it.
  await page.goto(g.path)
  await signIn(page, name)
  await expect(page.getByRole('heading', { name: 'Connect a device' })).toBeVisible()
  await expect(page.getByText('Daniels-Laptop')).toBeVisible()
  await expect(page.getByText('Linux · hearth-sync/0.1.0')).toBeVisible()
  // Where the request came from and when; this browser's own address, so
  // no caution.
  await expect(page.locator('.connect-from')).toContainText(/From\s*(127\.0\.0\.1|::1)/)
  await expect(page.locator('.connect-from')).toContainText(/Requested\s*\S+/)
  await expect(page.getByText('This request came from another network than this browser')).toHaveCount(0)
  await expect(page.getByText('Allow only if you started this on your device just now')).toBeVisible()
  // Nothing to type, and nothing allowed by a stray key: no code field,
  // and neither button has the focus when the page opens.
  await expect(page.getByLabel('Code on the device')).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Connect', exact: true })).toHaveCount(0)
  expect(await page.evaluate(() => document.activeElement?.tagName)).not.toBe('BUTTON')
  await inside(page)
  await page.keyboard.press('Enter')
  await shot(page, info, '90-connect-allow')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, '91-connect-allow-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  // Opening the page and a stray Enter allowed nothing: the device is
  // still waiting.
  const waiting = await device.post('/api/v1/sync/device/token', { headers: sync, data: { grant: g.grant, verifier: g.verifier } })
  expect(waiting.status()).toBe(202)
  await page.getByRole('button', { name: 'Allow', exact: true }).click()
  await expect(page.getByText('Connected. You can close this page.')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Allow', exact: true })).toHaveCount(0)
  // The outcome stands 24 px below the device's line, as the form did
  // (a later margin: 0 once put it right under it).
  const gap = await page.evaluate(() => {
    const dev = document.querySelector('.connect-device')!.getBoundingClientRect()
    return document.querySelector('.connect-ended')!.getBoundingClientRect().top - dev.bottom
  })
  expect(gap).toBeCloseTo(24, 0)
  await shot(page, info, '92-connect-allowed')
  await page.waitForTimeout(1100) // the poll's interval, less its second of slack
  const token = await collect(device, g.grant, g.verifier)
  expect(token).toMatch(/^hsd_[A-Za-z0-9_-]{43}$/)
  // The link again: spent, and it offers nothing.
  await page.goto(g.path)
  await expect(page.getByText('This link is no longer valid')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Allow', exact: true })).toHaveCount(0)

  // Cancelled on the page: the device is told so.
  const g2 = await startGrant(device, 'Not mine', 'browser')
  await page.goto(g2.path)
  await page.getByRole('button', { name: 'Cancel' }).click()
  await expect(page.getByText('Cancelled')).toBeVisible()
  await shot(page, info, '92b-connect-cancelled')
  await refused(device, g2.grant, g2.verifier)
  // A link that is no longer valid.
  await page.goto('/connect/g_AAAAAAAAAAAAAAAAAAAAAA')
  await expect(page.getByText('This link is no longer valid')).toBeVisible()
  await device.dispose()
})

test('a request from another network is cautioned, and one decided elsewhere says so', async ({ page, context, baseURL }, info) => {
  const name = unique(info, 'an')
  await makeUser(baseURL!, name)
  const device = await request.newContext({ baseURL })
  // The longest name a device may have, in one unbroken word.
  const g = await startGrant(device, 'W'.repeat(64), 'browser')
  // The test's device and browser share one address; the page is given
  // the answer a request from elsewhere gets (the server's side of it is
  // TestCBrowser's).
  await page.route(`**/api/v1/security/device-grants/${g.grant}`, async (route) => {
    const res = await route.fetch()
    await route.fulfill({ response: res, json: { ...(await res.json()), address: '2001:db8:85a3:8d3:1319:8a2e:370:7348', sameAddress: false } })
  })
  await page.goto(g.path)
  await signIn(page, name)
  await expect(page.getByText('This request came from another network than this browser')).toBeVisible()
  await expect(page.getByText('2001:db8:85a3:8d3:1319:8a2e:370:7348')).toBeVisible()
  await inside(page)
  await shot(page, info, '90c-connect-caution')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, '90d-connect-caution-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  // Cancelled in another tab meanwhile: Allow here connects nothing and
  // the page says what became of the request.
  const other = await context.newPage()
  await other.goto(g.path)
  await other.getByRole('button', { name: 'Cancel' }).click()
  await expect(other.getByText('Cancelled')).toBeVisible()
  await other.close()
  await page.getByRole('button', { name: 'Allow', exact: true }).click()
  await expect(page.getByText('Cancelled')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Allow', exact: true })).toHaveCount(0)
  await gotoSettings(page, 'Devices')
  await expect(page.getByText('No devices')).toBeVisible()
  await refused(device, g.grant, g.verifier)

  // Allowed in one tab and collected by the device, which ends the
  // request on the server: Allow in a tab left open says the link is no
  // longer valid, not that the person must start again.
  const g2 = await startGrant(device, 'Two tabs', 'browser')
  await page.goto(g2.path)
  await expect(page.getByRole('button', { name: 'Allow', exact: true })).toBeVisible()
  const second = await context.newPage()
  await second.goto(g2.path)
  await second.getByRole('button', { name: 'Allow', exact: true }).click()
  await expect(second.getByText('Connected. You can close this page.')).toBeVisible()
  await second.close()
  await collect(device, g2.grant, g2.verifier)
  await page.getByRole('button', { name: 'Allow', exact: true }).click()
  await expect(page.getByText('This link is no longer valid')).toBeVisible()
  await expect(page.getByText('This request has expired')).toHaveCount(0)
  await device.dispose()
})

test('connect a device without a browser by its code', async ({ page, baseURL }, info) => {
  const name = unique(info, 'cd')
  await makeUser(baseURL!, name)
  const device = await request.newContext({ baseURL })
  const g = await startGrant(device, 'build-server')
  await page.goto(g.path)
  await signIn(page, name)
  await expect(page.getByRole('heading', { name: 'Connect a device' })).toBeVisible()
  await expect(page.getByText('build-server')).toBeVisible()
  await expect(page.locator('.connect-from')).toContainText('From')
  // The page never shows the code: the person types what the device
  // shows. There is no Allow here: a code grant is not allowed without it.
  await expect(page.getByText(g.code!)).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Allow', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Connect', exact: true })).toBeDisabled()
  await shot(page, info, '93-connect-code')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, '93b-connect-code-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  await page.getByLabel('Code on the device').fill('AAAA-0000')
  await page.getByRole('button', { name: 'Connect', exact: true }).click()
  await expect(page.getByText('That is not the code the device shows')).toBeVisible()
  await shot(page, info, '93c-connect-code-wrong')
  // Typed as people type: lower case, a space for the dash.
  await page.getByLabel('Code on the device').fill(g.code!.toLowerCase().replace('-', ' '))
  await page.getByRole('button', { name: 'Connect', exact: true }).click()
  await expect(page.getByText('Connected. You can close this page.')).toBeVisible()
  const token = await collect(device, g.grant, g.verifier)
  expect(token).toMatch(/^hsd_[A-Za-z0-9_-]{43}$/)

  // The fifth wrong code refuses the request.
  const g2 = await startGrant(device, 'build-server-2')
  await page.goto(g2.path)
  for (let i = 0; i < 5; i++) {
    await page.getByLabel('Code on the device').fill('AAAA-000' + i)
    await page.getByRole('button', { name: 'Connect', exact: true }).click()
    if (i < 4) await expect(page.getByText('That is not the code the device shows')).toBeVisible()
  }
  await expect(page.getByText('Too many wrong codes. Start again on the device.')).toBeVisible()
  await refused(device, g2.grant, g2.verifier)
  await device.dispose()
})

test('the devices list', async ({ page, baseURL }, info) => {
  const name = unique(info, 'dl')
  await makeUser(baseURL!, name)
  const device = await request.newContext({ baseURL })
  await page.goto('/')
  await signIn(page, name)
  await signedIn(page)
  await gotoSettings(page, 'Devices')
  await expect(page.getByText('No devices')).toBeVisible()
  // Two devices, allowed on their pages; one has been used.
  for (const dev of ['Work laptop', 'Home desktop with a rather long name']) {
    const g = await startGrant(device, dev, 'browser')
    await page.goto(g.path)
    await page.getByRole('button', { name: 'Allow', exact: true }).click()
    await expect(page.getByText('Connected. You can close this page.')).toBeVisible()
    const token = await collect(device, g.grant, g.verifier)
    if (dev === 'Work laptop') {
      const r = await device.get('/api/v1/sync/mounts', { headers: { ...sync, Authorization: `Bearer ${token}` } })
      expect(r.status()).toBe(200)
    }
  }
  await gotoSettings(page, 'Devices')
  await expect(page.getByText('Work laptop')).toBeVisible()
  await expect(page.getByText(/Linux · Just now · /)).toBeVisible()
  await expect(page.getByText(/Linux · Not used yet/)).toBeVisible()
  await shot(page, info, '94-devices')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, '95-devices-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  const row = page.getByRole('listitem').filter({ hasText: 'Work laptop' })
  await row.getByRole('button', { name: 'Remove' }).click()
  await page.getByRole('dialog', { name: 'Remove' }).getByRole('button', { name: 'Remove' }).click()
  await expect(page.getByText('Work laptop')).toHaveCount(0)
  await device.dispose()
})
