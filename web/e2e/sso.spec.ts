// Sign-in through the organisation's own identity provider
// (docs/plans/organisations.md, O10a), against a throwaway Keycloak
// (IDP_TEST_HOST=localhost scripts/idp-server.sh keycloak, with this
// run's E2E_PORT so the provider accepts Hearth's callback; localhost,
// where WebKit keeps Keycloak's cookies on plain http; skipped without
// it): the admin
// page, the "Sign in with ..." button and the provider's own page there
// and back, linking an existing account with its password, and a group
// that may sign in only so. The provider is one setting for the whole
// server: every test sets it as it needs and the last one turns it off,
// so the other specs' sign-in pages are as before. Screenshots sso-*.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

const issuer = process.env.IDP_TEST_ISSUER ?? ''
const on = !!issuer && process.env.IDP_TEST_KIND === 'keycloak'
const groupName = 'SSO Ward'

// kcAdmin calls Keycloak's admin API as its admin.
async function kcAdmin(method: string, path: string, body?: unknown) {
  const base = process.env.IDP_TEST_ADMIN_URL!
  const [user, pw] = process.env.IDP_TEST_ADMIN!.split(/:(.*)/s)
  const tok = await fetch(`${base}/realms/master/protocol/openid-connect/token`, { method: 'POST',
    body: new URLSearchParams({ grant_type: 'password', client_id: 'admin-cli', username: user, password: pw }) })
  const { access_token } = await tok.json() as { access_token: string }
  const r = await fetch(`${base}/admin/realms/hearth${path}`, { method, headers: { Authorization: `Bearer ${access_token}`, 'Content-Type': 'application/json' },
    body: body ? JSON.stringify(body) : undefined })
  if (r.status >= 400) throw new Error(`${method} ${path}: ${r.status} ${await r.text()}`)
}

// person makes someone at the provider with a verified address, in the
// provider's ward-4 group when asked.
async function person(name: string, ward = false) {
  const email = `${name}@example.org`
  await kcAdmin('POST', '/users', { username: name, email, emailVerified: true, enabled: true, firstName: name, lastName: 'Test',
    credentials: [{ type: 'password', value: password, temporary: false }], groups: ward ? ['/ward-4'] : [] })
  return email
}

// providerSettings are the provider as these tests use it.
async function provider(baseURL: string, over: Record<string, unknown> = {}) {
  const admin = await api(baseURL, 'admin', adminPassword())
  const groups = (await admin.call('GET', '/admin/groups')).groups as { id: number; name: string }[]
  let g = groups.find((x) => x.name === groupName)
  if (!g) g = (await admin.call('POST', '/admin/groups', { name: groupName })) as { id: number; name: string }
  await admin.call('PUT', '/admin/sso', { enabled: true, provider: 'oidc', name: 'Hospital', issuer, clientId: process.env.IDP_TEST_CLIENT_ID,
    clientSecret: process.env.IDP_TEST_CLIENT_SECRET, scopes: ['openid', 'profile', 'email', 'offline_access'], claimUsername: 'preferred_username',
    claimEmail: 'email', claimName: 'name', claimGroups: 'groups', accounts: 'create', trustMfa: false, signoutProvider: false,
    groups: [{ value: 'ward-4', groupId: g.id }], ...over })
  await admin.dispose()
  return g.id
}

// atProvider signs in on Keycloak's own page.
async function atProvider(page: Page, user: string) {
  await expect(page.locator('#kc-form-login')).toBeVisible()
  await page.locator('#username').fill(user)
  await page.locator('#password').fill(password)
  await page.locator('#kc-login').click()
}

test.describe('organisation sign-in', () => {
  test.skip(!on, 'needs the throwaway Keycloak (scripts/idp-server.sh keycloak)')

  test.afterAll(async ({ baseURL }) => {
    if (!on) return
    // Off again for every other spec's sign-in page.
    await provider(baseURL!, { enabled: false })
  })

  test('an admin sets up the provider in Administration, Sign-in', async ({ page, baseURL }, info) => {
    await provider(baseURL!, { enabled: false })
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/signin')
    await expect(page.getByRole('heading', { name: 'Sign-in', level: 1 })).toBeVisible()
    await page.getByRole('switch', { name: 'Sign-in through your organisation' }).click()
    await page.getByLabel('Client secret').fill(process.env.IDP_TEST_CLIENT_SECRET!)
    await page.getByLabel('New people').selectOption('create')
    await expect(page.getByLabel('Redirect URI')).toHaveText(`${baseURL}/api/v1/auth/sso/callback`)
    await shot(page, info, 'sso-admin')
    await page.getByRole('form', { name: 'Identity provider' }).getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()
    await expect(page.locator('.sso-status')).toContainText('On')
    // The policy dialog's switch.
    await page.goto('/admin/security')
    await page.getByRole('button', { name: 'Add policy' }).click()
    const dialog = page.getByRole('dialog', { name: 'Add policy' })
    await expect(dialog.getByRole('switch', { name: 'Organisation sign-in only' })).toBeVisible()
    await shot(page, info, 'sso-policy-dialog')
  })

  test('a member signs in with the button, through the provider and back', async ({ page, baseURL }, info) => {
    const who = unique(info, 'kc').toLowerCase()
    await person(who, true)
    await provider(baseURL!)
    await page.goto('/files')
    const button = page.getByRole('button', { name: 'Sign in with Hospital' })
    await expect(button).toBeVisible()
    await shot(page, info, 'sso-signin')
    await button.click()
    await atProvider(page, who)
    await expect(page).toHaveURL(/\/files/)
    await page.goto('/')
    await signedIn(page)
    // The account came with the provider's group.
    const admin = await api(baseURL!, 'admin', adminPassword())
    const users = (await admin.call('GET', `/admin/users?q=${who}`)).users as { username: string; groups: { name: string }[]; noPassword?: boolean }[]
    await admin.dispose()
    expect(users[0].groups.map((g) => g.name)).toEqual([groupName])
    expect(users[0].noPassword).toBe(true)
    await shot(page, info, 'sso-signed-in')
  })

  test('an existing account is linked with its password, once', async ({ page, baseURL }, info) => {
    const who = unique(info, 'kl').toLowerCase()
    const email = await person(who)
    await makeUser(baseURL!, `${who}h`, { email })
    await provider(baseURL!)
    // From a link: linking the account ends there.
    await page.goto('/deck/upcoming')
    await page.getByRole('button', { name: 'Sign in with Hospital' }).click()
    await atProvider(page, who)
    await expect(page.getByRole('heading', { name: 'Link to Hospital' })).toBeVisible()
    await expect(page.getByLabel('Username')).toHaveValue(`${who}h`)
    expect(new URL(page.url()).hash).toBe('')
    await page.getByLabel('Password', { exact: true }).fill(password)
    await shot(page, info, 'sso-link')
    await page.getByRole('button', { name: 'Link and sign in' }).click()
    await expect(page.getByRole('heading', { name: 'Upcoming cards' })).toBeVisible()
    await expect(page).toHaveURL(/\/deck\/upcoming$/)
  })

  test('a group signs in only through the organisation', async ({ page, baseURL }, info) => {
    const ward = await provider(baseURL!)
    const who = unique(info, 'only').toLowerCase()
    await makeUser(baseURL!, who, { groupIds: [ward] })
    const admin = await api(baseURL!, 'admin', adminPassword())
    await admin.call('PUT', `/admin/security/policies/${ward}`, { twoFactor: false, graceSignins: 0, graceDays: 0, ssoOnly: true })
    try {
      await signIn(page, who, password)
      await expect(page.getByRole('alert')).toContainText('Sign in through your organisation')
      await expect(page.getByRole('button', { name: 'Sign in with Hospital' })).toBeVisible()
      await shot(page, info, 'sso-required')
    } finally {
      await admin.call('DELETE', `/admin/security/policies/${ward}`)
      await admin.dispose()
    }
  })

  test('a refused round trip says why', async ({ page, baseURL }, info) => {
    await provider(baseURL!, { accounts: 'invite' })
    const who = unique(info, 'nx').toLowerCase()
    await person(who)
    await page.goto('/deck/upcoming')
    await page.getByRole('button', { name: 'Sign in with Hospital' }).click()
    await atProvider(page, who)
    await expect(page.getByRole('alert')).toContainText('There is no account for this sign-in')
    // The link is kept for another way in.
    expect(new URL(page.url()).pathname + new URL(page.url()).search).toBe('/deck/upcoming')
    await shot(page, info, 'sso-no-account')
  })
})

// Microsoft Entra ID's preset (no Entra in the tests: the page only). The
// tenant makes the issuer, the claims and scopes are Entra's, and the
// front-channel logout URL is the address to register. Saved switched
// off, so nothing at Microsoft is asked; the instance's settings are put
// back as they were.
test('the Entra preset fills the provider for a tenant', async ({ page, baseURL }, info) => {
  const admin = await api(baseURL!, 'admin', adminPassword())
  const before = (await admin.call('GET', '/admin/sso')) as { settings: Record<string, unknown> }
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/signin')
    await page.getByLabel('Provider', { exact: true }).selectOption('entra')
    await page.getByLabel('Tenant ID').fill('9188040d-6c67-4c5b-b112-36a304b66dad')
    await expect(page.getByLabel('Button name')).toHaveValue('Microsoft')
    await expect(page.getByLabel('Scopes')).toHaveValue('openid profile email offline_access')
    await expect(page.getByLabel('Groups', { exact: true })).toHaveValue('roles')
    await expect(page.getByText('Front-channel logout URL')).toBeVisible()
    await page.getByLabel('Client ID').fill('11111111-2222-3333-4444-555555555555')
    await shot(page, info, 'sso-entra')
    await page.getByRole('form', { name: 'Identity provider' }).getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()
    const saved = (await admin.call('GET', '/admin/sso')) as { settings: { provider: string; issuer: string } }
    expect(saved.settings.provider).toBe('entra')
    expect(saved.settings.issuer).toBe('https://login.microsoftonline.com/9188040d-6c67-4c5b-b112-36a304b66dad/v2.0')
  } finally {
    // Put the instance's provider back (or an empty, switched-off one).
    const b = before.settings
    if (b.issuer) await admin.call('PUT', '/admin/sso', { ...b, hasSecret: undefined, updatedAt: undefined })
    else await admin.call('PUT', '/admin/sso', { ...b, enabled: false, provider: 'oidc', name: 'Off', issuer: 'https://id.example.org', clientId: 'x',
      claimUsername: 'preferred_username', claimEmail: 'email', claimName: 'name', claimGroups: '', accounts: 'invite', scopes: ['openid'], groups: [] })
    await admin.dispose()
  }
})
