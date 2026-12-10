// What happens to the DNS records Hearth Mail published for a domain, on
// Administration, Mailboxes, Domains (internal/mailadmin dnsremoval.go),
// against the throwaway mail server on a Hearth Mail image and its DNS
// stand-in (scripts/mailtest/dns.sh: BIND taking signed updates; nothing
// real is published). Switched to manual, the published records are
// listed as kept by hand and a removal would leave them; with automatic
// DNS the removal names them as removed, and they leave the zone. A
// removal the provider refuses (a wrong key) is listed with the reason and
// the records it left, and is tried again or dismissed. Everything made
// on the shared server is removed, also when a step fails. Screenshots
// maildnsrm-*.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, isPhone, shot, signIn, signedIn, unique } from './helpers'
import { needMail } from './mail'

const env = process.env
/**
 * The mail server and its DNS stand-in (needMail: skipped without them,
 * failed on a Hearth Mail server, beside which scripts/mail-server.sh
 * always starts the stand-in).
 */
const needs = () => {
  needMail(!env.MAIL_TEST_JMAP_URL || !env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
  needMail(!env.MAIL_TEST_DNS_SERVER || !env.MAIL_TEST_DNS_ZONES, 'needs the DNS stand-in (MAIL_TEST_DNS_*)')
}

type Records = { published: { name: string; type: string }[]; removedWithDomain: boolean; tracksPublished: boolean; confirm?: string }
type Removal = { id: string; domain: string; state: string; reason?: string; left: unknown[] }
type Overview = { domains: { id: string; name: string }[]; dnsRemovals: Removal[] }

/** One call to the mail server's own management API, with its admin key. */
async function jmap(method: string, args: Record<string, unknown>) {
  const session = await (await fetch(`${env.MAIL_TEST_JMAP_URL}/jmap/session`, { headers: { Authorization: `Bearer ${env.MAIL_TEST_ADMIN_TOKEN}` } })).json()
  const cap = ['urn:hearth-mail:jmap', 'urn:inbuxa:jmap', 'urn:stalwart:jmap'].find((c) => c in session.capabilities)!
  const res = await fetch(`${env.MAIL_TEST_JMAP_URL}/jmap/`, {
    method: 'POST', headers: { Authorization: `Bearer ${env.MAIL_TEST_ADMIN_TOKEN}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ using: ['urn:ietf:params:jmap:core', cap], methodCalls: [[method, args, '0']] }),
  })
  const [[name, out]] = (await res.json()).methodResponses
  if (name === 'error') throw new Error(`${method}: ${JSON.stringify(out)}`)
  return out
}

/** No sideways scroll and nothing past the screen's right edge. */
async function fits(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0)
}

test('published DNS records are kept by hand, removed with their domain, or listed when left behind', async ({ page, baseURL }, info) => {
  needs()
  test.setTimeout(240_000)
  // The stand-in's zones: the first two are the Go tests', then two for
  // each browser project, which may share one mail server.
  const zones = env.MAIL_TEST_DNS_ZONES!.split(' ')
  const [kept, refused] = isPhone(info) ? [zones[4], zones[5]] : [zones[2], zones[3]]
  const admin = await api(baseURL!, 'admin', adminPassword())
  const tag = unique(info, 'ns')
  const account = `Stand-in ${tag}`
  const key = (secret: string) => ({ '@type': 'Value', secret })
  const made = await jmap('x:DnsServer/set', { create: { s: {
    '@type': 'Tsig', description: account, host: env.MAIL_TEST_DNS_SERVER, port: 53, protocol: 'tcp',
    keyName: env.MAIL_TEST_DNS_KEY_NAME, key: key(env.MAIL_TEST_DNS_KEY!), tsigAlgorithm: 'hmac-sha256' } } })
  const provider = made.created?.s?.id as string
  expect(provider, JSON.stringify(made.notCreated)).toBeTruthy()
  const setKey = (secret: string) => jmap('x:DnsServer/set', { update: { [provider]: { key: key(secret) } } })
  const wrongKey = Buffer.from(`not the key ${tag}`.padEnd(32, '.')).toString('base64')
  const overview = () => admin.call('GET', '/admin/mail/domains') as Promise<Overview>
  const removal = async (zone: string) => (await overview()).dnsRemovals.find((r) => r.domain === zone)
  const recordsOf = (id: string) => admin.call('GET', `/admin/mail/domains/${id}/records`) as Promise<Records>
  // A domain of the zone's name, published through the stand-in.
  const publish = async (zone: string, made?: string) => {
    const d = made ? { id: made } : await admin.call('POST', '/admin/mail/domains', { name: zone }) as { id: string }
    await admin.call('PUT', `/admin/mail/domains/${d.id}/dns`, { provider })
    await expect.poll(async () => ((await admin.call('GET', `/admin/mail/domains/${d.id}/records`)) as Records).published
      .some((r) => r.type === 'MX' && r.name === zone), { timeout: 60_000 }).toBe(true)
    return d.id
  }
  // A domain removed while the key is wrong: its removal ends failed.
  const failRemoval = async (zone: string) => {
    const id = await publish(zone)
    await setKey(wrongKey)
    await admin.call('DELETE', `/admin/mail/domains/${id}?confirm=${(await recordsOf(id)).confirm}`)
    await expect.poll(async () => (await removal(zone))?.state, { timeout: 60_000 }).toBe('failed')
  }
  try {
    const keptID = (await admin.call('POST', '/admin/mail/domains', { name: kept }) as { id: string }).id
    // A Hearth Mail build before dns-publish keeps no list: the plain
    // question's test below is the one for it. The server says which.
    test.skip(!(await recordsOf(keptID)).tracksPublished, 'this mail server keeps no list of the records it published')
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/mailboxes')
    await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Domains' }).click()

    // Nothing published yet: the question names no records. A publish
    // lands before the answer: the removal is refused, and the question
    // shows the records that would now go.
    const row = page.getByRole('button', { name: new RegExp(kept.replace(/\./g, '\\.')) })
    await row.click()
    const dialog = page.getByRole('dialog', { name: kept })
    await expect(dialog.getByRole('region', { name: 'DNS records' }).locator('li').first()).toBeVisible()
    await dialog.getByRole('button', { name: 'Remove domain' }).click()
    const ask = page.getByRole('dialog', { name: 'Remove domain' })
    await expect(ask.getByText(`Remove ${kept} from the mail server?`)).toBeVisible()
    await expect(ask.getByRole('region')).toHaveCount(0)
    await publish(kept, keptID)
    await ask.getByRole('button', { name: 'Remove domain' }).click()
    await expect(ask.getByRole('region', { name: 'Removed from DNS' }).locator('li', { has: page.getByText('MX', { exact: true }) })).toBeVisible()
    await shot(page, info, 'maildnsrm-changed')
    // The dialog follows: the domain now publishes automatically.
    await expect(row).toContainText('DNS automatic')
    expect((await overview()).domains.some((d) => d.id === keptID)).toBe(true)
    await ask.getByRole('button', { name: 'Cancel' }).click()
    await expect(ask).toHaveCount(0)

    // Manual: the published records are the admin's, and a removal would
    // leave them.
    await dialog.getByLabel('DNS publishing').selectOption({ label: 'Manual' })
    const keptList = dialog.getByRole('region', { name: 'Kept by hand' })
    await expect(keptList.getByText(kept, { exact: true }).first()).toBeVisible()
    await expect(keptList.locator('li', { has: page.getByText('MX', { exact: true }) })).toContainText('10 ')
    await fits(page)
    await shot(page, info, 'maildnsrm-kept')
    await dialog.getByRole('button', { name: 'Remove domain' }).click()
    await expect(ask.getByRole('region', { name: 'Left in DNS' }).locator('li', { has: page.getByText('MX', { exact: true }) })).toBeVisible()
    await expect(ask.getByRole('region', { name: 'Removed from DNS' })).toHaveCount(0)
    await shot(page, info, 'maildnsrm-left')
    // Removed so: the domain goes, its records stay where they are, and
    // no removal is queued for them.
    await ask.getByRole('button', { name: 'Remove domain' }).click()
    await expect(dialog).toHaveCount(0)
    await expect(row).toHaveCount(0)
    expect((await overview()).domains.some((d) => d.id === keptID)).toBe(false)
    expect(await removal(kept)).toBeUndefined()
    await page.waitForTimeout(2_000)
    expect(await removal(kept)).toBeUndefined()

    // The domain again, automatic: the removal names them as removed, and
    // they go.
    const againID = await publish(kept)
    await page.reload()
    await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Domains' }).click()
    await row.click()
    await expect(dialog.getByRole('region', { name: 'DNS records' }).locator('li').first()).toBeVisible()
    await dialog.getByRole('button', { name: 'Remove domain' }).click()
    await expect(ask.getByRole('region', { name: 'Removed from DNS' }).locator('li', { has: page.getByText('MX', { exact: true }) })).toBeVisible()
    await fits(page)
    await shot(page, info, 'maildnsrm-removed')
    await ask.getByRole('button', { name: 'Remove domain' }).click()
    await expect(dialog).toHaveCount(0)
    await expect(row).toHaveCount(0)
    await expect.poll(async () => (await overview()).domains.some((d) => d.id === againID)).toBe(false)
    await expect.poll(async () => (await removal(kept)) === undefined, { timeout: 60_000 }).toBe(true)

    // Refused by the provider: listed with the reason and what is left.
    await failRemoval(refused)
    await page.reload()
    await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Domains' }).click()
    const removals = page.getByRole('region', { name: 'DNS removals' })
    const item = removals.locator('li', { hasText: refused }).first()
    await expect(item.getByText('Failed', { exact: true })).toBeVisible()
    await expect(item.getByText(/^The DNS provider refused/)).toBeVisible()
    await expect(item.locator('li', { has: page.getByText('MX', { exact: true }) })).toBeVisible()
    await fits(page)
    await shot(page, info, 'maildnsrm-failed')
    // Tried again with the key fixed: the records go, and so does the item.
    await setKey(env.MAIL_TEST_DNS_KEY!)
    await item.getByRole('button', { name: 'Try again' }).click()
    await expect.poll(async () => (await removal(refused)) === undefined, { timeout: 60_000 }).toBe(true)
    await page.reload()
    await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Domains' }).click()
    await expect(page.getByRole('heading', { name: 'DNS providers' })).toBeVisible()
    await expect(removals).toHaveCount(0)

    // Failed again, dismissed: the item goes, the records stay.
    await failRemoval(refused)
    await page.reload()
    await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Domains' }).click()
    await removals.locator('li', { hasText: refused }).first().getByRole('button', { name: 'Dismiss' }).click()
    await page.getByRole('dialog', { name: 'Dismiss' }).getByRole('button', { name: 'Dismiss' }).click()
    await expect(removals).toHaveCount(0)
    expect(await removal(refused)).toBeUndefined()
  } finally {
    await setKey(env.MAIL_TEST_DNS_KEY!).catch(() => undefined)
    for (const d of (await overview()).domains.filter((d) => d.name === kept || d.name === refused)) {
      await admin.call('PUT', `/admin/mail/domains/${d.id}/dns`, { provider: '' }).catch(() => undefined)
      await admin.call('DELETE', `/admin/mail/domains/${d.id}`).catch(() => undefined)
    }
    for (const r of (await overview()).dnsRemovals.filter((r) => r.domain === kept || r.domain === refused)) {
      await jmap('x:Task/set', { destroy: [r.id] }).catch(() => undefined)
    }
    await jmap('x:DnsServer/set', { destroy: [provider] }).catch(() => undefined)
    await admin.dispose()
  }
})

// A mail server that keeps no list of what it published (an upstream
// image, as live today): the removal asks the plain question, names no
// records and asks nothing of them first.
test('without a published list the removal asks the plain question', async ({ page, baseURL }, info) => {
  needMail(!env.MAIL_TEST_JMAP_URL || !env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
  const admin = await api(baseURL!, 'admin', adminPassword())
  const domain = `${unique(info, 'plain').toLowerCase()}.test`
  const made = await admin.call('POST', '/admin/mail/domains', { name: domain }) as { id: string }
  try {
    const recs = await admin.call('GET', `/admin/mail/domains/${made.id}/records`) as Records
    // The server says whether it keeps the list; with one, the test above.
    test.skip(recs.tracksPublished, 'this mail server keeps the list of the records it published: the test above')
    expect(recs).toMatchObject({ published: [], removedWithDomain: false, tracksPublished: false })
    expect(recs.confirm).toBeUndefined()
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/mailboxes')
    await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Domains' }).click()
    await page.getByRole('button', { name: new RegExp(domain.replace(/\./g, '\\.')) }).click()
    const dialog = page.getByRole('dialog', { name: domain })
    await expect(dialog.getByRole('region', { name: 'DNS records' }).locator('li').first()).toBeVisible()
    let asked = 0
    page.on('request', (r) => { if (r.url().endsWith(`/admin/mail/domains/${made.id}/records`)) asked++ })
    await dialog.getByRole('button', { name: 'Remove domain' }).click()
    const ask = page.getByRole('dialog', { name: 'Remove domain' })
    await expect(ask.getByText(`Remove ${domain} from the mail server?`)).toBeVisible()
    await expect(ask.getByRole('region')).toHaveCount(0)
    expect(asked).toBe(0)
    await shot(page, info, 'maildnsrm-plain')
    await ask.getByRole('button', { name: 'Remove domain' }).click()
    await expect(dialog).toHaveCount(0)
    await expect.poll(async () => ((await admin.call('GET', '/admin/mail/domains')) as Overview).domains.some((d) => d.id === made.id)).toBe(false)
  } finally {
    await admin.call('DELETE', `/admin/mail/domains/${made.id}`).catch(() => undefined)
    await admin.dispose()
  }
})
