// Mail and Files beyond one attachment (docs/mail-integration.md, section
// 5; internal/mailapp saveall.go, saverules.go, linkshare.go):
// - Save all: a message's attachments into a chosen folder, with "Always
//   save from this sender here"; the sender's next message is saved by
//   the rule as it arrives, and the rule is removed in Mail settings;
// - a file over what mail carries goes as a Hearth link, with the note
//   under the attachments, and arrives as a link;
// - the share prompt: a message linking to a Hearth file goes to someone
//   on Hearth who cannot open it, and Send offers to share it first.
// Mail goes through the throwaway Dovecot (MAIL_TEST_DOVECOT=1), each test
// its own addresses there. At desktop, phone and in WebKit on an iPhone
// and a desktop. Screenshots mailfiles-*.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { connectDovecot, openMail, putFile, row } from './mail'

type Api = Awaited<ReturnType<typeof api>>

/** JMAP calls through Hearth's proxy for one of the person's mailboxes, by call id. */
async function jmapVia(a: Api, acct: number, calls: unknown[][]): Promise<Record<string, any>> {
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
async function mailFiles(baseURL: string, login: string, acct: number, from: string, to: string, subject: string, paths: string[]) {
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

/** Whether a path is in the person's Files. */
async function exists(a: Api, path: string) {
  try {
    await a.call('GET', `/files/stat?path=${encodeURIComponent(path)}`)
    return true
  } catch {
    return false
  }
}

/** New message: the sidebar's button, or on a phone the floating one. */
async function newMessage(page: Page, info: TestInfo) {
  await (isPhone(info) ? page.getByRole('main').getByRole('button', { name: 'New message' }) : page.getByRole('navigation', { name: 'Folders' }).getByRole('button', { name: 'New message' })).click()
  return page.getByRole('dialog', { name: 'New message' })
}

/** The wide-screen fault every phone check starts with: nothing wider than the window. */
async function noSideways(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0)
}

test('Save all into a chosen folder; the sender\'s next files saved by the rule', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const who = unique(info, 'sav')
  const sender = unique(info, 'snd')
  await makeUser(baseURL!, who)
  await makeUser(baseURL!, sender)
  const me = `${who}-b@dovecot.test`
  const them = `${sender}-s@dovecot.test`
  await connectDovecot(baseURL!, who, password, [me])
  const [theirs] = await connectDovecot(baseURL!, sender, password, [them])
  await putFile(baseURL!, sender, password, '/invoice.txt', 'Invoice 42: 240 EUR')
  await putFile(baseURL!, sender, password, '/receipt.txt', 'Receipt for invoice 41')
  await putFile(baseURL!, sender, password, '/statement.txt', 'Statement for March')
  const subject = `Papers ${unique(info, 'p')}`
  await mailFiles(baseURL!, sender, theirs, them, me, subject, ['/invoice.txt', '/receipt.txt'])

  const a = await api(baseURL!, who, password)
  await a.call('POST', '/files/folder', { path: '/Invoices' })
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await expect(row(page, subject)).toBeVisible({ timeout: 60_000 })
  await row(page, subject).click()
  const saveAll = page.getByRole('button', { name: 'Save all to Files' })
  await expect(saveAll).toBeVisible()
  await shot(page, info, 'mailfiles-reader')
  await saveAll.click()
  const pick = page.getByRole('dialog', { name: 'Save all to Files' })
  await pick.getByRole('button', { name: 'Invoices' }).click()
  await pick.getByLabel(`Always save from ${them} here`).check()
  if (isPhone(info)) await noSideways(page)
  await shot(page, info, 'mailfiles-saveall')
  await pick.getByRole('button', { name: 'Save here' }).click()
  await expect(page.getByText('Saved 2 files to /Invoices')).toBeVisible()
  expect(await exists(a, '/Invoices/invoice.txt')).toBe(true)
  expect(await exists(a, '/Invoices/receipt.txt')).toBe(true)

  // Saved again: the same files, not copies beside them.
  await saveAll.click()
  await pick.getByRole('button', { name: 'Invoices' }).click()
  await pick.getByRole('button', { name: 'Save here' }).click()
  await expect(page.getByText('Saved 2 files to /Invoices').last()).toBeVisible()
  expect(await exists(a, '/Invoices/invoice (2).txt')).toBe(false)

  // The rule: the sender's next message is saved as it arrives.
  await mailFiles(baseURL!, sender, theirs, them, me, `More ${subject}`, ['/statement.txt'])
  await expect.poll(() => exists(a, '/Invoices/statement.txt'), { timeout: 90_000 }).toBe(true)

  // Listed in Mail settings, and removed there.
  await page.goto('/mail/settings')
  const section = page.getByRole('region', { name: 'Saving attachments' })
  await expect(section.getByText(them)).toBeVisible()
  await expect(section.getByText('To /Invoices')).toBeVisible()
  if (isPhone(info)) await noSideways(page)
  await shot(page, info, 'mailfiles-rules')
  await section.getByRole('button', { name: `Stop saving from ${them}` }).click()
  await expect(section).toHaveCount(0)
  expect(await a.call('GET', '/mail/save-rules')).toEqual({ rules: [] })
  await a.dispose()
})

test('a file too big for mail goes as a Hearth link, said under the attachments', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const who = unique(info, 'big')
  await makeUser(baseURL!, who)
  const [from, to] = ['a', 'b'].map((x) => `${who}-${x}@dovecot.test`)
  const [, toId] = await connectDovecot(baseURL!, who, password, [from, to])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  const subject = `Big ${unique(info, 'b')}`
  const compose = await newMessage(page, info)
  await compose.getByRole('combobox', { name: 'To' }).fill(to)
  await compose.getByRole('combobox', { name: 'To' }).press('Enter')
  await compose.getByLabel('Subject').fill(subject)
  await compose.getByRole('textbox', { name: 'Message' }).click()
  await page.keyboard.type('The recording.')
  // 11 MB: over the 10 MB this Hearth sends attached (MAIL_LINK_THRESHOLD_MB).
  await compose.locator('.mail-compose-foot input[type="file"]').setInputFiles({ name: 'recording.bin', mimeType: 'application/octet-stream', buffer: Buffer.alloc(11 << 20, 7) })
  const chip = compose.locator('.mail-attach', { hasText: 'recording.bin' })
  await expect(chip.getByRole('button', { name: 'Attach instead' })).toBeVisible({ timeout: 60_000 })
  await expect(compose.getByRole('status').filter({ hasText: /^Sent as a Hearth link: mail carries up to \d+(\.\d)? MB$/ })).toBeVisible()
  if (isPhone(info)) await noSideways(page)
  await shot(page, info, 'mailfiles-linknote')
  await compose.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.locator('.mail-toast').getByText('Sent', { exact: true })).toBeVisible({ timeout: 30_000 })

  // Read back: the link in the text, nothing attached.
  const a = await api(baseURL!, who, password)
  const session = await a.call('GET', `/mail/accounts/${toId}/session`) as { primaryAccounts: Record<string, string> }
  const accountId = session.primaryAccounts['urn:ietf:params:jmap:mail']
  let ids: string[] = []
  await expect.poll(async () => {
    ids = (await jmapVia(a, toId, [['Email/query', { accountId, filter: { subject } }, 'q']])).q.ids
    return ids.length
  }, { timeout: 30_000 }).toBe(1)
  const got = (await jmapVia(a, toId, [['Email/get', { accountId, ids, properties: ['attachments', 'textBody', 'bodyValues'], fetchTextBodyValues: true }, 'g']])).g.list[0]
  expect(got.attachments ?? []).toHaveLength(0)
  expect(got.bodyValues[got.textBody[0].partId].value).toMatch(/recording\.bin \(11 MB\): https?:\/\/\S+\/s\//)
  await a.dispose()
})

test('Send offers to share a linked Hearth file with a recipient who cannot open it', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const who = unique(info, 'lnk')
  const mate = unique(info, 'mat')
  const mateAddress = `${mate}-m@dovecot.test`
  await makeUser(baseURL!, who)
  await makeUser(baseURL!, mate, { displayName: 'Mo Mate', email: mateAddress })
  await connectDovecot(baseURL!, who, password, [`${who}-a@dovecot.test`])
  await putFile(baseURL!, who, password, '/plan.txt', 'The plan for March')
  const a = await api(baseURL!, who, password)
  const id = (await a.call('GET', '/files/stat?path=%2Fplan.txt') as { id: number }).id
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)

  const write = async (subject: string) => {
    const compose = await newMessage(page, info)
    await compose.getByRole('combobox', { name: 'To' }).fill(mateAddress)
    await compose.getByRole('combobox', { name: 'To' }).press('Enter')
    await compose.getByLabel('Subject').fill(subject)
    await compose.getByRole('textbox', { name: 'Message' }).click()
    await page.keyboard.type(`The plan: ${baseURL}/files/id/${id} `)
    await compose.getByRole('button', { name: 'Send', exact: true }).click()
  }
  await write(`Plan ${unique(info, 'x')}`)
  const prompt = page.getByRole('dialog', { name: 'Share before sending?' })
  await expect(prompt.getByText('plan.txt')).toBeVisible()
  await expect(prompt.getByText('Mo Mate can’t open it')).toBeVisible()
  if (isPhone(info)) await noSideways(page)
  await shot(page, info, 'mailfiles-shareprompt')
  await prompt.getByRole('button', { name: 'Share and send' }).click()
  await expect(page.locator('.mail-toast').getByText('Sent', { exact: true })).toBeVisible({ timeout: 30_000 })
  const shares = (await a.call('GET', '/shares?path=%2Fplan.txt') as { shares: { type: string, with?: string, withName?: string }[] }).shares
  expect(shares.filter((s) => s.type === 'user')).toHaveLength(1)

  // Sent again with the same link: Mo can open it now, so nothing is asked.
  await write(`Plan again ${unique(info, 'y')}`)
  await expect(page.locator('.mail-toast').getByText('Sent', { exact: true }).last()).toBeVisible({ timeout: 30_000 })
  await expect(prompt).toHaveCount(0)
  await a.dispose()
})
