// What must not be lost or left behind in Mail: a reply that came while
// the rest of its conversation was in Trash, the file of a draft opened
// again, the address still being typed when Send is pressed, text that
// follows an attachment.
import { expect, test } from '@playwright/test'
import { isPhone, makeUser, nav, openApp, password, signIn, signedIn, unique } from './helpers'
import { boxes, connect, deliver, jmap, jmapSession, message, openMail, putFile, releaseMail, roles, row, type Box } from './mail'

test.afterEach(async ({ baseURL }, info) => { await releaseMail(baseURL!, info.testId) })

const found = async (b: Box, subject: string, props = ['id', 'mailboxIds', 'attachments', 'to']) => {
  const accountId = await jmapSession(b)
  const r = await jmap(b, [['Email/query', { accountId, filter: { subject } }, 'q'],
    ['Email/get', { accountId, '#ids': { resultOf: 'q', name: 'Email/query', path: '/ids' }, properties: props }, 'g']])
  return r.g.list as { id: string, mailboxIds: Record<string, boolean>, attachments: { name: string }[], to: { email: string }[] }[]
}

test('deleting for good from Trash leaves the reply in the Inbox', async ({ page, baseURL }, info) => {
  const [one, two] = boxes()
  const who = unique(info, 'keep')
  const subject = `Clinic ${unique(info, 's')}`
  await makeUser(baseURL!, who, { displayName: 'Kay Keeps' })
  await connect(baseURL!, who, password, [one])
  const first = message({ from: two.login, to: one.login, subject, text: 'First.' })
  const id = /Message-ID: (.*)/.exec(first)![1]
  await deliver(one, first)
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await row(page, subject).click()
  await page.getByRole('region', { name: 'Conversation' }).getByRole('button', { name: 'Delete' }).click()
  await expect(row(page, subject)).toHaveCount(0)
  await deliver(one, message({ from: two.login, to: one.login, subject: `Re: ${subject}`, text: 'One more thing.', headers: { 'In-Reply-To': id, References: id } }))
  await expect(row(page, subject)).toBeVisible({ timeout: 20_000 })
  if (isPhone(info)) await nav(page, 'Folders')
  await page.getByRole('button', { name: 'Trash' }).click()
  await row(page, subject).click()
  const gone = page.getByRole('region', { name: 'Conversation' }).getByRole('button', { name: 'Delete' })
  const asked = page.getByRole('dialog').filter({ hasText: 'Delete this conversation for good?' })
  // Asked first: Cancel keeps it.
  await gone.click()
  await asked.getByRole('button', { name: 'Cancel' }).click()
  expect(await found(one, subject)).toHaveLength(2)
  await gone.click()
  await asked.getByRole('button', { name: 'Delete' }).click()
  await expect(row(page, subject)).toHaveCount(0)
  const { inbox } = await roles(one)
  await expect.poll(async () => (await found(one, subject)).map((e) => !!e.mailboxIds[inbox]), { timeout: 10_000 }).toEqual([true])
})

test('a draft with a file, opened again: saved, sent, and the file with it', async ({ page, baseURL }, info) => {
  const [one, two] = boxes()
  const who = unique(info, 'keep')
  const subject = `Filed ${unique(info, 's')}`
  await makeUser(baseURL!, who, { displayName: 'Kay Keeps' })
  await connect(baseURL!, who, password, [one])
  await putFile(baseURL!, who, password, '/q3.txt', 'Quarter three.')
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await page.getByRole('button', { name: 'New message' }).click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  await compose.getByRole('combobox', { name: 'To' }).fill(two.login)
  await compose.getByRole('combobox', { name: 'To' }).press('Enter')
  await compose.getByLabel('Subject').fill(subject)
  await compose.getByRole('button', { name: 'Attach from Files' }).click()
  const picker = page.getByRole('dialog', { name: 'Attach from Files' })
  await picker.getByRole('option', { name: /q3\.txt/ }).click()
  await picker.getByRole('button', { name: 'Attach' }).click()
  await expect(compose.locator('.mail-attach.ready')).toHaveCount(1)
  await compose.getByRole('button', { name: 'Close' }).click()
  await expect(compose).toHaveCount(0)
  if (isPhone(info)) await nav(page, 'Folders')
  await page.getByRole('button', { name: 'Drafts' }).click()
  await row(page, subject).click()
  await expect(compose.locator('.mail-attach.ready')).toHaveCount(1)
  await compose.getByRole('textbox', { name: 'Message' }).pressSequentially('Here it is.')
  await expect(compose.getByText('Draft saved')).toBeVisible({ timeout: 15_000 })
  // The server lets go of the replaced draft a moment later.
  await page.waitForTimeout(3000)
  await compose.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.locator('.mail-toast').getByText('Sent', { exact: true })).toBeVisible({ timeout: 20_000 })
  await expect.poll(async () => (await found(two, subject)).flatMap((e) => e.attachments.map((a) => a.name)), { timeout: 15_000 }).toEqual(['q3.txt'])
})

test('Send takes the address still being typed, and stops at one that is none', async ({ page, baseURL }, info) => {
  const [one, two, three] = boxes()
  const who = unique(info, 'keep')
  const subject = `Typed ${unique(info, 's')}`
  await makeUser(baseURL!, who, { displayName: 'Kay Keeps' })
  await connect(baseURL!, who, password, [one])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await page.getByRole('button', { name: 'New message' }).click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  const to = compose.getByRole('combobox', { name: 'To' })
  await compose.getByLabel('Subject').fill(subject)
  await to.fill(two.login)
  await to.press('Enter')
  await to.fill('not an address')
  await compose.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.locator('.mail-toast').getByText('not an address')).toBeVisible()
  await expect(compose).toBeVisible()
  await to.fill(three.login)
  await compose.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.locator('.mail-toast').getByText('Sent', { exact: true })).toBeVisible({ timeout: 20_000 })
  await expect.poll(async () => (await found(three, subject)).length, { timeout: 15_000 }).toBe(1)
})

test('text after an attachment is shown', async ({ page, baseURL }, info) => {
  const [one, two] = boxes()
  const who = unique(info, 'keep')
  const subject = `Around ${unique(info, 's')}`
  await makeUser(baseURL!, who, { displayName: 'Kay Keeps' })
  await connect(baseURL!, who, password, [one])
  // As Apple Mail writes a file placed between two paragraphs.
  await deliver(one, [`From: <${two.login}>`, `To: <${one.login}>`, `Subject: ${subject}`, `Date: ${new Date().toUTCString()}`, 'MIME-Version: 1.0',
    'Content-Type: multipart/mixed; boundary="m"', '', '--m', 'Content-Type: text/html; charset=utf-8', '', '<p>Before the plan.</p>',
    '--m', 'Content-Type: application/pdf; name="plan.pdf"', 'Content-Disposition: inline; filename="plan.pdf"', 'Content-Transfer-Encoding: base64', '', 'JVBERi0xLjc=',
    '--m', 'Content-Type: text/html; charset=utf-8', '', '<p>After the plan: come at nine.</p>', '--m--', ''].join('\n'))
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await row(page, subject).click()
  const body = page.frameLocator('iframe[title="Message"]')
  await expect(body.getByText('Before the plan.')).toBeVisible()
  await expect(body.getByText('After the plan: come at nine.')).toBeVisible()
})

test('Mail left for another app and opened again shows what came, and what comes', async ({ page, baseURL }, info) => {
  const [one, two] = boxes()
  const who = unique(info, 'keep')
  const away = `Away ${unique(info, 's')}`
  const back = `Back ${unique(info, 's')}`
  await makeUser(baseURL!, who, { displayName: 'Kay Keeps' })
  await connect(baseURL!, who, password, [one])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await openApp(page, 'Files')
  await expect(page).toHaveURL(/\/files/)
  await deliver(one, message({ from: two.login, to: one.login, subject: away, text: 'Meanwhile.' }))
  await openApp(page, 'Mail')
  await expect(row(page, away)).toBeVisible({ timeout: 20_000 })
  await deliver(one, message({ from: two.login, to: one.login, subject: back, text: 'And now.' }))
  await expect(row(page, back)).toBeVisible({ timeout: 20_000 })
})

test('a message with a file on its way, or one that cannot be saved, stays when another is begun', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'on a phone the composer is the whole screen')
  const [one] = boxes()
  const who = unique(info, 'keep')
  const subject = `Held ${unique(info, 's')}`
  await makeUser(baseURL!, who, { displayName: 'Kay Keeps' })
  await connect(baseURL!, who, password, [one])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  let arrive = () => {}
  const held = new Promise<void>((ok) => { arrive = ok })
  await page.route(/\/upload\//, async (r) => { await held; await r.continue() })
  const begin = page.locator('.mail-compose-btn')
  await begin.click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  await compose.getByLabel('Subject').fill(subject)
  await compose.locator('.mail-compose-foot input[type="file"]').setInputFiles({ name: 'rota.txt', mimeType: 'text/plain', buffer: Buffer.from('Monday: Ann.') })
  await compose.getByRole('textbox', { name: 'Message' }).pressSequentially('Please look at the rota.')
  await begin.click()
  await expect(page.locator('.mail-toast').getByText('still has a file on its way')).toBeVisible()
  await expect(compose.getByLabel('Subject')).toHaveValue(subject)
  arrive()
  await expect(compose.locator('.mail-attach.ready')).toHaveCount(1)
  await page.route(/\/jmap/, (r) => r.abort())
  await compose.getByRole('textbox', { name: 'Message' }).pressSequentially(' Today.')
  await begin.click()
  await expect(page.locator('.mail-toast').getByText('could not be saved').first()).toBeVisible()
  await expect(compose.getByRole('textbox', { name: 'Message' })).toContainText('the rota. Today.')
  await page.unroute(/\/jmap/)
  await begin.click()
  await expect(compose.getByLabel('Subject')).toHaveValue('')
  await expect.poll(async () => (await found(one, subject)).map((e) => e.attachments.map((a) => a.name)), { timeout: 10_000 }).toEqual([['rota.txt']])
})

test('a draft of another mail program, opened and closed unchanged, stays as it was', async ({ page, baseURL }, info) => {
  const [one] = boxes()
  const who = unique(info, 'keep')
  const subject = `Theirs ${unique(info, 's')}`
  await makeUser(baseURL!, who, { displayName: 'Kay Keeps' })
  await connect(baseURL!, who, password, [one])
  const accountId = await jmapSession(one)
  const { drafts } = await roles(one)
  const made = await jmap(one, [['Email/set', { accountId, create: { d: { mailboxIds: { [drafts]: true }, keywords: { $draft: true }, from: [{ email: one.login }], subject,
    textBody: [{ partId: 't', type: 'text/plain' }], bodyValues: { t: { value: 'Dear Bob,\nsee <ann@example.org>.' } } } } }, 's']])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  if (isPhone(info)) await nav(page, 'Folders')
  await page.getByRole('button', { name: 'Drafts' }).click()
  await row(page, subject).click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  await expect(compose.getByRole('textbox', { name: 'Message' })).toContainText('see <ann@example.org>.')
  // Longer than an autosave waits.
  await page.waitForTimeout(4000)
  await compose.getByRole('button', { name: 'Close' }).click()
  await expect(compose).toHaveCount(0)
  expect((await found(one, subject)).map((e) => e.id)).toEqual([made.s.created.d.id])
})

test('a message typed without a pause is in Drafts, and closing the page asks while it is not', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'one composer for both')
  const [one] = boxes()
  const who = unique(info, 'keep')
  const subject = `Steady ${unique(info, 's')}`
  await makeUser(baseURL!, who, { displayName: 'Kay Keeps' })
  await connect(baseURL!, who, password, [one])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await page.getByRole('button', { name: 'New message' }).click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  await compose.getByLabel('Subject').fill(subject)
  const text = compose.getByRole('textbox', { name: 'Message' })
  // Longer than the longest wait for a save, never pausing for one.
  await text.pressSequentially('word '.repeat(26), { delay: 110 })
  expect(await found(one, subject)).toHaveLength(1)
  await text.pressSequentially('more')
  const asked = page.waitForEvent('dialog')
  void page.close({ runBeforeUnload: true })
  const d = await asked
  expect(d.type()).toBe('beforeunload')
  await d.dismiss()
  await expect(text).toContainText('more')
})
