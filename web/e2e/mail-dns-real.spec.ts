// A real publish of a mail domain's DNS records through a provider, set
// up from Administration, Mailboxes, Domains: the one mail test that
// writes to a real DNS zone. It runs only when someone prepares it by
// hand, and skips otherwise:
//
// - web/e2e/mail-dns-real.domain (git-ignored, never committed): one line,
//   the mail domain to publish, a name made for the test under a zone
//   its owner lent for it. With only this file the first test runs: it
//   lists the records a publish would write and writes nothing.
// - MAIL_TEST_DNS_TOKEN_FILE: the path of a file with a token for that
//   zone alone, put on the machine by the zone's owner and deleted by
//   them after. The token is read here and sent once, with Node's own
//   fetch (so no trace or report of the browser holds it), to this run's
//   Hearth, which gives it to the throwaway mail server.
// - MAIL_TEST_INTERNET=cloudflare: the throwaway mail server reaches the
//   provider's API (scripts/mail-server.sh).
//
// The domain must be one name under the zone, three labels at least
// (realDomain), and must not answer an NS lookup itself (zoneApex): never
// a zone's own apex, whose real MX and TXT records a publish would
// replace. Both are checked before anything is made on the server.
//
// The mail server removes no record it published, not on the switch back
// to Manual and not with the domain: the test prints every name and type
// it wrote ("DNS-REAL wrote"), and the zone's owner removes them.
// No mailbox is made and no mail is sent.
//
// Run this spec alone, nothing else in the same run (mail-dns.spec's
// refused token counts against the provider's limit on failed sign-ins),
// with --workers=1 and the projects desktop then phone. The desktop
// project publishes and, at its end, passed, failed or out of time
// (test.afterEach), puts the throwaway server back: Manual, the domain
// and the provider account (so the token) removed. The phone project
// only checks that nothing of it is left.
// Screenshots maildns-published*.
import { promises as dns } from 'node:dns'
import { existsSync, readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, isPhone, shot, signIn, signedIn } from './helpers'
import { needMail } from './mail'

/** One DNS label: letters, digits and inner hyphens. */
const label = '[a-z0-9](?:[a-z0-9-]*[a-z0-9])?'
/** Three labels at least: a name under a zone, never the zone itself. */
const underZone = new RegExp(`^${label}(?:\\.${label}){2,}$`)

/**
 * The domain file's name, or why it is refused: one line holding one
 * name of three labels or more. A zone's apex (two labels) is refused,
 * as is anything else: a publish there would replace the zone's real MX
 * and TXT records.
 */
function realDomain(text: string): { domain: string, error: string } {
  const lines = text.split(/\r?\n/).map((l) => l.trim()).filter(Boolean)
  if (lines.length !== 1) return { domain: '', error: `web/e2e/mail-dns-real.domain must hold one line, not ${lines.length}` }
  const name = lines[0].toLowerCase().replace(/\.$/, '')
  if (!underZone.test(name)) {
    return { domain: '', error: `web/e2e/mail-dns-real.domain: "${lines[0]}" is not one name of three labels or more under a zone (never a zone's apex)` }
  }
  return { domain: name, error: '' }
}

/**
 * Why the name must not be published, or "": a name that answers an NS
 * lookup is a zone's apex itself (a sub-zone lent on its own, or a
 * domain under a three-label suffix such as co.uk), whose real MX and
 * TXT records a publish would replace; three labels do not rule that
 * out. No such name (ENOTFOUND) or no NS records there (ENODATA) is a
 * name under a zone. Any other answer (no resolver reached) refuses
 * too: an unchecked name is not taken as safe. resolveNs is Node's, or a
 * stand-in in the guard's own test.
 */
async function zoneApex(name: string, resolveNs: (n: string) => Promise<string[]> = (n) => dns.resolveNs(n)): Promise<string> {
  try {
    const ns = await resolveNs(name)
    return ns.length > 0 ? `web/e2e/mail-dns-real.domain: "${name}" is a zone itself (its name servers: ${ns.join(', ')}); give a name under it` : ''
  } catch (e) {
    const code = (e as { code?: string }).code
    if (code === 'ENODATA' || code === 'ENOTFOUND') return ''
    return `web/e2e/mail-dns-real.domain: could not tell whether "${name}" is a zone (${code ?? String(e)}); nothing is published unchecked`
  }
}

const domainFile = path.join(path.dirname(fileURLToPath(import.meta.url)), 'mail-dns-real.domain')
const read = existsSync(domainFile) ? realDomain(readFileSync(domainFile, 'utf8')) : { domain: '', error: '' }
const domain = read.domain
/**
 * A domain file that is there but refused fails every test that needs it:
 * its shape (realDomain), then, before anything is made on the server,
 * that the name is not a zone itself (zoneApex).
 */
const domainOK = async () => {
  if (read.error) throw new Error(read.error)
  const apex = domain ? await zoneApex(domain) : ''
  if (apex) throw new Error(apex)
}
const tokenFile = process.env.MAIL_TEST_DNS_TOKEN_FILE ?? ''
const account = 'Real publish test'

type Rec = { name: string; type: string; value: string }
type Overview = { dnsProviders: { id: string; kind: string; name: string }[]; domains: { id: string; name: string; dns: string; publish?: string; publishError?: string }[] }

/** A record's name without the last dot, lower case. */
const plain = (name: string) => name.replace(/\.$/, '').toLowerCase()
/** At the mail domain or under it: the only names a publish may write. */
const within = (name: string) => plain(name) === domain || plain(name).endsWith('.' + domain)

/**
 * Hearth's API as the admin, over Node's own fetch: nothing sent through
 * it is in Playwright's traces, which is why the token goes this way.
 */
async function session(baseURL: string) {
  const res = await fetch(baseURL + '/api/v1/auth/signin', {
    method: 'POST', headers: { 'Content-Type': 'application/json', Origin: baseURL },
    body: JSON.stringify({ login: 'admin', password: adminPassword() }),
  })
  expect(res.status).toBe(200)
  const cookie = res.headers.getSetCookie().map((c) => c.split(';')[0]).join('; ')
  const csrf = (await res.json()).csrf as string
  return async (method: string, p: string, data?: unknown) => {
    const r = await fetch(baseURL + '/api/v1' + p, {
      method, headers: { 'Content-Type': 'application/json', Origin: baseURL, Cookie: cookie, 'X-CSRF-Token': csrf },
      body: data === undefined ? undefined : JSON.stringify(data),
    })
    // Never the request's body in an error: it may be the token. Nor the
    // answer's to the provider account's POST: it might echo the token.
    const secret = method === 'POST' && p === '/admin/mail/dns-providers'
    if (r.status >= 400) throw new Error(`${method} ${p}: ${r.status}${secret ? '' : ' ' + await r.text()}`)
    return r.status === 204 ? null : r.json()
  }
}

/** The records the server would publish for the domain: all it lists but CAA and TLSA, which it publishes only when asked. */
async function expected(call: Awaited<ReturnType<typeof session>>, id: string): Promise<Rec[]> {
  const got = await call('GET', `/admin/mail/domains/${id}/records`) as { records: Rec[] }
  return got.records.filter((r) => r.type !== 'CAA' && r.type !== 'TLSA')
}

/** Every name and type once, sorted, for the lists printed. */
const names = (recs: Rec[]) => [...new Set(recs.map((r) => `${plain(r.name)} ${r.type}`))].sort()

/** Whether a resolver answers the name and type at all (the values are compared for the kinds that are plain to compare). */
async function answers(resolver: dns.Resolver, rec: Rec): Promise<boolean> {
  const name = plain(rec.name)
  try {
    if (rec.type === 'TXT') return (await resolver.resolveTxt(name)).some((chunks) => chunks.join('') === rec.value)
    if (rec.type === 'MX') return (await resolver.resolveMx(name)).some((mx) => rec.value.toLowerCase().includes(plain(mx.exchange)))
    if (rec.type === 'CNAME') return (await resolver.resolveCname(name)).some((c) => plain(c) === plain(rec.value))
    if (rec.type === 'SRV') return (await resolver.resolveSrv(name)).length > 0
    return (await resolver.resolve(name, rec.type)).length > 0
  } catch {
    return false
  }
}

/**
 * The records of the list a resolver does not answer yet, asked until they
 * come or the deadline passes. One deadline for all the resolvers asked,
 * so the test's DNS rounds end well inside its time.
 */
async function missing(servers: string[], recs: Rec[], end: number): Promise<string[]> {
  const resolver = new dns.Resolver({ timeout: 5000, tries: 2 })
  resolver.setServers(servers)
  let left = recs
  while (left.length > 0 && Date.now() < end) {
    const still: Rec[] = []
    for (const r of left) if (!(await answers(resolver, r))) still.push(r)
    left = still
    if (left.length > 0) await new Promise((done) => setTimeout(done, 5000))
  }
  return names(left)
}

/**
 * One name server of the zone the domain is in: the nearest name above
 * it (or itself) that has NS records. The zone may have more than two
 * labels (a zone lent under another), so it is looked up, not assumed.
 */
async function zoneServer(name: string): Promise<string> {
  const labels = name.split('.')
  for (let i = 0; i < labels.length - 1; i++) {
    const ns = await dns.resolveNs(labels.slice(i).join('.')).catch(() => [] as string[])
    if (ns.length > 0) return ns[0]
  }
  throw new Error(`no zone with name servers above ${name}`)
}

async function openDomains(page: Page) {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/mailboxes')
  await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Domains' }).click()
}

/**
 * The publish test's clean-up, run by test.afterEach: the throwaway server
 * put back, Manual, the domain and the provider account removed, so the
 * token is not left in its data. In a hook of its own, with two minutes
 * more, it runs whole even when the test ran out of its time; in the
 * test's finally it could be cut there. The records stay in the zone for
 * its owner to remove (see the top).
 */
let cleanup: (() => Promise<void>) | undefined
test.afterEach(async ({ baseURL: _ }, info) => {
  const undo = cleanup
  cleanup = undefined
  if (!undo) return
  info.setTimeout(info.timeout + 120_000)
  await undo()
})

test('the domain file is refused unless it names one name under a zone', async () => {
  // No file, no token, no server: the guard alone.
  expect(realDomain('mail.zone.example\n')).toEqual({ domain: 'mail.zone.example', error: '' })
  expect(realDomain('  Mail.Zone.Example.  ').domain).toBe('mail.zone.example')
  expect(realDomain('a.b.zone.example').domain).toBe('a.b.zone.example')
  for (const bad of ['', 'zone.example', 'example', 'mail.zone.example\nother.zone.example', 'mail zone.example.org',
    '*.zone.example', '-a.zone.example', 'a..zone.example', 'mail.zone.example/x', 'https://mail.zone.example']) {
    expect(realDomain(bad).error, JSON.stringify(bad)).not.toBe('')
    expect(realDomain(bad).domain).toBe('')
  }
  // A name that is a zone itself is refused, whatever its labels; a name
  // under one is taken; a lookup that fails otherwise refuses. Stand-ins
  // for the resolver: nothing is asked of real DNS here.
  const fail = (code: string) => () => Promise.reject(Object.assign(new Error(code), { code }))
  expect(await zoneApex('mail.zone.example', () => Promise.resolve(['ns1.provider.example']))).toContain('is a zone itself')
  expect(await zoneApex('mail.zone.example', () => Promise.resolve([]))).toBe('')
  expect(await zoneApex('mail.zone.example', fail('ENODATA'))).toBe('')
  expect(await zoneApex('mail.zone.example', fail('ENOTFOUND'))).toBe('')
  expect(await zoneApex('mail.zone.example', fail('ETIMEOUT'))).toContain('could not tell')
  expect(await zoneApex('mail.zone.example', fail('ESERVFAIL'))).toContain('could not tell')
})

test('the records a real publish would write are all at or under the mail domain', async ({ baseURL }) => {
  await domainOK()
  test.skip(!domain, 'needs web/e2e/mail-dns-real.domain (a real publish, prepared by hand)')
  needMail(!process.env.MAIL_TEST_JMAP_URL || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
  const call = await session(baseURL!)
  const have = (await call('GET', '/admin/mail/domains') as Overview).domains.find((d) => d.name === domain)
  const id = have?.id ?? (await call('POST', '/admin/mail/domains', { name: domain }) as { id: string }).id
  try {
    const recs = await expected(call, id)
    console.log(`DNS-REAL expected ${JSON.stringify(names(recs))}`)
    expect(recs.length).toBeGreaterThan(3)
    expect(recs.filter((r) => !within(r.name)).map((r) => r.name)).toEqual([])
  } finally {
    // Only a domain this test made, still unpublished, goes again.
    if (!have) await call('DELETE', `/admin/mail/domains/${id}`).catch(() => undefined)
  }
})

test('a domain is published through a real provider account, and the records are in public DNS', async ({ page, baseURL }, info) => {
  await domainOK()
  test.skip(!domain || !tokenFile, 'needs web/e2e/mail-dns-real.domain and MAIL_TEST_DNS_TOKEN_FILE (a real publish, prepared by hand)')
  test.skip(process.env.MAIL_TEST_INTERNET !== 'cloudflare', 'needs the throwaway mail server started with MAIL_TEST_INTERNET=cloudflare')
  needMail(!process.env.MAIL_TEST_JMAP_URL || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
  test.setTimeout(600_000)
  const call = await session(baseURL!)
  const overview = () => call('GET', '/admin/mail/domains') as Promise<Overview>
  const state = async () => (await overview()).domains.find((d) => d.name === domain)
  // What the desktop project may leave behind: the domain and the
  // provider account, which holds the token.
  const leftOver = async () => {
    const o = await overview()
    return { domain: o.domains.some((d) => d.name === domain), providers: o.dnsProviders.filter((p) => p.name === account).length }
  }
  if (isPhone(info)) {
    // One publish a run, by the desktop project. Here only the check that
    // it put the throwaway server back.
    expect(await leftOver(), 'the desktop project left the domain or the provider account (its token) on the throwaway server')
      .toEqual({ domain: false, providers: 0 })
    return
  }
  expect(await state(), 'the domain is on the throwaway server already: a run before left it').toBeUndefined()
  let id = ''
  // What test.afterEach undoes, passed or failed or out of time.
  cleanup = async () => {
    if (id) {
      await call('PUT', `/admin/mail/domains/${id}/dns`, { provider: '' }).catch(() => undefined)
      const d = await state().catch(() => undefined)
      if (d) expect.soft(d.dns, 'back to manual').toBe('manual')
      await call('DELETE', `/admin/mail/domains/${id}`).catch(() => undefined)
    }
    for (const p of (await overview().catch(() => ({ dnsProviders: [] as Overview['dnsProviders'] }))).dnsProviders.filter((p) => p.name === account)) {
      await call('DELETE', `/admin/mail/dns-providers/${p.id}`).catch(() => undefined)
    }
    const left = await leftOver().catch((e) => `the server could not be asked: ${e}`)
    expect.soft(left, 'the throwaway server was not put back').toEqual({ domain: false, providers: 0 })
    console.log('DNS-REAL the throwaway server is back to manual; the published records are still in the zone')
  }
  // Add the domain, check what would be written before anything is,
  // connect the account and publish, once.
  id = (await call('POST', '/admin/mail/domains', { name: domain }) as { id: string }).id
  const recs = await expected(call, id)
  expect(recs.filter((r) => !within(r.name)).map((r) => r.name), 'a name outside the mail domain: nothing was published').toEqual([])
  const token = readFileSync(tokenFile, 'utf8').trim()
  expect(token.length, 'the token file is empty').toBeGreaterThan(10)
  const provider = await call('POST', '/admin/mail/dns-providers', { kind: 'Cloudflare', name: account, token }) as { id: string }
  await call('PUT', `/admin/mail/domains/${id}/dns`, { provider: provider.id })
  console.log(`DNS-REAL publishing ${JSON.stringify(names(recs))}`)

  // Published, by the server's own tasks: none waiting, none failed. A
  // failure ends the wait at once, with the server's reason; a publish
  // still waiting after three minutes is reported as it stands.
  let last = ''
  await expect.poll(async () => {
    const d = await state()
    last = `${d?.publish} ${d?.publishError ?? ''}`.trim()
    if (d?.publish === 'failed') throw new Error(`the publish failed: ${d.publishError}`)
    return d?.publish
  }, { timeout: 180_000, intervals: [2000], message: () => `the publish stands at: ${last}` }).toBe('published')

  // Public DNS: one of the zone's own name servers, then two public
  // resolvers. Each record of the list is there.
  const ns = await zoneServer(domain)
  const authoritative = await dns.resolve4(ns)
  // Four minutes for all three, at most: with the three minutes' wait
  // for the publish above, the test ends inside its ten.
  const dnsEnd = Date.now() + 240_000
  for (const [who, servers] of [[`the zone's name server ${ns}`, authoritative], ['1.1.1.1', ['1.1.1.1']], ['8.8.8.8', ['8.8.8.8']]] as const) {
    const gone = await missing([...servers], recs, dnsEnd)
    console.log(`DNS-REAL ${who}: ${recs.length - gone.length} of ${recs.length} records answered${gone.length ? `, missing ${JSON.stringify(gone)}` : ''}`)
    expect.soft(gone, `not in DNS at ${who}`).toEqual([])
  }
  console.log(`DNS-REAL wrote ${JSON.stringify(names(recs))}`)

  // The Domains screen says so.
  await openDomains(page)
  await expect(page.locator('li', { hasText: domain }).getByText('DNS published', { exact: true })).toBeVisible()
  await shot(page, info, 'maildns-published-list')
  await page.getByRole('button', { name: new RegExp(domain.replace(/\./g, '\\.')) }).click()
  const dialog = page.getByRole('dialog', { name: domain })
  await expect(dialog.getByText('Automatic · published', { exact: true })).toBeVisible()
  await shot(page, info, 'maildns-published')
})
