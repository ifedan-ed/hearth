// mailto: links, end to end (screens/mail/core/mailto.ts,
// lib/mailtoLinks.ts): a complex link handed over by the browser's
// handler (/mail/compose?uri=%s) to a signed-out tab lands, after the
// sign-in, in a composer with every field; a link clicked in a mail's
// body and one in a Markdown file in Files open Hearth's composer from
// the default mailbox, not the one in view; what is sent arrives with
// its recipients, subject, lines and In-Reply-To. Messages go through
// the throwaway Dovecot (MAIL_TEST_DOVECOT=1), any address of its own.
// Desktop, phone and in WebKit on an iPhone.
import { expect, request, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, nav, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { connectDovecot, message, openMail, row, smtpDeliver } from './mail'

/** A screenshot (helpers' shot), attached to the report too, so a run elsewhere brings it back. */
async function snap(page: Page, info: TestInfo, name: string) {
  await shot(page, info, name)
  await info.attach(name, { path: `screenshots/${info.project.name}/${name}.png`, contentType: 'image/png' })
}

/** The composer's chips of one field (To, Cc, Bcc), by their full address. */
const chips = (compose: Locator, field: string) =>
  compose.locator('.mail-rcpt').filter({ has: compose.page().getByRole('combobox', { name: field, exact: true }) }).locator('.mail-chip-addr')

/** The composer's text, line by line, as the editor shows it. */
const lines = (compose: Locator) => compose.getByRole('textbox', { name: 'Message' }).evaluate((el) => (el as HTMLElement).innerText.split('\n'))

/** A person with Dovecot mailboxes connected in this order. */
async function person(baseURL: string, info: TestInfo, names: string[]) {
  test.setTimeout(180_000)
  const who = unique(info, 'mto')
  await makeUser(baseURL, who, { displayName: 'Mo Mailto' })
  const addresses = names.map((x) => `${who}-${x}@dovecot.test`)
  const ids = await connectDovecot(baseURL, who, password, addresses)
  return { who, addresses, ids }
}

/** Nothing the link brought ran: no dialog, no element from its text. */
function noScript(page: Page) {
  const dialogs: string[] = []
  page.on('dialog', (d) => {
    dialogs.push(d.message())
    void d.dismiss()
  })
  return dialogs
}

/** A message as a receiving mailbox has it: subject, text, the raw message. */
async function readBack(baseURL: string, who: string, acct: number, subject: string) {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: who, password } })).json()).csrf as string
  const session = await (await ctx.get(`/api/v1/mail/accounts/${acct}/session`)).json()
  const accountId = session.primaryAccounts['urn:ietf:params:jmap:mail'] as string
  const jmap = async (calls: unknown[]) => (await (await ctx.post(`/api/v1/mail/accounts/${acct}/jmap`, {
    headers: { 'X-CSRF-Token': csrf }, data: { using: ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail'], methodCalls: calls },
  })).json()).methodResponses
  let ids: string[] = []
  await expect.poll(async () => {
    ids = (await jmap([['Email/query', { accountId, filter: { subject } }, 'q']]))[0][1].ids
    return ids.length
  }, { timeout: 30_000 }).toBe(1)
  const e = (await jmap([['Email/get', { accountId, ids, properties: ['blobId', 'subject', 'textBody', 'bodyValues'], fetchTextBodyValues: true }, 'g']]))[0][1].list[0]
  const raw = await (await ctx.get(`/api/v1/mail/accounts/${acct}/download/${encodeURIComponent(accountId)}/${encodeURIComponent(e.blobId)}`)).text()
  await ctx.dispose()
  return { subject: e.subject as string, text: (e.bodyValues[e.textBody[0].partId].value as string).replace(/\r\n/g, '\n'), raw }
}

test('the browser hands a complex link to a signed-out tab: sign in, then the whole message', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const dialogs = noScript(page)
  const { who, addresses: [a] } = await person(baseURL!, info, ['a', 'b'])
  // Two in the path (the second with a quoted name, percent-encoded),
  // headers in any case, a repeated To, Cc and Bcc, a subject in four
  // scripts with emoji, "+" and an encoded "&", markup that must stay
  // text, CRLF and LF line breaks, a URL with its own query, an
  // unknown header and a long body.
  const long = Array.from({ length: 300 }, (_, i) => `Row ${i + 1}: café 👋 1+1=2 & more`).join('\r\n')
  const link = 'mailto:ann@example.org,%22Doe%2C%20Jane%22%20%3Cjane@example.org%3E'
    + '?TO=bob@example.org&to=ANN@example.org&Cc=cy@example.org&BCC=dee@example.org'
    + '&Subject=' + encodeURIComponent('Café — Привет مرحبا 👋 C++ & <b>bold</b>')
    + '&X-Unknown=whatever&from=boss@example.org'
    + '&body=' + encodeURIComponent('Dear all,\r\n\r\nSee https://shop.example/p?id=42&ref=mail#top\nOne+one\n<img src=x onerror=alert(1)>\r\n') + encodeURIComponent(long)
  await page.goto('/mail/compose?uri=' + encodeURIComponent(link))
  await expect(page.getByLabel('Username or email')).toBeVisible()
  await snap(page, info, 'mailto-signin')
  await page.getByLabel('Username or email').fill(who)
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()

  const compose = page.getByRole('dialog', { name: 'New message' })
  await expect(compose).toBeVisible({ timeout: 30_000 })
  await expect(page).toHaveURL(/\/mail$/)
  await expect(chips(compose, 'To')).toHaveCount(3)
  await expect(compose.getByTitle('ann@example.org', { exact: true })).toBeVisible()
  await expect(compose.getByTitle('Doe, Jane <jane@example.org>', { exact: true })).toBeVisible()
  await expect(compose.getByTitle('bob@example.org', { exact: true })).toBeVisible()
  await expect(chips(compose, 'Cc')).toHaveText(['cy@example.org'])
  await expect(chips(compose, 'Bcc')).toHaveText(['dee@example.org'])
  await expect(compose.getByLabel('Subject')).toHaveValue('Café — Привет مرحبا 👋 C++ & <b>bold</b>')
  // From the default mailbox (the first): the link's from= is not obeyed.
  await expect(compose.getByLabel('From', { exact: true }).locator('option:checked')).toContainText(a)
  const text = await lines(compose)
  expect(text.slice(0, 6)).toEqual(['Dear all,', '', 'See https://shop.example/p?id=42&ref=mail#top', 'One+one', '<img src=x onerror=alert(1)>', 'Row 1: café 👋 1+1=2 & more'])
  expect(text).toContain('Row 300: café 👋 1+1=2 & more')
  await expect(compose.locator('img[src="x"]')).toHaveCount(0)
  await snap(page, info, 'mailto-handler-composer')
  await compose.getByRole('button', { name: 'Discard' }).click()
  await expect(compose).toBeHidden()
  expect(dialogs).toEqual([])
  expect(policy).toEqual([])
})

test('links clicked in a mail and in Files open the composer from the default mailbox; what is sent arrives whole', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const dialogs = noScript(page)
  const { who, addresses: [a, b], ids: [, bId] } = await person(baseURL!, info, ['a', 'b'])
  const [c, d, e] = ['c', 'd', 'e'].map((x) => `${who}-${x}@dovecot.test`)
  const mark = unique(info, 'L')
  const subject = `Résumé ✅ ${mark} 1+1`
  const link = `mailto:${b},${encodeURIComponent(`"Cé Person" <${c}>`)}?cc=${d}&BCC=${e}&in-reply-to=${encodeURIComponent('<orig-' + mark + '@example.org>')}`
    + `&subject=${encodeURIComponent(subject)}&body=${encodeURIComponent('Line one & two\r\nLine 2 = ü\nLine 3 🎉')}`
  // The link in an HTML mail, delivered to the second mailbox.
  await smtpDeliver([{ to: b, from: 'sender@example.org', raw: message({ from: 'sender@example.org', fromName: 'Sender', to: b, subject: `Links ${mark}`,
    text: 'Write to us.', html: `<p>Please <a href="${link.replace(/&/g, '&amp;')}">write to us</a>.</p>` }) }])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)

  // The second mailbox in view, its message open, the link clicked.
  if (isPhone(info)) await nav(page, 'Folders')
  await page.getByRole('region', { name: 'Mailboxes' }).getByRole('button', { name: b }).click()
  if (isPhone(info)) await page.keyboard.press('Escape')
  await row(page, `Links ${mark}`).click({ timeout: 30_000 })
  const reader = page.getByRole('region', { name: 'Conversation' })
  const body = reader.frameLocator('iframe[title="Message"]')
  await expect(body.getByRole('link', { name: 'write to us' })).toBeVisible()
  const pages = page.context().pages().length
  await body.getByRole('link', { name: 'write to us' }).click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  await expect(compose).toBeVisible()
  expect(page.context().pages().length).toBe(pages)
  await expect(chips(compose, 'To')).toHaveCount(2)
  await expect(compose.getByTitle(`Cé Person <${c}>`, { exact: true })).toBeVisible()
  await expect(chips(compose, 'Cc')).toHaveText([d])
  await expect(chips(compose, 'Bcc')).toHaveText([e])
  await expect(compose.getByLabel('Subject')).toHaveValue(subject)
  await expect(compose.getByLabel('From', { exact: true }).locator('option:checked')).toContainText(a)
  expect((await lines(compose)).slice(0, 3)).toEqual(['Line one & two', 'Line 2 = ü', 'Line 3 🎉'])
  await snap(page, info, 'mailto-from-mail')
  await compose.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.locator('.mail-toast').getByText('Sent', { exact: true })).toBeVisible({ timeout: 20_000 })

  // As the second mailbox received it.
  const got = await readBack(baseURL!, who, bId, subject)
  expect(got.subject).toBe(subject)
  expect(got.text.split('\n').slice(0, 3)).toEqual(['Line one & two', 'Line 2 = ü', 'Line 3 🎉'])
  expect(got.raw).toMatch(new RegExp(`^In-Reply-To: <orig-${mark}@example.org>`, 'mi'))
  expect(got.raw).toMatch(new RegExp(`^Cc: <?${d.replace(/[.+]/g, '\\$&')}>?\\r?$`, 'mi'))
  expect(got.raw).not.toMatch(new RegExp(e.replace(/[.+]/g, '\\$&')))

  // A Markdown file in Files: the shell's listener takes the link.
  const api = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
  const csrf = (await (await api.post('/api/v1/auth/signin', { data: { login: who, password } })).json()).csrf as string
  const md = `# Contact\n\n[Mail the team](mailto:${c}?subject=${encodeURIComponent('Hello from Files ✉')}&body=${encodeURIComponent('A\nB')})\n`
  expect((await api.put(`/api/v1/files/content?path=${encodeURIComponent('/contact.md')}`, { data: md, headers: { 'X-CSRF-Token': csrf } })).status()).toBe(200)
  await api.dispose()
  await page.goto('/files/all/')
  await page.getByRole('button', { name: 'contact.md', exact: true }).click()
  const viewer = page.getByRole('dialog', { name: 'contact.md' })
  await viewer.getByRole('link', { name: 'Mail the team' }).click()
  const fromFiles = page.getByRole('dialog', { name: 'New message' })
  await expect(fromFiles).toBeVisible()
  await expect(page).toHaveURL(/\/mail$/)
  await expect(chips(fromFiles, 'To')).toHaveText([c])
  await expect(fromFiles.getByLabel('Subject')).toHaveValue('Hello from Files ✉')
  expect((await lines(fromFiles)).slice(0, 2)).toEqual(['A', 'B'])
  await snap(page, info, 'mailto-from-files')
  // Back returns to Files.
  await fromFiles.getByRole('button', { name: 'Discard' }).click()
  await page.goBack()
  await expect(page).toHaveURL(/\/files\//)
  expect(dialogs).toEqual([])
  expect(policy).toEqual([])
})

test('a link opened before there is a mailbox waits for the first one', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const who = unique(info, 'mtw')
  await makeUser(baseURL!, who, { displayName: 'Wren Waiting' })
  await signIn(page, who, password)
  await signedIn(page)
  const link = 'mailto:ann@example.org?subject=' + encodeURIComponent('Waiting ✉ 1+1') + '&body=' + encodeURIComponent('one\r\ntwo')
  await page.goto('/mail/compose?uri=' + encodeURIComponent(link))
  await expect(page.getByRole('heading', { name: 'Add a mailbox' })).toBeVisible()
  await expect(page).toHaveURL(/\/mail\/compose\?uri=/)
  await snap(page, info, 'mailto-waiting')
  // A mailbox added (another tab, or this one's form): the message opens.
  await connectDovecot(baseURL!, who, password, [`${who}-a@dovecot.test`])
  const compose = page.getByRole('dialog', { name: 'New message' })
  await expect(compose).toBeVisible({ timeout: 20_000 })
  await expect(chips(compose, 'To')).toHaveText(['ann@example.org'])
  await expect(compose.getByLabel('Subject')).toHaveValue('Waiting ✉ 1+1')
  expect((await lines(compose)).slice(0, 2)).toEqual(['one', 'two'])
  await expect(page).toHaveURL(/\/mail$/)
})

test('Mail settings offer Hearth for email links once, with the compose address', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the browser handler is a computer browser\'s')
  const { who } = await person(baseURL!, info, ['a'])
  // The browser's own question cannot be answered from a test: what was
  // asked for is recorded instead.
  await page.addInitScript(() => {
    const w = window as unknown as { asked: string[] }
    w.asked = []
    navigator.registerProtocolHandler = (scheme: string, url: string) => { w.asked.push(`${scheme} ${url}`) }
  })
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page, '/mail/settings')
  const links = page.getByRole('region', { name: 'Email links' })
  await links.getByRole('button', { name: 'Use Hearth' }).click()
  expect(await page.evaluate(() => (window as unknown as { asked: string[] }).asked)).toEqual([`mailto ${new URL(baseURL!).origin}/mail/compose?uri=%s`])
  await expect(links.getByText('Asked')).toBeVisible()
  await expect(links.getByRole('button', { name: 'Use Hearth' })).toHaveCount(0)
  await snap(page, info, 'mailto-settings')
  await page.reload()
  await expect(page.getByRole('region', { name: 'Email links' }).getByText('Asked')).toBeVisible()
})
