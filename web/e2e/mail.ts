// Mail test support: the throwaway JMAP server's test mailboxes
// (scripts/mail-server.sh; MAIL_TEST_* in the environment), mail put into
// them directly over JMAP, and a Hearth person with mailboxes connected.
// Only the three test mailboxes are ever written to.
import { expect, request, test, type Page } from '@playwright/test'
import { writeFileSync } from 'node:fs'
import { adminPassword, api, password } from './helpers'

type Api = Awaited<ReturnType<typeof api>>

export const jmapBase = () => process.env.MAIL_TEST_JMAP_URL ?? ''

export type Box = { login: string, password: string }

/**
 * Skips a test that lacks a setting of the throwaway mail server (no
 * server in this run, or another JMAP server without that part). When the
 * server is a Hearth Mail build (scripts/mail-server.sh says so in
 * MAIL_TEST_HEARTH_MAIL) the test fails instead: Hearth Mail is what
 * Hearth is proven against, and such a run must not pass by skipping.
 */
export function needMail(missing: boolean, what: string) {
  if (!missing) return
  const image = process.env.MAIL_TEST_HEARTH_MAIL
  if (image) throw new Error(`${what}, though the mail server is Hearth Mail (${image}): scripts/mail-server.sh gives it`)
  test.skip(true, what)
}

/**
 * Skips a test that needs what only Hearth Mail does (scripts/mail-image;
 * MAIL_TEST_HEARTH_MAIL names its image): asking Hearth over the channel
 * about the passwords Hearth signs in with, its own JMAP extension
 * (urn:hearth-mail:jmap), ending push when groups change. GitHub's runs
 * use upstream Inbuxa, which has none of these (.github/workflows/tests.yml);
 * the proof is the run on the test machines.
 */
export function needHearthMail(why: string) {
  test.skip(!process.env.MAIL_TEST_HEARTH_MAIL, `needs a Hearth Mail build: ${why}`)
}

/** The three test mailboxes; tests skip without the mail server. */
export function boxes(): Box[] {
  const list = (process.env.MAIL_TEST_USERS ?? '').split(/\s+/).filter(Boolean).map((p) => {
    const i = p.indexOf(':')
    return { login: p.slice(0, i), password: p.slice(i + 1) }
  })
  needMail(list.length < 3, 'MAIL_TEST_USERS not set: run with scripts/mail-server.sh')
  return list
}

const auth = (b: Box) => 'Basic ' + Buffer.from(`${b.login}:${b.password}`).toString('base64')

// mailFetch asks the test mail server, waiting out its rate limit. Every
// test shares the three test mailboxes, and Hearth's watcher and indexing
// for every earlier test's people ask about them too, so a whole run can
// meet the server's limit of requests per mailbox (429, with
// Retry-After). That limit is the test bed's, not what the test proves:
// it is waited out here, a few times at most, never ignored.
async function mailFetch(url: string, init: RequestInit): Promise<Response> {
  for (let attempt = 1; ; attempt++) {
    const r = await fetch(url, init)
    if (r.status !== 429 || attempt === 5) return r
    const after = Number(r.headers.get('Retry-After'))
    await new Promise((done) => setTimeout(done, (after > 0 ? Math.min(after, 10) : attempt) * 1000))
  }
}

/** JMAP calls straight to the test server as one mailbox. */
export async function jmap(b: Box, calls: unknown[][]): Promise<Record<string, any>> {
  const using = ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail', 'urn:ietf:params:jmap:submission']
  const r = await mailFetch(jmapBase() + '/jmap/', { method: 'POST', headers: { Authorization: auth(b), 'Content-Type': 'application/json' }, body: JSON.stringify({ using, methodCalls: calls }) })
  expect(r.ok, await r.clone().text()).toBe(true)
  const out: Record<string, any> = {}
  for (const [name, args, id] of (await r.json()).methodResponses) {
    if (name === 'error') throw new Error(`${id}: ${JSON.stringify(args)}`)
    out[id] ??= args
  }
  return out
}

/**
 * Lets a mailbox the test made on the server sign in there with this
 * password, as the three test mailboxes do: Hearth Mail keeps none, the
 * channel's front answers for it (scripts/mailtest/channel.py). Another
 * JMAP server checks the password it was given.
 */
export function signInAs(b: Box) {
  const dir = process.env.MAIL_TEST_DIR
  if (process.env.MAIL_TEST_HEARTH_MAIL && dir) writeFileSync(`${dir}/channel/users/${b.login.toLowerCase()}`, b.password)
}

/** A mailbox's JMAP account id. */
export async function jmapSession(b: Box) {
  const r = await mailFetch(jmapBase() + '/jmap/session', { headers: { Authorization: auth(b) } })
  // A refusal says what the server answered (a limit, a sign-in refused):
  // read as a session it failed on "primaryAccounts of undefined", which
  // names nothing.
  const body = await r.text()
  expect(r.ok, `the mail server's session for ${b.login}: ${r.status} ${body.slice(0, 300)}`).toBe(true)
  return JSON.parse(body).primaryAccounts['urn:ietf:params:jmap:mail'] as string
}

/** A mailbox's folders by role. */
export async function roles(b: Box): Promise<Record<string, string>> {
  const acct = await jmapSession(b)
  const r = await jmap(b, [['Mailbox/get', { accountId: acct }, 'm']])
  return Object.fromEntries(r.m.list.filter((m: any) => m.role).map((m: any) => [m.role, m.id]))
}

/** Put a raw message into a mailbox's Inbox (as if delivered). */
export async function deliver(to: Box, raw: string) {
  const acct = await jmapSession(to)
  const up = await mailFetch(`${jmapBase()}/jmap/upload/${acct}/`, { method: 'POST', headers: { Authorization: auth(to), 'Content-Type': 'message/rfc822' }, body: raw.replace(/\r?\n/g, '\r\n') })
  const blob = (await up.json()).blobId
  const inbox = (await roles(to)).inbox
  const r = await jmap(to, [['Email/import', { accountId: acct, emails: { m: { blobId: blob, mailboxIds: { [inbox]: true }, keywords: {} } } }, 'i']])
  expect(r.i.created?.m, JSON.stringify(r.i)).toBeTruthy()
}

/** A plain message, as raw RFC 5322 text. */
export function message(o: { from: string, fromName?: string, to: string, subject: string, text?: string, html?: string, headers?: Record<string, string> }) {
  const id = `<${Date.now()}.${Math.random().toString(36).slice(2)}@example.org>`
  const head = [`From: ${o.fromName ? `"${o.fromName}" ` : ''}<${o.from}>`, `To: <${o.to}>`, `Subject: ${o.subject}`, `Date: ${new Date().toUTCString()}`,
    `Message-ID: ${id}`, 'MIME-Version: 1.0', ...Object.entries(o.headers ?? {}).map(([k, v]) => `${k}: ${v}`)]
  if (o.html) {
    return [...head, 'Content-Type: multipart/alternative; boundary="b1"', '', '--b1', 'Content-Type: text/plain; charset=utf-8', '', o.text ?? '',
      '--b1', 'Content-Type: text/html; charset=utf-8', '', o.html, '--b1--', ''].join('\n')
  }
  return [...head, 'Content-Type: text/plain; charset=utf-8', '', o.text ?? '', ''].join('\n')
}

/** Connect test mailboxes to a Hearth person through the API (fast path for tests past the first). */
export async function connect(baseURL: string, login: string, pw: string, list: Box[]) {
  following(login)
  const a = await api(baseURL, login, pw)
  const ids: number[] = []
  for (const b of list) {
    const r = await a.call('POST', '/mail/accounts', { address: jmapBase(), username: b.login, secret: b.password, auth: 'password' })
    ids.push(r.account.id)
  }
  await a.dispose()
  return ids
}

/**
 * The people a test connected to the shared test mailboxes, by test.
 * Hearth follows every connected mailbox for good (internal/mailapp
 * watch.go: push, checks, the index), so a person left behind after
 * their test keeps asking about the same three mailboxes. In a real
 * setup a mailbox has one Hearth person; here every test of every
 * project added one more, each change then cost the server a check per
 * person, and by the WebKit lanes test1 sat at the mail server's limit
 * of requests per account (HTTP 429: adds refused, notices late).
 */
const followers = new Map<string, Set<string>>()

/** Notes that the running test connected who to a test mailbox. */
export function following(who: string) {
  let id: string
  try {
    id = test.info().testId
  } catch {
    return // outside a test (a beforeAll): kept for the tests that follow
  }
  followers.set(id, (followers.get(id) ?? new Set<string>()).add(who))
}

/**
 * Deletes the people the test connected (test.afterEach in the specs
 * that use the test mailboxes), which ends Hearth's following of their
 * mailboxes and frees their addresses for the next project's run.
 */
export async function releaseMail(baseURL: string, testId: string) {
  const who = followers.get(testId)
  followers.delete(testId)
  if (!who) return
  const admin = await api(baseURL, 'admin', adminPassword())
  try {
    for (const name of who) {
      const { users } = await admin.call('GET', `/admin/users?q=${encodeURIComponent(name)}`) as { users: { id: number, username: string }[] }
      for (const u of users.filter((x) => x.username === name)) await admin.call('DELETE', `/admin/users/${u.id}`)
    }
  } finally {
    await admin.dispose()
  }
}

/** Wait for the mail screen to be usable. */
export async function openMail(page: Page, path = '/mail') {
  await page.goto(path)
  await expect(page.getByRole('navigation', { name: 'Folders', exact: true, includeHidden: true })).toBeAttached()
}

/** The conversation list's row for a subject. */
export const row = (page: Page, subject: string) => page.getByRole('option').filter({ hasText: subject })

/** Put a small file into a person's Files through the API. */
export async function putFile(baseURL: string, login: string, pw: string, path: string, text: string) {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login, password: pw } })
  const csrf = (await res.json()).csrf as string
  const put = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data: text, headers: { 'X-CSRF-Token': csrf } })
  expect(put.status(), await put.text()).toBeLessThan(300)
  await ctx.dispose()
}

/** The throwaway Dovecot's IMAP and SMTP (scripts/mailtest/dovecot.sh); tests skip without it. */
export function dovecot(): { imap: string, smtp: string } {
  const imap = process.env.MAIL_TEST_DOVECOT_IMAP ?? ''
  const smtp = process.env.MAIL_TEST_DOVECOT_SMTP ?? ''
  test.skip(!imap || !smtp, 'MAIL_TEST_DOVECOT_* not set: run with MAIL_TEST_DOVECOT=1')
  return { imap, smtp }
}

/**
 * Connect Dovecot mailboxes (any address, password "pass") to a Hearth
 * person through the API, as IMAP and SMTP accounts.
 */
export async function connectDovecot(baseURL: string, login: string, pw: string, addresses: string[]) {
  const { imap, smtp } = dovecot()
  const [host, port] = imap.split(':')
  const a = await api(baseURL, login, pw)
  const ids: number[] = []
  for (const email of addresses) {
    const r = await a.call('POST', '/mail/accounts/imap', { password: 'pass', imap: {
      host, port: Number(port), security: 'none', username: email, smtpHost: host, smtpPort: Number(smtp.split(':')[1]), smtpSecurity: 'none',
      name: email.split('@')[0], email } })
    ids.push(r.account.id)
  }
  await a.dispose()
  return ids
}

/**
 * Deliver raw messages through the test Dovecot's SMTP server (in front
 * of its LMTP), all in one session: many messages in a second or two.
 */
export async function smtpDeliver(list: { to: string, from: string, raw: string }[]) {
  const { smtp } = dovecot()
  const [host, port] = smtp.split(':')
  const { createConnection } = await import('node:net')
  const sock = createConnection({ host, port: Number(port) })
  sock.setEncoding('utf8')
  let buf = ''
  const waiters: ((line: string) => void)[] = []
  sock.on('data', (d: string) => {
    buf += d
    // A reply is complete at a line whose code is followed by a space.
    let m
    while ((m = /^(\d{3}) .*\r?\n/m.exec(buf))) {
      const end = m.index + m[0].length
      const reply = buf.slice(0, end)
      buf = buf.slice(end)
      waiters.shift()?.(reply)
    }
  })
  const reply = () => new Promise<string>((resolve) => waiters.push(resolve))
  const cmd = async (line: string, ok: RegExp) => {
    const r = reply()
    sock.write(line + '\r\n')
    const got = await r
    expect(got, `${line} -> ${got}`).toMatch(ok)
  }
  const greeting = reply()
  await new Promise<void>((resolve, reject) => { sock.once('connect', () => resolve()); sock.once('error', reject) })
  expect(await greeting).toMatch(/^220/)
  await cmd('EHLO test.example', /^250/)
  for (const m of list) {
    await cmd(`MAIL FROM:<${m.from}>`, /^250/)
    await cmd(`RCPT TO:<${m.to}>`, /^25/)
    await cmd('DATA', /^354/)
    // Dot-stuffing: a line starting with a dot gets a second one.
    await cmd(m.raw.replace(/\r?\n/g, '\r\n').replace(/^\./gm, '..') + '\r\n.', /^250/)
  }
  await cmd('QUIT', /^221/)
  sock.end()
}

/** JMAP calls through Hearth's proxy for one of the person's mailboxes, by call id. */
export async function jmapVia(a: Api, acct: number, calls: unknown[][]): Promise<Record<string, any>> {
  const r = await a.call('POST', `/mail/accounts/${acct}/jmap`, {
    using: ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail', 'urn:ietf:params:jmap:submission'], methodCalls: calls,
  }) as { methodResponses: [string, any, string][] }
  const out: Record<string, any> = {}
  for (const [name, args, id] of r.methodResponses) {
    if (name === 'error') throw new Error(`${id}: ${JSON.stringify(args)}`)
    out[id] ??= args
  }
  return out
}

/** Mail a message with files from the sender's Files attached, as a mail program would send it. */
export async function mailFiles(baseURL: string, login: string, acct: number, from: string, to: string, subject: string, paths: string[]) {
  const a = await api(baseURL, login, password)
  try {
    const session = await a.call('GET', `/mail/accounts/${acct}/session`) as { primaryAccounts: Record<string, string> }
    const accountId = session.primaryAccounts['urn:ietf:params:jmap:mail']
    const parts = []
    for (const path of paths) {
      const b = await a.call('POST', `/mail/accounts/${acct}/attach-file`, { path }) as { blobId: string, type: string, name: string }
      parts.push({ blobId: b.blobId, type: b.type, name: b.name, disposition: 'attachment' })
    }
    const got = await jmapVia(a, acct, [['Mailbox/get', { accountId }, 'm'], ['Identity/get', { accountId }, 'i']])
    const role = (r: string) => got.m.list.find((m: any) => m.role === r).id as string
    const r = await jmapVia(a, acct, [
      ['Email/set', { accountId, create: { d: {
        mailboxIds: { [role('drafts')]: true }, keywords: { $draft: true, $seen: true },
        from: [{ email: from }], to: [{ email: to }], subject,
        bodyValues: { t: { value: 'The papers.' } }, textBody: [{ partId: 't', type: 'text/plain' }], attachments: parts,
      } } }, 'e'],
      ['EmailSubmission/set', { accountId, create: { s: { identityId: got.i.list[0].id, emailId: '#d' } },
        onSuccessUpdateEmail: { '#s': { [`mailboxIds/${role('drafts')}`]: null, [`mailboxIds/${role('sent')}`]: true, 'keywords/$draft': null } } }, 's'],
    ])
    expect(r.s.created?.s, JSON.stringify(r)).toBeTruthy()
  } finally {
    await a.dispose()
  }
}
