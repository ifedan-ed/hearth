// Kerberos sign-in (internal/kerbsignin; docs/admin-manual.md, "Kerberos
// sign-in"): Administration, Sign-in's Kerberos section (realm, service
// principal, the keytab uploaded and its keys shown), the sign-in page's
// button, the try the page makes by itself when the admins chose so, and
// a sign-out that is not undone by that try.
//
// A browser here has no ticket, so the browser's half of HTTP Negotiate
// is stood in for: page.route adds the Authorization header the browser
// would add after Hearth's 401, with a token from scripts/krb-token (a
// test realm's ticket sealed with the keytab uploaded; no KDC). The
// exchange with a real MIT KDC and curl --negotiate is Go's
// TestKerberosRealKDC. Runs at desktop and phone size and in WebKit.
// Screenshots krb-*.
import { execFileSync } from 'node:child_process'
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, password, shot, signedIn, signIn, signOut, unique } from './helpers'

type Material = { keytab: string; spn: string; headers: string[] }

// material is a test realm's keytab and n fresh headers for user.
function material(user: string, n: number): Material {
  const out = execFileSync('go', ['run', './scripts/krb-token', '-realm', 'CORP.EXAMPLE', '-host', 'localhost', '-user', user, '-n', String(n)], {
    cwd: '..', encoding: 'utf8', env: { ...process.env, GOTOOLCHAIN: process.env.GOTOOLCHAIN ?? 'auto' }, stdio: ['ignore', 'pipe', 'inherit'],
  })
  return JSON.parse(out) as Material
}

// kerberos saves Kerberos sign-in through the admins' API.
async function kerberos(baseURL: string, body: Record<string, unknown>) {
  const admin = await api(baseURL, 'admin', adminPassword())
  await admin.call('PUT', '/admin/kerberos', { enabled: false, realm: '', spn: '', mapping: 'username', unknown: 'refuse', strong: false, silent: false, clearKeytab: true, ...body })
  await admin.dispose()
}

// link binds an account to its principal of the test realm, as an admin
// does: an account Kerberos did not make is reached by a ticket only
// through a link (docs/decisions.md, 2026-12-07).
async function link(baseURL: string, name: string) {
  const admin = await api(baseURL, 'admin', adminPassword())
  await admin.call('PUT', '/admin/kerberos/links', { username: name, principal: `${name}@CORP.EXAMPLE` })
  await admin.dispose()
}

// Every test leaves Kerberos off, as the other suites expect the sign-in
// page.
test.afterEach(async ({ baseURL }) => { await kerberos(baseURL!, {}) })

// browserTickets stands in for the browser's Negotiate: each request to
// the sign-in (or confirmation) route goes with the next header, as a
// browser with a ticket sends it after Hearth's 401.
async function browserTickets(page: Page, headers: string[]) {
  await page.route(/\/api\/v1\/(auth\/(confirm\/)?kerberos|me\/kerberos-link)$/, (route) => {
    if (route.request().method() !== 'POST') return route.continue()
    const next = headers.shift()
    return route.continue(next ? { headers: { ...route.request().headers(), authorization: next } } : undefined)
  })
}

test('Administration, Sign-in: Kerberos with its keytab', async ({ page, baseURL }, info) => {
  const m = material('', 0)
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/signin')
  const form = page.getByRole('form', { name: 'Kerberos' })
  await expect(form.getByRole('heading', { name: 'Kerberos' })).toBeVisible()
  await form.getByLabel('Realm').fill('CORP.EXAMPLE')
  await form.getByLabel('Service principal').fill(m.spn)
  await form.locator('input[type="file"]').setInputFiles({ name: 'http.keytab', mimeType: 'application/octet-stream', buffer: Buffer.from(m.keytab, 'base64') })
  await expect(form.getByText('http.keytab')).toBeVisible()
  await form.getByRole('switch', { name: 'Kerberos sign-in' }).click()
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved', { exact: true }).first()).toBeVisible()
  // The keys the server read, and that it holds the service principal's.
  await expect(form.getByText('Keytab loads')).toBeVisible()
  await expect(form.getByRole('list', { name: 'Keytab keys' }).getByText('HTTP/localhost@CORP.EXAMPLE').first()).toBeVisible()
  await expect(form.getByText('kvno 1 · aes256-cts-hmac-sha1-96')).toBeVisible()
  // Accounts by address cannot be made: the choice is held to Refuse,
  // and the address is found at the mail domain asked for.
  await form.getByLabel('Account', { exact: true }).selectOption('email')
  await expect(form.getByLabel('Mail domain')).toBeVisible()
  await expect(form.getByLabel('No account')).toBeDisabled()
  await expect(form.getByLabel('No account')).toHaveValue('refuse')
  await form.getByLabel('Account', { exact: true }).selectOption('username')
  if (isPhone(info)) expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'no sideways scroll').toBe(true)
  await form.scrollIntoViewIfNeeded()
  await shot(page, info, 'krb-01-admin')

  // A wrong file is refused at save and the saved keytab stays.
  await form.locator('input[type="file"]').setInputFiles({ name: 'wrong.keytab', mimeType: 'application/octet-stream', buffer: Buffer.from('not a keytab') })
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(form.getByText('Not a keytab file')).toBeVisible()
  await page.reload()
  await expect(page.getByRole('form', { name: 'Kerberos' }).getByText('Keytab loads')).toBeVisible()
})

test('Sign in with Kerberos: the button, and a computer with no ticket', async ({ page, baseURL }, info) => {
  const name = unique(info, 'krb')
  await makeUser(baseURL!, name)
  const m = material(name, 2)
  await kerberos(baseURL!, { enabled: true, realm: 'CORP.EXAMPLE', spn: m.spn, keytab: m.keytab, clearKeytab: false })
  await link(baseURL!, name)
  await page.goto('/')
  const button = page.getByRole('button', { name: 'Sign in with Kerberos' })
  await expect(button).toBeVisible()
  // No ticket on this computer: Hearth's 401 comes back to the page.
  await button.click()
  await expect(page.getByText('This computer did not sign in with Kerberos')).toBeVisible()
  await shot(page, info, 'krb-02-no-ticket')
  // With one, the same press signs in.
  await browserTickets(page, m.headers)
  await button.click()
  await signedIn(page)
  await shot(page, info, 'krb-03-signed-in')
})

test('Tried as the page opens, and never right after signing out', async ({ page, baseURL }, info) => {
  const name = unique(info, 'krs')
  await makeUser(baseURL!, name)
  const m = material(name, 4)
  await kerberos(baseURL!, { enabled: true, realm: 'CORP.EXAMPLE', spn: m.spn, keytab: m.keytab, clearKeytab: false, silent: true })
  await link(baseURL!, name)
  await browserTickets(page, m.headers)
  await page.goto('/')
  await signedIn(page)
  // Signed out, the page stays signed out though a ticket is there.
  await signOut(page)
  await page.reload()
  await expect(page.getByRole('heading', { level: 1, name: 'Sign in' })).toBeVisible()
  await page.waitForLoadState('networkidle')
  await expect(page.getByRole('heading', { level: 1, name: 'Sign in' })).toBeVisible()
  await shot(page, info, 'krb-04-signed-out')
  // The button still works.
  await page.getByRole('button', { name: 'Sign in with Kerberos' }).click()
  await signedIn(page)
})

test('A password sign-in is not offered Kerberos to confirm', async ({ page, baseURL }, info) => {
  const name = unique(info, 'krp')
  await makeUser(baseURL!, name)
  const m = material(name, 1)
  await kerberos(baseURL!, { enabled: true, realm: 'CORP.EXAMPLE', spn: m.spn, keytab: m.keytab, clearKeytab: false })
  await signIn(page, name, password)
  await signedIn(page)
  const boot = await page.evaluate(() => fetch('/api/v1/auth/me').then((r) => r.json()))
  expect(boot.kerberos ?? false).toBe(false)
})

test('Linking an account: the person in Settings, and the admins\' list', async ({ page, baseURL }, info) => {
  const name = unique(info, 'krl')
  await makeUser(baseURL!, name)
  const m = material(name, 2)
  await kerberos(baseURL!, { enabled: true, realm: 'CORP.EXAMPLE', spn: m.spn, keytab: m.keytab, clearKeytab: false })
  // Not linked: the ticket does not open the account.
  await page.goto('/')
  await browserTickets(page, m.headers.slice(0, 1))
  await page.getByRole('button', { name: 'Sign in with Kerberos' }).click()
  await expect(page.getByText('This account is not linked to this computer\'s sign-in')).toBeVisible()
  // Signed in with the password, the person links it in Settings.
  await page.unrouteAll()
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/settings/security')
  await browserTickets(page, m.headers.slice(1))
  await page.getByRole('button', { name: 'Link this computer' }).click()
  await expect(page.getByText(`${name}@CORP.EXAMPLE`)).toBeVisible()
  await expect(page.getByRole('button', { name: 'Unlink' })).toBeVisible()
  if (isPhone(info)) expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'no sideways scroll').toBe(true)
  await shot(page, info, 'krb-05-settings-linked')
  await signOut(page)
  // The admins see it among the linked accounts.
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/signin')
  const links = page.getByRole('form', { name: 'Linked accounts' })
  await expect(links.getByText(`${name}@CORP.EXAMPLE`)).toBeVisible()
  await links.scrollIntoViewIfNeeded()
  await shot(page, info, 'krb-06-admin-links')
})
