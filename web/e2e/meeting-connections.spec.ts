// Real signed-in Settings and requests, with only the personal accounts
// API and a reserved consent page replaced. No provider or mailbox.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { expectInside, gotoSettings, isPhone, makeUser, nav, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

const root = '/api/v1/meeting-connections'
const settings = '/settings/meetings'
const consent = 'https://consent.example.test/approve'
const zoomID = 'z'.repeat(43)
const googleID = 'g'.repeat(43)
const teamsID = 't'.repeat(43)
type Account = { id: string; provider: string; status: string; email?: string }

// Keep the route mutable to exercise a provider being disabled and
// refreshes from another browser, without reloading the application.
async function accounts(page: Page, base: string, info: TestInfo, guest = false) {
  const user = unique(info, 'mc')
  await makeUser(base, user, guest ? { kind: 'guest' } : {})
  const policy = watchPolicy(page)
  const list = { available: [] as string[], connections: [] as Account[], gets: 0, offline: false, policy }
  await page.route((url) => url.pathname === root, async (route) => {
    list.gets++
    if (list.offline) return route.fulfill({ status: 503, json: { message: 'Hidden response detail' } })
    await route.fulfill({ json: { available: list.available, connections: list.connections } })
  })
  await signIn(page, user, password)
  await signedIn(page)
  expect(list.gets).toBe(0)
  return list
}

test('Meetings opens on demand, connects in this tab and verifies callback status against the account list', async ({ page, baseURL, browserName }, info) => {
  const list = await accounts(page, baseURL!, info)
  list.available = ['google_meet', 'zoom', 'teams', 'webex']
  const email = 'planning-and-event-coordination-' + 'e'.repeat(31) + '@events.example.test'
  list.connections = [
    { id: googleID, provider: 'google_meet', status: 'ready', email },
    { id: teamsID, provider: 'teams', status: 'reconnect' },
  ]
  const allow = new URL(settings + '?result=connected', baseURL!).href
  const cancel = new URL(settings + '?result=cancelled', baseURL!).href
  await page.route('https://consent.example.test/**', (route) => route.fulfill({ contentType: 'text/html', body: `<title>Test consent</title><p>Review access</p><a href="${allow}">Allow</a> <a href="${cancel}">Cancel</a>` }))
  if (browserName === 'webkit') {
    // Playwright's WebKit driver asserts while swapping processes on the
    // return from another origin to a COOP page, before Hearth can run
    // (docs/progress.md, 2026-12-06, mail console). Check the real header
    // and omit it only for these two simulated returns in that driver.
    // A normal reload and all Chromium navigations keep the full policy.
    await page.route((url) => url.href === allow || url.href === cancel, async (route) => {
      const response = await route.fetch({ maxRedirects: 0 })
      const headers = response.headers()
      expect(response.status()).toBe(200)
      expect(headers['cross-origin-opener-policy']).toBe('same-origin')
      delete headers['cross-origin-opener-policy']
      await route.fulfill({ response, headers })
    })
  }
  const starts: string[] = []
  await page.route((url) => url.pathname.endsWith('/start') && url.pathname.startsWith(root + '/'), (route) => {
    const r = route.request()
    starts.push(r.method() + ' ' + new URL(r.url()).pathname)
    expect(!!r.headers()['x-csrf-token']).toBe(true)
    return route.fulfill({ json: { url: consent } })
  })
  await gotoSettings(page, 'Meetings')
  const screen = page.getByRole('region', { name: 'Meetings', exact: true })
  const meet = screen.getByRole('region', { name: 'Google Meet', exact: true })
  const zoom = screen.getByRole('region', { name: 'Zoom', exact: true })
  const teams = screen.getByRole('region', { name: 'Microsoft Teams' })
  await expect(meet).toContainText(email)
  await expect(meet).toContainText('Connected')
  await expect(zoom).toContainText('Not connected')
  await expect(teams).toContainText('Sign-in needed')
  await expect(teams).toContainText('same account')
  await expect(teams.getByRole('button', { name: 'Reconnect Microsoft Teams' })).toBeVisible()
  const webex = screen.getByRole('region', { name: 'Webex', exact: true })
  await expect(webex).toContainText('Not connected')
  await expect(webex.getByRole('button', { name: 'Connect Webex' })).toBeVisible()
  await expectInside(screen)
  await shotThemes(page, info, 'meeting-accounts')
  if (isPhone(info)) {
    await page.setViewportSize({ width: 320, height: 680 })
    await expectInside(screen)
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
    for (const button of await screen.getByRole('button').all()) {
      expect((await button.boundingBox())!.height).toBeGreaterThanOrEqual(44)
    }
  }
  expect(list.gets).toBe(1)
  expect(starts).toHaveLength(0)
  const connect = zoom.getByRole('button', { name: 'Connect Zoom' })
  await connect.focus()
  await connect.press('Enter')
  await expect(page).toHaveURL(consent)
  expect(starts).toEqual(['POST ' + root + '/zoom/start'])
  list.connections.push({ provider: 'zoom', id: zoomID, status: 'ready', email: 'host@example.test' })
  await page.getByRole('link', { name: 'Allow', exact: true }).click()
  await expect(screen.getByRole('status')).toHaveText('Meeting account connected.')
  await expect(zoom).toContainText('host@example.test')
  await expect(page).toHaveURL(/\/settings\/meetings$/)
  await page.reload()
  await expect(zoom).toContainText('Connected')
  await expect(screen.getByText('Meeting account connected.')).toHaveCount(0)
  await teams.getByRole('button', { name: 'Reconnect Microsoft Teams' }).click()
  await expect(page).toHaveURL(consent)
  expect(starts[1]).toBe('POST ' + root + '/teams/start')
  await page.getByRole('link', { name: 'Cancel', exact: true }).click()
  await expect(screen.getByRole('status')).toHaveText('Sign-in cancelled.')
  await expect(teams.getByRole('button', { name: 'Disconnect Microsoft Teams' })).toBeEnabled()
  expect(list.policy).toEqual([])
})

test('Meetings handles disabled services and removes only the confirmed saved account', async ({ page, baseURL }, info) => {
  const list = await accounts(page, baseURL!, info)
  await page.goto(settings)
  const screen = page.getByRole('region', { name: 'Meetings', exact: true })
  await expect(screen).toContainText('No external meeting services are enabled.')
  await expect(screen.getByRole('link', { name: 'Open Calendar' })).toHaveAttribute('href', '/calendar')
  await expect(screen.getByRole('link', { name: 'Open Appointments' })).toHaveAttribute('href', '/appointments')
  await expect(screen.getByRole('button', { name: /^Connect / })).toHaveCount(0)
  list.connections = [{ provider: 'zoom', id: zoomID, status: 'unavailable', email: 'former@example.test' }]
  const refresh = screen.getByRole('button', { name: 'Refresh' })
  await refresh.click()
  const disconnect = screen.getByRole('button', { name: 'Disconnect Zoom' })
  await expect(disconnect).toBeEnabled()
  await expect(screen).toContainText('Unavailable')
  await expectInside(screen)
  await shotThemes(page, info, 'meeting-accounts-disabled')
  let deletes = 0
  await page.route((url) => url.pathname.startsWith(root + '/'), (route) => {
    const r = route.request()
    expect(r.method()).toBe('DELETE')
    expect(!!r.headers()['x-csrf-token']).toBe(true)
    expect(new URL(r.url()).pathname).toBe(root + '/zoom/' + zoomID)
    if (++deletes === 1) return route.fulfill({ status: 409, json: { code: 'conference_busy', message: 'Hidden response detail' } })
    list.connections = []
    return route.fulfill({ status: 204 })
  })
  const ask = page.getByRole('dialog', { name: 'Disconnect', exact: true })
  await disconnect.click()
  await expect(ask).toContainText('Existing meetings stay with the provider')
  await ask.getByRole('button', { name: 'Cancel' }).click()
  // Failed twice on GitHub's iPhone run and never in 75 on the test machine: say
  // what has the focus instead, and whether the page itself has it.
  await expect.poll(() => page.evaluate(() => `${document.hasFocus()} ${document.activeElement?.getAttribute('aria-label') ?? document.activeElement?.tagName}`)).toBe('true Disconnect Zoom')
  expect(deletes).toBe(0)
  await disconnect.click()
  await ask.getByRole('button', { name: 'Disconnect' }).click()
  await expect(screen.getByRole('alert')).toContainText('connection changed')
  await expect(screen).not.toContainText('Hidden response detail')
  await expect(disconnect).toBeEnabled()
  await refresh.click()
  await expect(screen.getByRole('alert')).toHaveCount(0)
  await disconnect.click()
  await ask.getByRole('button', { name: 'Disconnect' }).click()
  await expect(screen.getByRole('status')).toHaveText('Zoom disconnected from Hearth.')
  await expect(screen.getByRole('status')).toBeFocused()
  await expect(disconnect).toHaveCount(0)
  await expect(screen).not.toContainText('former@example.test')
  expect(deletes).toBe(2)
  expect(list.policy).toEqual([])
})

test('Meetings retries a failed list, checks account states and never follows an unsafe sign-in response', async ({ page, baseURL }, info) => {
  const list = await accounts(page, baseURL!, info)
  list.offline = true
  await page.goto(settings)
  const screen = page.getByRole('region', { name: 'Meetings', exact: true })
  await expect(screen.getByRole('alert')).toContainText('Could not load')
  await expect(screen).not.toContainText('Hidden response detail')
  list.offline = false
  list.available = ['google_meet', 'zoom', 'teams']
  list.connections = [
    { id: googleID, provider: 'google_meet', status: 'unavailable' },
    { id: zoomID, provider: 'zoom', status: 'refreshing' },
    { id: teamsID, provider: 'teams', status: 'checking' },
  ]
  await screen.getByRole('button', { name: 'Try again' }).click()
  await expect(screen).toContainText('The service settings changed')
  await expect(screen).toContainText('Renewing access')
  await expect(screen).toContainText('Verification pending')
  await expect(screen.getByRole('button', { name: /^(Connect|Reconnect) / })).toHaveCount(0)
  await page.goto(settings + '?result=connected')
  await expect(screen.getByRole('alert')).toContainText('No active connection')
  await expect(screen).not.toContainText('Meeting account connected.')
  list.connections = []
  await page.goto(settings + '?result=failed&error=Hidden+response+detail')
  await expect(screen.getByRole('alert')).toContainText('Could not connect')
  await expect(screen).not.toContainText('Hidden response detail')
  await expect(page).toHaveURL(/\/settings\/meetings$/)
  let starts = 0
  await page.route(root + '/google_meet/start', (route) => {
    if (++starts === 1) return route.fulfill({ status: 400, json: { code: 'conference_unavailable', message: 'Hidden response detail' } })
    return route.fulfill({ json: { url: 'data:text/plain,Hidden-response-detail' } })
  })
  const connect = screen.getByRole('button', { name: 'Connect Google Meet' })
  await connect.click()
  await expect(screen.getByRole('alert')).toContainText('This service is unavailable')
  await expect(connect).toBeEnabled()
  await connect.click()
  await expect(screen.getByRole('alert')).toContainText('Could not change')
  await expect(screen).not.toContainText('Hidden response detail')
  await expect(page).toHaveURL(/\/settings\/meetings$/)
  expect(starts).toBe(2)
  expect(list.policy).toEqual([])
})

test('leaving Meetings cancels a held sign-in before it can navigate', async ({ page, baseURL }, info) => {
  const list = await accounts(page, baseURL!, info)
  list.available = ['zoom']
  let release!: () => void
  const held = new Promise<void>((ready) => { release = ready })
  const start = root + '/zoom/start'
  await page.route(start, async (route) => {
    await held
    await route.fulfill({ json: { url: consent } })
  })
  let followed = false
  await page.route('https://consent.example.test/**', (route) => {
    followed = true
    return route.fulfill({ status: 204 })
  })
  await page.goto(settings)
  const connect = page.getByRole('button', { name: 'Connect Zoom' })
  const begun = page.waitForRequest((r) => new URL(r.url()).pathname === start)
  try {
    await connect.click()
    await begun
    await expect(connect).toBeDisabled()
    await expect(page.getByRole('status').filter({ hasText: 'Updating meeting accounts' })).toBeAttached()
    await (await nav(page, 'Settings')).getByRole('link', { name: 'Password', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'Password', level: 1 })).toBeVisible()
  } finally {
    release()
  }
  expect((await (await begun).response()) === null).toBe(true)
  expect(followed).toBe(false)
  await expect(page).toHaveURL(/\/settings\/password$/)
  expect(list.policy).toEqual([])
})

test('guests have no Meetings settings link and a direct visit makes no account request', async ({ page, baseURL }, info) => {
  const list = await accounts(page, baseURL!, info, true)
  await page.goto(settings)
  // Said at the address, not another section opened in its place.
  await expect(page.getByText("This setting isn't available to this account")).toBeVisible()
  await expect(page).toHaveURL(/\/settings\/meetings$/)
  await expect((await nav(page, 'Settings')).getByRole('link', { name: 'Meetings', exact: true })).toHaveCount(0)
  expect(list.gets).toBe(0)
  expect(list.policy).toEqual([])
})
