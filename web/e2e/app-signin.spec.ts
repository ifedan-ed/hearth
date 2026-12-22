// A native app signed in on the web page (internal/auth/appsignin.go):
// from a signed-out browser through sign-in to the app's card, Allow, the
// app's own address with a code, and the app's session. The app is played
// by a request context that keeps the verifier, as an app does.
import { createHash, randomBytes } from 'node:crypto'
import { expect, request, test, type APIRequestContext, type Page } from '@playwright/test'
import { fillSignIn, gotoSettings, makeUser, password, shot, signedIn, signIn, signOut, unique } from './helpers'

const secret = () => randomBytes(32).toString('base64url')

async function start(app: APIRequestContext, client: 'hearth' | 'talk', platform: string, deviceName: string) {
  const verifier = secret()
  const state = secret()
  const challenge = createHash('sha256').update(verifier).digest('base64url')
  const res = await app.post('/api/v1/auth/app-signin/start', { data: { client, platform, deviceName, challenge, state } })
  expect(res.status(), await res.text()).toBe(201)
  return { client, verifier, state, path: new URL((await res.json()).url).pathname }
}

// The app on this browser's system: the page goes back to an Apple app only
// from an Apple browser (the desktop project says Windows, taken as Android's).
const systemOf = async (page: Page) => (/iPhone|iPad|Macintosh/.test(await page.evaluate(() => navigator.userAgent)) ? 'ios' : 'android')

const appContext = (baseURL?: string) => request.newContext({ baseURL, extraHTTPHeaders: { 'X-Hearth-Client': 'app' } })

// back reads the app's address from the page's link (the browser itself has
// no app to hand it to here).
async function back(page: Page, app: string, own: string) {
  const scheme = (await systemOf(page)) === 'ios' ? own : 'intent'
  const href = (await page.getByRole('link', { name: `Return to ${app}` }).getAttribute('href'))!
  expect(href.startsWith(`${scheme}://signin?`), href).toBe(true)
  return new URLSearchParams(href.slice(href.indexOf('?') + 1).split('#')[0])
}

test('an app signs in on the page', async ({ page, baseURL }, info) => {
  const name = unique(info, 'ap')
  await makeUser(baseURL!, name)
  const app = await appContext(baseURL)
  const trip = await start(app, 'talk', await systemOf(page), "Ada's iPhone")
  await page.goto(trip.path)
  await fillSignIn(page, name, password)
  await expect(page.getByRole('heading', { name: 'Sign in to Hearth Talk' })).toBeVisible()
  await expect(page.getByText("Ada's iPhone")).toBeVisible()
  await expect(page.locator('.connect-from')).toContainText(new URL(baseURL!).host)
  await expect(page.locator('.connect-from')).toContainText(name)
  await expect(page.getByText('This request came from another network than this browser')).toHaveCount(0)
  // Nothing is allowed by a stray key.
  expect(await page.evaluate(() => document.activeElement?.tagName)).not.toBe('BUTTON')
  await page.keyboard.press('Enter')
  await expect(page.getByRole('button', { name: 'Allow', exact: true })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(page.viewportSize()!.width)
  await shot(page, info, '93-app-signin')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, '93b-app-signin-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  await page.getByRole('button', { name: 'Allow', exact: true }).click()
  const answer = await back(page, 'Hearth Talk', 'hearthtalk')
  expect(answer.get('state')).toBe(trip.state)
  expect(answer.get('iss')).toBe(new URL(baseURL!).origin)
  // The page's own address never holds the code.
  expect(page.url()).not.toContain(answer.get('code')!)
  const res = await app.post('/api/v1/auth/app-signin/exchange', { data: { client: 'talk', code: answer.get('code'), verifier: trip.verifier } })
  expect(res.status(), await res.text()).toBe(200)
  expect((await res.json()).user.username).toBe(name)
  // The browser signed in only for this: it is signed out again (asked of the
  // server: the page itself moves to the sign-in page when it hears).
  await expect.poll(async () => (await page.request.get('/api/v1/auth/me')).status()).toBe(401)
  await app.dispose()
})

test('cancelled, ended, and another account', async ({ page, baseURL }, info) => {
  const name = unique(info, 'aq')
  await makeUser(baseURL!, name)
  await page.goto('/')
  await signIn(page, name, password)
  await signedIn(page)
  const app = await appContext(baseURL)
  const trip = await start(app, 'hearth', await systemOf(page), 'Pixel 9')
  await page.goto(trip.path)
  await page.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(page.getByText('Cancelled')).toBeVisible()
  const answer = await back(page, 'Hearth', 'hearth')
  expect(answer.get('error')).toBe('access_denied')
  expect(answer.get('code')).toBeNull()
  // An app that says it is on another system than this browser: refused with
  // the reason, and nothing opens.
  const elsewhere = await start(app, 'hearth', (await systemOf(page)) === 'ios' ? 'android' : 'ios', 'Phone')
  await page.goto(elsewhere.path)
  await page.getByRole('button', { name: 'Allow', exact: true }).click()
  await expect(page.getByText('This sign-in was started on another kind of device')).toBeVisible()
  await shot(page, info, '94-app-signin-refused')
  await expect(page.getByRole('link', { name: 'Return to Hearth' })).toHaveCount(0)
  // The same address again: nothing to allow.
  await page.goto(trip.path)
  await expect(page.getByText('This sign-in has ended. Start again in the app.')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Allow', exact: true })).toHaveCount(0)
  // Another account: the sign-in page, on the same request.
  const second = await start(app, 'hearth', await systemOf(page), 'iPhone')
  await page.goto(second.path)
  await page.getByRole('button', { name: 'Use another account' }).click()
  await expect(page.getByLabel('Username or email')).toBeVisible()
  expect(new URL(page.url()).pathname).toBe(second.path)
  await app.dispose()
})

test('a passkey on the page signs the app in', async ({ page, baseURL, browserName }, info) => {
  test.skip(browserName !== 'chromium', 'the virtual authenticator is Chromium only')
  const name = unique(info, 'ar')
  await makeUser(baseURL!, name)
  await page.goto('/')
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('WebAuthn.enable')
  await cdp.send('WebAuthn.addVirtualAuthenticator', {
    options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
  })
  await signIn(page, name, password)
  await signedIn(page)
  await gotoSettings(page, 'Two-factor and passkeys')
  await page.getByRole('button', { name: 'Add passkey' }).click()
  await expect(page.getByText('Passkey added')).toBeVisible()
  await signOut(page)
  const app = await appContext(baseURL)
  const trip = await start(app, 'hearth', await systemOf(page), 'iPhone')
  await page.goto(trip.path)
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
  await page.getByRole('button', { name: 'Allow', exact: true }).click()
  const answer = await back(page, 'Hearth', 'hearth')
  const res = await app.post('/api/v1/auth/app-signin/exchange', { data: { client: 'hearth', code: answer.get('code'), verifier: trip.verifier } })
  expect(res.status(), await res.text()).toBe(200)
  expect((await res.json()).user.username).toBe(name)
  await app.dispose()
})
