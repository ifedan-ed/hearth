// Automatic DNS publishing set up from Administration, Mailboxes, Domains
// (internal/mailadmin dns.go) against the throwaway mail server
// (scripts/mail-server.sh) with its admin's API key: a DNS provider
// account connected with a token (made up: nothing real is published),
// a domain switched to publishing through it and back to manual, and
// the account removed. The token is never shown or sent back. Everything
// made on the shared server is removed, also when a step fails.
// The last test is the provider refusing the publish: the real Cloudflare
// API, a made-up token and a made-up name under .test (nobody's zone),
// with the server let through to that one address
// (MAIL_TEST_INTERNET=cloudflare; skipped without it).
// Screenshots maildns-*.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, isPhone, shot, signIn, signedIn, unique } from './helpers'
import { needMail } from './mail'

const needs = () => needMail(!process.env.MAIL_TEST_JMAP_URL || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')

type Overview = { dnsProviders: { id: string; kind: string; name: string }[]; domains: { id: string; name: string; dns: string; dnsProvider?: string; publish?: string; publishError?: string }[] }

/** No sideways scroll and nothing past the screen's right edge. */
async function fits(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0)
}

test('an admin connects a DNS provider and has a domain published through it', async ({ page, baseURL }, info) => {
  needs()
  const admin = await api(baseURL!, 'admin', adminPassword())
  const tag = unique(info, 'dns').toLowerCase()
  const domain = `${tag}.test`, account = `Zone ${tag}`, token = `tok-${tag}-${Date.now()}`
  const made = await admin.call('POST', '/admin/mail/domains', { name: domain }) as { id: string }
  const overview = () => admin.call('GET', '/admin/mail/domains') as Promise<Overview>
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    // Every answer the page gets on the way, to see the token in none.
    const answers: Promise<string>[] = []
    page.on('response', (r) => { if (r.url().includes('/api/v1/admin/mail/')) answers.push(r.text().catch(() => '')) })
    await page.goto('/admin/mailboxes')
    await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Domains' }).click()

    // Connect: Cloudflare is the first choice; the token box is a password box.
    const providers = page.getByRole('region', { name: 'DNS providers' })
    await expect(providers.getByLabel('Provider')).toHaveValue('Cloudflare')
    await expect(providers.getByLabel('Token')).toHaveAttribute('type', 'password')
    await providers.getByLabel('Name').fill(account)
    await providers.getByLabel('Token').fill(token)
    await providers.getByRole('button', { name: 'Connect' }).click()
    await expect(providers.getByText(`Cloudflare · ${account}`)).toBeVisible()
    await expect(providers.getByLabel('Token')).toHaveValue('')
    await expect(page.locator('.toast')).toHaveCount(0, { timeout: 10_000 })
    await fits(page)
    await shot(page, info, 'maildns-providers')

    // The domain: published through the account, the list says so.
    const row = page.getByRole('button', { name: new RegExp(domain.replace(/\./g, '\\.')) })
    await row.click()
    const dialog = page.getByRole('dialog', { name: domain })
    const choice = dialog.getByLabel('DNS publishing')
    await expect(choice).toHaveValue('')
    await choice.selectOption({ label: `Cloudflare · ${account}` })
    await expect(row).toContainText('DNS automatic')
    const id = (await overview()).dnsProviders.find((p) => p.name === account)!.id
    expect((await overview()).domains.find((d) => d.id === made.id)).toMatchObject({ dns: 'automatic', dnsProvider: id })
    await expect(choice).toHaveValue(id)
    // The dialog follows: its state names automatic publishing.
    await expect(dialog.getByText(/^Automatic · (published|pending|failed)$/)).toBeVisible()
    await fits(page)
    await shot(page, info, 'maildns-domain')

    // An account a domain publishes through is not removed.
    const back = isPhone(info) ? dialog.getByRole('button', { name: 'Back' }) : dialog.getByRole('button', { name: 'Close' })
    await back.click()
    await expect(page.locator('li', { hasText: domain }).getByText(/^DNS (published|pending|failed)$/)).toBeVisible()
    await shot(page, info, 'maildns-automatic')
    await providers.getByRole('button', { name: `Remove Cloudflare · ${account}` }).click()
    await page.getByRole('button', { name: 'Remove', exact: true }).click()
    await expect(providers.getByText('Still in use on the mail server')).toBeVisible()
    await expect(providers.getByText(`Cloudflare · ${account}`)).toBeVisible()

    // Back to manual, then the account goes.
    await row.click()
    await choice.selectOption({ label: 'Manual' })
    await expect(row).toContainText('DNS manual')
    await back.click()
    await providers.getByRole('button', { name: `Remove Cloudflare · ${account}` }).click()
    await page.getByRole('button', { name: 'Remove', exact: true }).click()
    await expect(providers.getByText(`Cloudflare · ${account}`)).toHaveCount(0)

    // The token: in no answer to the page, and not in its text.
    for (const body of await Promise.all(answers)) expect(body).not.toContain(token)
    expect(await page.content()).not.toContain(token)
  } finally {
    await admin.call('PUT', `/admin/mail/domains/${made.id}/dns`, { provider: '' }).catch(() => undefined)
    await admin.call('DELETE', `/admin/mail/domains/${made.id}`).catch(() => undefined)
    for (const p of (await overview()).dnsProviders.filter((p) => p.name === account)) {
      await admin.call('DELETE', `/admin/mail/dns-providers/${p.id}`).catch(() => undefined)
    }
    await admin.dispose()
  }
})

test('a publish the provider refuses shows as failed, with the reason', async ({ page, baseURL }, info) => {
  test.skip(process.env.MAIL_TEST_INTERNET !== 'cloudflare', 'needs the throwaway mail server started with MAIL_TEST_INTERNET=cloudflare')
  needs()
  test.setTimeout(180_000)
  const admin = await api(baseURL!, 'admin', adminPassword())
  const tag = unique(info, 'dnsfail').toLowerCase()
  // A made-up token that is not of the shape of Cloudflare's, on purpose:
  // its form is refused outright and the publish fails at once
  // (TestMailAdminDNSFailed says why a well-formed one is not used).
  const domain = `${tag}.test`, account = `Refused ${tag}`, token = `tok-${tag}-${Date.now()}`
  const made = await admin.call('POST', '/admin/mail/domains', { name: domain }) as { id: string }
  const overview = () => admin.call('GET', '/admin/mail/domains') as Promise<Overview>
  try {
    const provider = await admin.call('POST', '/admin/mail/dns-providers', { kind: 'Cloudflare', name: account, token }) as { id: string }
    await admin.call('PUT', `/admin/mail/domains/${made.id}/dns`, { provider: provider.id })
    // The refusal is final: the server does not try again, the state is failed.
    await expect.poll(async () => (await overview()).domains.find((d) => d.id === made.id)?.publish, { timeout: 120_000 }).toBe('failed')
    const reason = (await overview()).domains.find((d) => d.id === made.id)!.publishError ?? ''
    // The provider's own words, once (not its raw answer per record).
    expect(reason).toContain('Authorization')
    expect(reason).not.toContain('{')
    expect(reason.length).toBeLessThanOrEqual(300)
    expect(reason).not.toContain(token)

    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/mailboxes')
    await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Domains' }).click()
    // The list marks the domain; its dialog gives the server's reason.
    await expect(page.locator('li', { hasText: domain }).getByText('DNS failed', { exact: true })).toBeVisible()
    await fits(page)
    await shot(page, info, 'maildns-failed-list')
    await page.getByRole('button', { name: new RegExp(domain.replace(/\./g, '\\.')) }).click()
    const dialog = page.getByRole('dialog', { name: domain })
    await expect(dialog.getByText('Automatic · failed', { exact: true })).toBeVisible()
    await expect(dialog.getByText(reason, { exact: true })).toBeVisible()
    await fits(page)
    // The reason stays inside the dialog, however long the server made it.
    const [box, text] = [await dialog.boundingBox(), await dialog.getByText(reason, { exact: true }).boundingBox()]
    expect(text!.x).toBeGreaterThanOrEqual(box!.x)
    expect(text!.x + text!.width).toBeLessThanOrEqual(box!.x + box!.width + 1)
    await shot(page, info, 'maildns-failed')
    expect(await page.content()).not.toContain(token)
  } finally {
    await admin.call('PUT', `/admin/mail/domains/${made.id}/dns`, { provider: '' }).catch(() => undefined)
    await admin.call('DELETE', `/admin/mail/domains/${made.id}`).catch(() => undefined)
    for (const p of (await overview()).dnsProviders.filter((p) => p.name === account)) {
      await admin.call('DELETE', `/admin/mail/dns-providers/${p.id}`).catch(() => undefined)
    }
    await admin.dispose()
  }
})
