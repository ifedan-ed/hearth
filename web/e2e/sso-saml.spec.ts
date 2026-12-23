// Sign-in through the organisation's SAML identity provider
// (docs/plans/organisations.md, section 16), against the throwaway
// Keycloak (IDP_TEST_HOST=localhost scripts/idp-server.sh keycloak, with
// this run's E2E_PORT; skipped without it) as the SAML provider: the
// admin page (Hearth's metadata to copy, the provider's read from its
// address) and the "Sign in with ..." button through Keycloak's own page
// and back, its answer posted to Hearth by Keycloak's page. The provider
// is one setting for the whole server: the last test turns it off, so
// the other specs' sign-in pages are as before. Screenshots saml-*.
import { expect, test } from '@playwright/test'
import { adminPassword, api, password, shot, signIn, signOut, signedIn, unique } from './helpers'

const on = !!process.env.IDP_TEST_ISSUER && process.env.IDP_TEST_KIND === 'keycloak'
const groupName = 'SAML Ward'

// kc calls Keycloak's admin API on the realm as its admin.
async function kc(method: string, path: string, body?: unknown, type = 'application/json') {
  const base = process.env.IDP_TEST_ADMIN_URL!
  const [user, pw] = process.env.IDP_TEST_ADMIN!.split(/:(.*)/s)
  const tok = await fetch(`${base}/realms/master/protocol/openid-connect/token`, { method: 'POST',
    body: new URLSearchParams({ grant_type: 'password', client_id: 'admin-cli', username: user, password: pw }) })
  const { access_token } = await tok.json() as { access_token: string }
  const r = await fetch(`${base}/admin/realms/hearth${path}`, { method, headers: { Authorization: `Bearer ${access_token}`, 'Content-Type': type },
    body: body === undefined ? undefined : typeof body === 'string' ? body : JSON.stringify(body) })
  if (r.status >= 400) throw new Error(`${method} ${path}: ${r.status} ${await r.text()}`)
  return r.status === 200 ? r.json() : null
}

// samlClient makes Keycloak's SAML client for Hearth from Hearth's own
// metadata (as an organisation's admin imports it), with signed
// assertions, a persistent NameID and the attributes Hearth reads.
async function samlClient(baseURL: string) {
  const md = await (await fetch(`${baseURL}/api/v1/auth/saml/metadata`)).text()
  const c = await kc('POST', '/client-description-converter', md, 'text/plain') as Record<string, unknown> & { clientId: string; attributes: Record<string, string> }
  for (const old of await kc('GET', `/clients?clientId=${encodeURIComponent(c.clientId)}`) as { id: string }[]) await kc('DELETE', `/clients/${old.id}`)
  const prop = (attr: string, property: string) => ({ name: attr, protocol: 'saml', protocolMapper: 'saml-user-property-mapper',
    config: { 'user.attribute': property, 'attribute.name': attr, 'friendly.name': attr, 'attribute.nameformat': 'Basic' } })
  await kc('POST', '/clients', { ...c, enabled: true, frontchannelLogout: true,
    attributes: { ...c.attributes, 'saml.assertion.signature': 'true', 'saml.server.signature': 'true', 'saml.signature.algorithm': 'RSA_SHA256',
      'saml.client.signature': 'true', saml_force_name_id_format: 'true', saml_name_id_format: 'persistent', 'saml.encrypt': 'false' },
    protocolMappers: [prop('uid', 'username'), prop('mail', 'email'), prop('displayName', 'firstName'),
      { name: 'groups', protocol: 'saml', protocolMapper: 'saml-group-membership-mapper',
        config: { 'attribute.name': 'groups', 'friendly.name': 'groups', 'attribute.nameformat': 'Basic', 'full.path': 'false', single: 'true' } }] })
}

// provider saves Keycloak as the SAML provider; over's fields win.
async function provider(baseURL: string, over: Record<string, unknown> = {}) {
  const admin = await api(baseURL, 'admin', adminPassword())
  const groups = (await admin.call('GET', '/admin/groups')).groups as { id: number; name: string }[]
  let g = groups.find((x) => x.name === groupName)
  if (!g) g = (await admin.call('POST', '/admin/groups', { name: groupName })) as { id: number; name: string }
  await admin.call('PUT', '/admin/sso', { enabled: true, provider: 'saml', name: 'Clinic', metadataUrl: `${process.env.IDP_TEST_ADMIN_URL}/realms/hearth/protocol/saml/descriptor`,
    claimUsername: 'uid', claimEmail: 'mail', claimName: 'displayName', claimGroups: 'groups', accounts: 'create', trustMfa: false,
    signoutProvider: true, trustEmail: true, groups: [{ value: 'ward-4', groupId: g.id }], ...over })
  await admin.dispose()
}

test.describe('organisation sign-in by SAML', () => {
  test.skip(!on, 'needs the throwaway Keycloak (scripts/idp-server.sh keycloak)')

  test.beforeAll(async ({ baseURL }) => { if (on) await samlClient(baseURL!) })
  test.afterAll(async ({ baseURL }) => { if (on) await provider(baseURL!, { enabled: false }) })

  test('an admin sets up a SAML provider in Administration, Sign-in', async ({ page, baseURL }, info) => {
    await provider(baseURL!, { enabled: false })
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/signin')
    await expect(page.getByLabel('Provider', { exact: true })).toHaveValue('saml')
    await expect(page.getByLabel('Service provider entity ID')).toHaveText(`${baseURL}/api/v1/auth/saml/metadata`)
    await expect(page.getByLabel('Assertion consumer service')).toHaveText(`${baseURL}/api/v1/auth/saml/acs`)
    await expect(page.getByRole('heading', { name: 'Sign-in', level: 1 })).toBeVisible()
    // No client, secret or scopes for SAML; the attributes are named.
    await expect(page.getByLabel('Client ID')).toHaveCount(0)
    await expect(page.getByText('Attributes', { exact: true })).toBeVisible()
    await page.getByRole('switch', { name: 'Sign-in through your organisation' }).click()
    await shot(page, info, 'saml-admin')
    await page.getByRole('form', { name: 'Identity provider' }).getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()
    await expect(page.locator('.sso-status')).toContainText('On')
    await expect(page.getByText(`${process.env.IDP_TEST_ADMIN_URL}/realms/hearth`, { exact: true })).toBeVisible()
    // Switching to SAML from scratch fills its attribute names.
    await page.getByLabel('Provider', { exact: true }).selectOption('oidc')
    await page.getByLabel('Provider', { exact: true }).selectOption('saml')
    await expect(page.getByLabel('Username', { exact: true })).toHaveValue('uid')
  })

  test('a member signs in through the SAML provider and back, and signs out there', async ({ page, baseURL }, info) => {
    const who = unique(info, 'saml').toLowerCase()
    await kc('POST', '/users', { username: who, email: `${who}@example.org`, emailVerified: true, enabled: true, firstName: who, lastName: 'Test', requiredActions: [],
      credentials: [{ type: 'password', value: password, temporary: false }], groups: ['/ward-4'] })
    await provider(baseURL!)
    await page.goto('/files')
    const button = page.getByRole('button', { name: 'Sign in with Clinic' })
    await expect(button).toBeVisible()
    await button.click()
    await expect(page.locator('#kc-form-login')).toBeVisible()
    await page.locator('#username').fill(who)
    await page.locator('#password').fill(password)
    await shot(page, info, 'saml-provider-page')
    await page.locator('#kc-login').click()
    await expect(page).toHaveURL(/\/files/)
    await page.goto('/')
    await signedIn(page)
    await shot(page, info, 'saml-signed-in')
    const admin = await api(baseURL!, 'admin', adminPassword())
    const users = (await admin.call('GET', `/admin/users?q=${who}`)).users as { username: string; email: string; groups: { name: string }[] }[]
    await admin.dispose()
    expect(users[0].email).toBe(`${who}@example.org`)
    expect(users[0].groups.map((g) => g.name)).toEqual([groupName])
    // Signing out goes through Keycloak's sign-out and back to Hearth's
    // signed-out page; Keycloak then asks for the password again.
    await signOut(page)
    await expect(page.getByRole('button', { name: 'Sign in with Clinic' })).toBeVisible()
    await page.getByRole('button', { name: 'Sign in with Clinic' }).click()
    await expect(page.locator('#kc-form-login')).toBeVisible()
  })
})
