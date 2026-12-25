// What must not be lost or left behind in Mail: a reply that came while
// the rest of its conversation was in Trash, the file of a draft opened
// again, the address still being typed when Send is pressed, text that
// follows an attachment.
import { expect, test } from '@playwright/test'
import { isPhone, makeUser, nav, password, signIn, signedIn, unique } from './helpers'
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
  await page.getByRole('region', { name: 'Conversation' }).getByRole('button', { name: 'Delete' }).click()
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
