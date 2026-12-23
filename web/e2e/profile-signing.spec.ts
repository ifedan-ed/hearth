// Administration, Profile signing: which certificate signs the contacts
// and calendars profile the native apps install. The test server runs no
// profile signer, so the first test sees what a self-host without one
// sees; the second answers the section's API with a signer's views
// (page.route) to walk the whole screen: the status, the choice, an
// upload and its removal. The signer itself and Hearth's calls to it are
// tested in Go (internal/signer, internal/httpapi profilesigning_test.go).
import { expect, test, type Page, type Route } from '@playwright/test'
import { adminPassword, shot, signIn, signedIn, watchPolicy } from './helpers'

const until = '2027-02-21T02:58:36Z'

type Cert = { present: boolean; usable: boolean; problem?: string; subject?: string; issuer?: string; notAfter?: string; trusted: boolean }
type View = { configured: boolean; reachable: boolean; mode?: string; active?: string; domain?: Cert; uploaded?: Cert }

const domain: Cert = { present: true, usable: true, subject: 'hearth.test', issuer: 'YE1', notAfter: until, trusted: true }
const none: Cert = { present: false, usable: false, trusted: false }
const uploaded: Cert = { present: true, usable: true, subject: 'Apple Distribution: Example Ltd (ABCDE12345)', issuer: 'Apple Worldwide Developer Relations Certification Authority', notAfter: until, trusted: false }

async function admin(page: Page) {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
}

test('without a signer the section says there is none', async ({ page }, info) => {
  const policy = watchPolicy(page)
  await admin(page)
  await page.goto('/admin/profile-signing')
  await expect(page.getByRole('heading', { name: 'Profile signing', level: 1 })).toBeVisible()
  await expect(page.getByText('No signing service')).toBeVisible()
  await shot(page, info, 'profile-signing-none')
  expect(policy).toEqual([])
})

test('the admin sees the certificates, chooses one, uploads and removes one', async ({ page }, info) => {
  const policy = watchPolicy(page)
  let view: View = { configured: true, reachable: true, mode: 'domain', active: 'domain', domain, uploaded: none }
  const sent: { method: string; path: string; body: unknown }[] = []
  await page.route('**/api/v1/admin/profile-signing**', async (route: Route) => {
    const req = route.request()
    const path = new URL(req.url()).pathname.replace('/api/v1', '')
    const body = req.postData() ? JSON.parse(req.postData()!) : null
    sent.push({ method: req.method(), path, body })
    if (req.method() === 'PUT' && path.endsWith('/mode')) view = { ...view, mode: body.mode, active: body.mode === 'off' ? undefined : body.mode }
    if (req.method() === 'PUT' && path.endsWith('/certificate')) view = { ...view, mode: 'uploaded', active: 'uploaded', uploaded }
    if (req.method() === 'DELETE') view = { ...view, mode: 'domain', active: 'domain', uploaded: none }
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(view) })
  })
  await admin(page)
  await page.goto('/admin/profile-signing')
  const server = page.getByRole('region', { name: 'Server certificate' })
  await expect(page.getByText('Signed', { exact: true })).toBeVisible()
  await expect(server.getByText('hearth.test')).toBeVisible()
  await expect(server.getByText('Usable')).toBeVisible()
  await expect(page.getByLabel('Sign with')).toHaveValue('domain')
  // Nothing uploaded: that choice is not offered yet.
  await expect(page.getByRole('option', { name: 'Uploaded certificate' })).toBeDisabled()
  await expect(page.getByRole('button', { name: 'Upload', exact: true })).toBeDisabled()
  await shot(page, info, 'profile-signing-1-server')

  // Unsigned, saved.
  await page.getByLabel('Sign with').selectOption('off')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  await expect(page.getByText('Unsigned', { exact: true }).first()).toBeVisible()
  expect(sent.at(-1)).toEqual({ method: 'PUT', path: '/admin/profile-signing/mode', body: { mode: 'off' } })

  // An upload: the file's bytes in base64 and the password.
  const p12 = Buffer.from([0x30, 0x82, 0x01, 0x02, 0xff, 0x00, 0x41])
  await page.getByLabel('Certificate file').setInputFiles({ name: 'distribution.p12', mimeType: 'application/x-pkcs12', buffer: p12 })
  await expect(page.getByText('distribution.p12')).toBeVisible()
  await page.getByLabel('Password').fill('keychain pw')
  await page.getByRole('button', { name: 'Upload', exact: true }).click()
  await expect(page.getByText('Uploaded', { exact: true })).toBeVisible()
  expect(sent.at(-1)).toEqual({ method: 'PUT', path: '/admin/profile-signing/certificate', body: { file: p12.toString('base64'), password: 'keychain pw' } })
  const up = page.getByRole('region', { name: 'Uploaded certificate' })
  await expect(up.getByText('Apple Distribution: Example Ltd (ABCDE12345)')).toBeVisible()
  await expect(page.getByLabel('Sign with')).toHaveValue('uploaded')
  await expect(page.getByLabel('Password')).toHaveValue('')
  await shot(page, info, 'profile-signing-2-uploaded')

  // Removed, after the question.
  await up.getByRole('button', { name: 'Remove' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click()
  await expect(page.getByText('Removed', { exact: true })).toBeVisible()
  expect(sent.at(-1)?.method).toBe('DELETE')
  await expect(up.getByText('Apple Distribution: Example Ltd (ABCDE12345)')).toHaveCount(0)
  await expect(page.getByLabel('Sign with')).toHaveValue('domain')
  expect(policy).toEqual([])
})

test('a certificate that cannot sign says why, and a silent signer says so', async ({ page }, info) => {
  let view: View = {
    configured: true, reachable: true, mode: 'domain',
    domain: { present: true, usable: false, problem: 'not trusted for hearth.test: x509: certificate signed by unknown authority', subject: 'hearth.test', issuer: 'hearth.test', notAfter: until, trusted: false },
    uploaded: none,
  }
  await page.route('**/api/v1/admin/profile-signing', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(view) }))
  await admin(page)
  await page.goto('/admin/profile-signing')
  await expect(page.getByText('Not usable')).toBeVisible()
  await expect(page.getByText(/^not trusted for hearth\.test/)).toBeVisible()
  await expect(page.getByText('Unsigned', { exact: true }).first()).toBeVisible()
  await shot(page, info, 'profile-signing-3-not-usable')

  view = { configured: true, reachable: false }
  await page.reload()
  await expect(page.getByText('Not answering')).toBeVisible()
  await shot(page, info, 'profile-signing-4-not-answering')
})
