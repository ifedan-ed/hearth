// Hearth Mail's admin console through Hearth (internal/mailconsole;
// README, "Hearth Mail's admin console"), against the real pieces: the
// throwaway mail server letting Hearth sign its console in, the console's
// own pages, and Caddy before them with Hearth's gate
// (scripts/mail-server.sh with MAIL_TEST_CONSOLE=1). An admin clicks from
// Administration into the console and is signed in there with no second
// sign-in; nobody else gets a page of it; signing out of Hearth closes it.
// Screenshots mail-console-*.
import { expect, request, test, type Page } from '@playwright/test'
import { adminPassword, api, makeUser, password, shot, signIn, signedIn, signOut, unique } from './helpers'

const consoleUrl = process.env.MAIL_TEST_CONSOLE_URL ?? ''
const direct = process.env.MAIL_TEST_CONSOLE_DIRECT ?? ''
const mail = process.env.MAIL_TEST_JMAP_URL ?? ''
const account = process.env.MAIL_TEST_CONSOLE_ACCOUNT ?? ''
// Without MAIL_TEST_CONSOLE=1 the console is not set up and these skip;
// asked for and still missing is a failure, never a skip.
const needs = () => {
  if (!consoleUrl && process.env.MAIL_TEST_CONSOLE) throw new Error('MAIL_TEST_CONSOLE is set but scripts/mail-server.sh gave no MAIL_TEST_CONSOLE_URL')
  test.skip(!consoleUrl, 'needs the throwaway mail server with its console behind Hearth (MAIL_TEST_CONSOLE=1)')
}

/** The console's authorization request, as its pages send it to the mail server. */
const authorize = (redirect: string) => `${mail}/login?` + new URLSearchParams({
  response_type: 'code', client_id: 'inbuxa-admin', redirect_uri: redirect, state: 'st',
  code_challenge: 'E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM', code_challenge_method: 'S256',
})

/** Opens Administration, Mailboxes, Domains, where the console's button is. */
async function domains(page: Page) {
  await page.goto('/admin/mailboxes')
  await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Domains' }).click()
}

test('an admin opens the mail server console from Administration with no second sign-in', async ({ page, baseURL, browserName }, info) => {
  // Playwright's WebKit driver, not Hearth: the console's /.hearth/enter
  // answers 303 with Cross-Origin-Opener-Policy, WebKit swaps processes
  // on that redirect, and the driver's bookkeeping of the swap throws a
  // bare "Assertion error" half a second after the click (the trace: the
  // 303, then the console's page never answered to the driver). Two plain
  // servers do the same with no Hearth: webkit-coop-redirect.spec, which
  // turns red when a Playwright upgrade mends it.
  test.skip(browserName === 'webkit', 'Playwright\'s WebKit driver fails the process swap on the console\'s COOP redirect (webkit-coop-redirect.spec)')
  needs()
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await domains(page)
  const button = page.getByRole('button', { name: 'Server console' })
  await expect(button).toBeVisible()
  await shot(page, info, 'mail-console-button')

  // The mail server's own sign-in page must never be shown on the way.
  let loginPages = 0
  page.on('response', (r) => { if (r.url().startsWith(`${mail}/login`) && r.status() === 200) loginPages++ })
  const exchanged = page.waitForResponse((r) => r.url() === `${mail}/auth/token` && r.request().method() === 'POST', { timeout: 30_000 })
  await button.click()

  // The console signed itself in: a token, and none to renew it with (a
  // console session cannot outlast Hearth's word by more than this token).
  const token = await (await exchanged).json() as { access_token?: string; refresh_token?: string | null }
  expect(token.access_token).toBeTruthy()
  expect(token.refresh_token ?? null).toBeNull()
  await page.waitForURL((u) => u.origin === consoleUrl && !u.pathname.startsWith('/oauth/') && !u.pathname.startsWith('/.hearth/'))
  expect(loginPages).toBe(0)
  await expect(page.locator('input[type=password]')).toHaveCount(0)

  // As the mail server's admin account.
  const asked = await request.newContext()
  const session = await asked.get(`${mail}/jmap/session`, { headers: { Authorization: `Bearer ${token.access_token}` } })
  expect((await session.json()).username).toBe(account)
  await asked.dispose()
  await page.waitForLoadState('networkidle').catch(() => {})
  await shot(page, info, 'mail-console-open')

  // Still inside after a reload (the gate asks Hearth each time).
  await page.reload()
  expect(new URL(page.url()).origin).toBe(consoleUrl)

  // Signing out of Hearth closes the console: its address leads back to
  // Hearth, and the gate lets no page of it through to this browser.
  await page.goto(baseURL!)
  await signedIn(page)
  await signOut(page)
  const shut = await page.request.get(`${consoleUrl}/`, { maxRedirects: 0 })
  expect(shut.status()).toBe(302)
  await page.goto(`${consoleUrl}/`)
  expect(new URL(page.url()).origin).toBe(new URL(baseURL!).origin)
})

test('nobody but a signed-in admin reaches the console', async ({ page, baseURL }, info) => {
  needs()
  const hearth = new URL(baseURL!).origin

  // Signed out: every address of the console's host answers with the way
  // back to Hearth, and a made-up ticket opens nothing.
  const nobody = await request.newContext()
  for (const path of ['/', '/index.html', '/assets/index.js', '/.hearth/authorize?' + authorize(`${consoleUrl}/oauth/callback`).split('?')[1]]) {
    const r = await nobody.get(consoleUrl + path, { maxRedirects: 0 })
    expect(r.status(), path).toBe(302)
    expect(r.headers()['location'], path).toBe(`${hearth}/admin/mailboxes`)
  }
  expect((await nobody.get(`${consoleUrl}/.hearth/enter?ticket=made-up`, { maxRedirects: 0 })).status()).toBe(401)

  // The mail server signs the console in through Hearth and no other way:
  // its sign-in page is not served for the console, and a right password
  // is refused for it.
  const sent = await nobody.get(authorize(`${consoleUrl}/oauth/callback`), { maxRedirects: 0 })
  expect(sent.status()).toBe(302)
  expect(sent.headers()['location']).toContain(`${hearth}/api/v1/admin/mail-console/sign-in?`)
  const [user, secret] = (process.env.MAIL_TEST_USERS ?? '').split(' ')[0].split(':')
  const refused = await nobody.post(`${mail}/api/auth`, { data: {
    type: 'authCode', accountName: user, accountSecret: secret, clientId: 'inbuxa-admin', redirectUri: `${consoleUrl}/oauth/callback`,
    codeChallenge: 'E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM', codeChallengeMethod: 'S256' } })
  expect((await refused.json()).type).toBe('failure')
  // Hearth vouches for nobody who is not signed in.
  expect((await nobody.get(sent.headers()['location'], { maxRedirects: 0 })).status()).toBe(401)
  await nobody.dispose()

  // A member: no ticket from Hearth, no assertion, and the console's
  // address leads back to Hearth.
  const name = unique(info, 'mc').toLowerCase()
  await makeUser(baseURL!, name)
  const member = await api(baseURL!, name, password)
  await expect(member.call('POST', '/admin/mail-console/open')).rejects.toThrow(/403/)
  await expect(member.call('GET', '/admin/mail-console/sign-in?' + authorize(`${consoleUrl}/oauth/callback`).split('?')[1])).rejects.toThrow(/403/)
  await member.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`${consoleUrl}/`)
  expect(new URL(page.url()).origin).toBe(hearth)

  // Around the gate (the console's pages on their own port, which a real
  // deployment does not publish): they cannot sign in. The mail server
  // sends their request to Hearth, and Hearth signs nothing for an
  // address that is not the console's.
  const admin = await api(baseURL!, 'admin', adminPassword())
  await expect(admin.call('GET', '/admin/mail-console/sign-in?' + authorize(`${direct}/oauth/callback`).split('?')[1])).rejects.toThrow(/400/)
  await admin.dispose()
})
