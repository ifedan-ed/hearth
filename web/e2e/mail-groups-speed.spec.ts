// Opening Mail, measured for group mailboxes (docs/performance.md, "Mail:
// group mailboxes"): what a person who is in no group pays for the
// feature (nothing: the same requests and the same time to a usable
// list), and what a member's group mailbox adds (one request, after the
// list is usable). Two people on the throwaway Hearth Mail, one of them a
// member of a group mailbox; each opens Mail five times. The requests to
// Hearth's mail API during each opening are listed. The file uses nothing
// of the feature itself, so it runs the same on the code before it, for
// the figures it is compared with. Desktop only.
import { expect, test, type Browser } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, password, signIn, signedIn, unique } from './helpers'
import { deliver, jmapBase, message, openMail, row, signInAs, type Box } from './mail'

const SECRET = 'a-long-password-4'
const MESSAGES = 30
const ROUNDS = 15
const median = (xs: number[]) => [...xs].sort((x, y) => x - y)[Math.floor(xs.length / 2)]
const r1 = (x: number) => Math.round(x * 10) / 10

/** Open Mail ROUNDS times as one person: time to usable, and the mail API requests of each opening. */
async function measure(browser: Browser, baseURL: string, who: string, newest: string) {
  const context = await browser.newContext({ baseURL })
  const page = await context.newPage()
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await expect(row(page, newest)).toBeVisible({ timeout: 60_000 })
  const usable: number[] = []
  const server: number[] = []
  const counts: number[] = []
  let paths: string[] = []
  for (let i = 0; i < ROUNDS; i++) {
    const seen: string[] = []
    const note = (req: { url(): string, method(): string }) => {
      const u = new URL(req.url())
      if (u.pathname.startsWith('/api/v1/mail')) seen.push(`${req.method()} ${u.pathname.replace(/\/accounts\/\d+/, '/accounts/N')}`)
    }
    page.on('request', note)
    await page.reload()
    await expect(row(page, newest)).toBeVisible({ timeout: 30_000 })
    // What follows the first list by itself (folders of other mailboxes, signatures) is counted too.
    await page.waitForTimeout(2500)
    page.off('request', note)
    const t = await page.evaluate(() => {
      const nav = performance.getEntriesByType('navigation')[0] as PerformanceNavigationTiming
      return { usable: performance.getEntriesByName('hearth-usable')[0]?.startTime ?? -1, first: nav.responseStart - nav.requestStart }
    })
    usable.push(t.usable)
    server.push(t.first)
    counts.push(seen.length)
    paths = seen
  }
  await context.close()
  return { usable, server, counts, paths }
}

test('opening Mail without and with a group mailbox', async ({ browser, baseURL }, info) => {
  test.skip(isPhone(info), 'measured at desktop size')
  test.skip(!jmapBase() || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
  test.setTimeout(300_000)
  const admin = await api(baseURL!, 'admin', adminPassword())
  const dom = `${unique(info, 'gsp').toLowerCase()}.test`
  const domain = await admin.call('POST', '/admin/mail/domains', { name: dom }) as { id: string }
  try {
    for (const name of ['ann', 'cy']) await admin.call('POST', `/admin/mail/domains/${domain.id}/mailboxes`, { name, fullName: name, password: SECRET, quotaMb: 0 })
    const group = await admin.call('POST', `/admin/mail/domains/${domain.id}/groups`, { name: 'desk', fullName: 'Front desk', quotaMb: 0 }) as { id: string }
    await admin.call('PUT', `/admin/mail/groups/${group.id}/members`, { members: [`ann@${dom}`] })
    const mark = unique(info, 's')
    const people: { who: string, box: Box, label: string }[] = []
    for (const [name, label] of [['cy', 'in no group'], ['ann', 'member of a group mailbox']]) {
      const box: Box = { login: `${name}@${dom}`, password: SECRET }
      signInAs(box)
      const who = unique(info, 'gs').toLowerCase()
      await makeUser(baseURL!, who)
      const person = await api(baseURL!, who, password)
      await person.call('POST', '/mail/accounts', { address: jmapBase(), username: box.login, secret: SECRET, auth: 'password' })
      await person.dispose()
      for (let n = 0; n < MESSAGES; n++) await deliver(box, message({ from: 'sender@example.org', to: box.login, subject: `Speed ${n} ${mark}`, text: `Message ${n}.` }))
      // A second later (arrival times are to the second), the one at the top of the list.
      await new Promise((r) => setTimeout(r, 1100))
      await deliver(box, message({ from: 'sender@example.org', to: box.login, subject: `Top ${mark}`, text: 'The newest.' }))
      people.push({ who, box, label })
    }
    for (const p of people) {
      const m = await measure(browser, baseURL!, p.who, `Top ${mark}`)
      console.log(`mail-groups-speed (${p.label}): open Mail usable median ${r1(median(m.usable))} ms [${m.usable.map(r1).join(', ')}], ` +
        `server to first byte median ${r1(median(m.server))} ms; mail API requests per opening [${m.counts.join(', ')}]: ${m.paths.join(' | ') || 'none'}`)
      expect(m.usable.every((x) => x > 0)).toBe(true)
    }
  } finally {
    const c = await admin.call('GET', `/admin/mail/domains/${domain.id}/contents`).catch(() => null) as { mailboxes: { id: string }[]; groups: { id: string }[] } | null
    if (c) {
      for (const g of c.groups) await admin.call('DELETE', `/admin/mail/groups/${g.id}`).catch(() => undefined)
      for (const m of c.mailboxes) await admin.call('DELETE', `/admin/mail/mailboxes/${m.id}`).catch(() => undefined)
    }
    await admin.call('DELETE', `/admin/mail/domains/${domain.id}`).catch(() => undefined)
    await admin.dispose()
  }
})
