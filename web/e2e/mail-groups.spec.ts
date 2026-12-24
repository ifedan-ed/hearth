// Group mailboxes in Mail (internal/mailapp groups.go; web core/
// groupboxes.ts) against the throwaway Hearth Mail (scripts/mail-server.sh
// with its admin's API key): a group mailbox made in Administration with
// one member, who finds it beside their own mailbox with nothing to sign
// in to: its list and counts, a message read, starred and moved, search
// inside it, a reply from the group's address with an attachment (the
// member named as Sender), new mail arriving while it is open; then
// membership followed live: removed, the mailbox leaves with one notice
// and no error page, also after a reload; added, it is there without a
// reload; removed on the mail server behind Hearth's back, it leaves at
// the member's next press. Desktop and phone. Screenshots mailgroup-*.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, nav, password, shot, signIn, signedIn, unique } from './helpers'
import { jmap, jmapBase, needHearthMail, openMail, row, signInAs, type Box } from './mail'

const needs = () => test.skip(!jmapBase() || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
const SECRET = 'a-long-password-3'
const MAIL = 'urn:ietf:params:jmap:mail'

type Admin = Awaited<ReturnType<typeof api>>

/** Removes the test's domain and what is on it through Administration's own API. */
async function wipe(admin: Admin, domainId: string) {
  const c = await admin.call('GET', `/admin/mail/domains/${domainId}/contents`).catch(() => null) as { mailboxes: { id: string }[]; groups: { id: string }[] } | null
  if (c) {
    for (const g of c.groups) await admin.call('DELETE', `/admin/mail/groups/${g.id}`).catch(() => undefined)
    for (const m of c.mailboxes) await admin.call('DELETE', `/admin/mail/mailboxes/${m.id}`).catch(() => undefined)
  }
  await admin.call('DELETE', `/admin/mail/domains/${domainId}`).catch(() => undefined)
}

/**
 * A domain of the test's own with Ann's and Cy's mailboxes and the group
 * mailbox "desk" with Ann in it, and a Hearth person whose mailbox is
 * Ann's. `members` sets the group's members through Administration.
 */
async function bed(baseURL: string, info: TestInfo) {
  const admin = await api(baseURL, 'admin', adminPassword())
  const dom = `${unique(info, 'grp').toLowerCase()}.test`
  const domain = await admin.call('POST', '/admin/mail/domains', { name: dom }) as { id: string }
  const made: Record<string, string> = {}
  for (const name of ['ann', 'cy']) {
    made[name] = (await admin.call('POST', `/admin/mail/domains/${domain.id}/mailboxes`, { name, fullName: `${name[0].toUpperCase()}${name.slice(1)} Example`, password: SECRET, quotaMb: 0 }) as { id: string }).id
  }
  const group = await admin.call('POST', `/admin/mail/domains/${domain.id}/groups`, { name: 'desk', fullName: 'Front desk', quotaMb: 0 }) as { id: string }
  const ann: Box = { login: `ann@${dom}`, password: SECRET }
  const cy: Box = { login: `cy@${dom}`, password: SECRET }
  for (const b of [ann, cy]) signInAs(b)
  const desk = `desk@${dom}`
  const members = (...addresses: string[]) => admin.call('PUT', `/admin/mail/groups/${group.id}/members`, { members: addresses })
  await members(ann.login)
  const who = unique(info, 'gm').toLowerCase()
  await makeUser(baseURL, who, { displayName: 'Ann Example' })
  const person = await api(baseURL, who, password)
  await person.call('POST', '/mail/accounts', { address: jmapBase(), username: ann.login, secret: SECRET, auth: 'password' })
  await person.dispose()
  return { admin, domainId: domain.id, ann, cy, desk, who, members, annId: made.ann, groupId: group.id }
}

/** The JMAP account ids of a mailbox's session: its own, and the one named. */
async function accounts(b: Box, named: string) {
  const r = await fetch(jmapBase() + '/jmap/session', { headers: { Authorization: 'Basic ' + Buffer.from(`${b.login}:${b.password}`).toString('base64') } })
  const s = await r.json() as { primaryAccounts: Record<string, string>, accounts: Record<string, { name: string }> }
  return { own: s.primaryAccounts[MAIL], named: Object.entries(s.accounts).find(([, a]) => a.name === named)?.[0] ?? '' }
}

/** Send a plain message from a mailbox, as its owner would. */
async function send(from: Box, to: string, subject: string) {
  const { own } = await accounts(from, '')
  const r = await jmap(from, [['Mailbox/get', { accountId: own }, 'm'], ['Identity/get', { accountId: own }, 'i']])
  const role = (name: string) => r.m.list.find((m: { role: string }) => m.role === name).id as string
  const identity = r.i.list.find((i: { email: string }) => i.email === from.login) ?? r.i.list[0]
  const sent = await jmap(from, [
    ['Email/set', { accountId: own, create: { d: {
      mailboxIds: { [role('drafts')]: true }, keywords: { $draft: true, $seen: true }, from: [{ email: from.login }], to: [{ email: to }], subject,
      bodyValues: { t: { value: `${subject}, in full.` } }, textBody: [{ partId: 't', type: 'text/plain' }] } } }, 'e'],
    ['EmailSubmission/set', { accountId: own, create: { s: { identityId: identity.id, emailId: '#d' } },
      onSuccessUpdateEmail: { '#s': { [`mailboxIds/${role('drafts')}`]: null, [`mailboxIds/${role('sent')}`]: true, 'keywords/$draft': null } } }, 's'],
  ])
  expect(sent.s.created?.s, JSON.stringify(sent)).toBeTruthy()
}

/** The messages with a subject in one of a mailbox's accounts, as the mail server has them. */
async function found(b: Box, accountId: string, subject: string) {
  const r = await jmap(b, [
    // Asked by the subject's own words ("Re:" is no word to search by), then matched whole.
    ['Email/query', { accountId, filter: { subject: subject.replace(/^Re: /, '') } }, 'q'],
    ['Email/get', { accountId, '#ids': { resultOf: 'q', name: 'Email/query', path: '/ids' }, properties: ['from', 'sender', 'keywords', 'mailboxIds', 'attachments', 'subject'] }, 'g'],
  ])
  type Found = { subject: string, from: { email: string, name: string }[], sender: { email: string }[] | null, keywords: Record<string, boolean>, mailboxIds: Record<string, boolean>, attachments: { name: string }[] }
  return (r.g.list as Found[]).filter((m) => m.subject === subject)
}

/** The sidebar's Mailboxes list (opening the drawer on a phone). */
async function mailboxes(page: Page, info: TestInfo) {
  if (isPhone(info)) await nav(page, 'Folders')
  return page.getByRole('region', { name: 'Mailboxes' })
}

/** A folder in the sidebar's Folders, with or without its count. */
async function folder(page: Page, info: TestInfo, name: string) {
  if (isPhone(info)) await nav(page, 'Folders')
  return page.getByRole('region', { name: 'Folders' }).getByRole('button', { name: new RegExp(`^${name}( \\d+)?$`) })
}

/** Back to the list on a phone (the reader covers it there). */
async function toList(page: Page, info: TestInfo) {
  if (isPhone(info)) await page.getByRole('region', { name: 'Conversation' }).getByRole('button', { name: 'Back' }).click()
}

/** No sideways scroll. */
async function fits(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0)
}

test('a member uses a group mailbox beside their own', async ({ page, baseURL }, info) => {
  needs()
  test.setTimeout(240_000)
  const b = await bed(baseURL!, info)
  try {
    const mark = unique(info, 'k')
    await send(b.cy, b.desk, `Desk one ${mark}`)
    await send(b.cy, b.ann.login, `Own one ${mark}`)
    const ids = await accounts(b.ann, b.desk)
    expect(ids.named, 'the mail server lists the group mailbox for its member').not.toBe('')
    await expect.poll(async () => (await found(b.ann, ids.named, `Desk one ${mark}`)).length, { timeout: 30_000 }).toBe(1)

    await signIn(page, b.who, password)
    await signedIn(page)
    await openMail(page)
    // Mail opens on the person's own mailbox, as before.
    await expect(row(page, `Own one ${mark}`)).toBeVisible({ timeout: 30_000 })
    await expect(row(page, `Desk one ${mark}`)).toHaveCount(0)

    // The group mailbox is in the list, after the member's own, with its unread mail.
    let boxes = await mailboxes(page, info)
    const mine = boxes.getByRole('button', { name: new RegExp(`^${b.ann.login.replace(/\./g, '\\.')}`) })
    const group = boxes.getByRole('button', { name: new RegExp(`^${b.desk.replace(/\./g, '\\.')}`) })
    await expect(mine).toBeVisible()
    await expect(group).toBeVisible()
    await expect(group).toContainText('1', { timeout: 20_000 })
    // One person, one mailbox of their own: no All mailboxes for a group mailbox's sake.
    await expect(boxes.getByRole('button', { name: 'All mailboxes' })).toHaveCount(0)
    await fits(page)
    await shot(page, info, 'mailgroup-list')

    if (isPhone(info)) {
      // The phone's switcher lists it too, as what it is.
      await page.keyboard.press('Escape')
      await page.getByRole('button', { name: 'Mailboxes', exact: true }).click()
      const sheet = page.getByRole('dialog', { name: 'Mailboxes' })
      await expect(sheet.getByRole('button', { name: new RegExp(b.desk.replace(/\./g, '\\.')) })).toContainText('Group mailbox')
      await shot(page, info, 'mailgroup-sheet')
      await sheet.getByRole('button', { name: new RegExp(b.desk.replace(/\./g, '\\.')) }).click()
    } else {
      await group.click()
    }

    // Its Inbox: the group's mail, not the member's own.
    await expect(row(page, `Desk one ${mark}`)).toBeVisible({ timeout: 20_000 })
    await expect(row(page, `Own one ${mark}`)).toHaveCount(0)
    await expect(await folder(page, info, 'Inbox')).toBeVisible()
    if (isPhone(info)) await page.keyboard.press('Escape')

    // Read and starred: on the mail server, in the group mailbox.
    await row(page, `Desk one ${mark}`).click()
    const reader = page.getByRole('region', { name: 'Conversation' })
    await expect(reader.getByRole('heading', { name: `Desk one ${mark}` })).toBeVisible({ timeout: 20_000 })
    await expect(reader.locator('.mail-reader-acct')).toHaveText(b.desk)
    await fits(page)
    await shot(page, info, 'mailgroup-message')
    await reader.getByRole('button', { name: 'Star', exact: true }).first().click()
    await expect.poll(async () => (await found(b.ann, ids.named, `Desk one ${mark}`))[0]?.keywords, { timeout: 15_000 }).toMatchObject({ $seen: true, $flagged: true })
    // Nothing timed is offered in a group mailbox.
    await expect(reader.getByRole('button', { name: 'Snooze' })).toHaveCount(0)

    // Search inside the open group mailbox: its mail only.
    await toList(page, info)
    const search = page.getByRole('searchbox', { name: 'Search mail' })
    await search.fill(mark)
    await search.press('Enter')
    await expect(row(page, `Desk one ${mark}`)).toBeVisible({ timeout: 20_000 })
    await expect(row(page, `Own one ${mark}`)).toHaveCount(0)
    await search.fill('')
    await search.press('Enter')
    await expect(page.getByRole('heading', { name: /^Inbox/ })).toBeVisible()

    // A reply leaves from the group's address, with a file, and says who sent it.
    await row(page, `Desk one ${mark}`).click()
    await reader.getByRole('button', { name: 'Reply', exact: true }).last().click()
    const compose = page.getByRole('dialog', { name: 'New message' })
    const from = compose.getByLabel('From', { exact: true })
    await expect(from.locator('option:checked')).toHaveText(`Front desk <${b.desk}>`)
    // The group's address is offered once: under the group mailbox.
    await expect(from.locator('option', { hasText: b.desk })).toHaveCount(1)
    await compose.getByRole('textbox', { name: 'Message' }).pressSequentially('Answered from the desk.')
    await compose.locator('.mail-compose-foot input[type="file"]').setInputFiles({ name: 'opening-hours.txt', mimeType: 'text/plain', buffer: Buffer.from('Monday to Friday, nine to five.') })
    await expect(compose.getByRole('button', { name: 'Send as link' })).toBeVisible({ timeout: 20_000 })
    await expect(compose.getByRole('button', { name: 'Send later' })).toHaveCount(0)
    await expect(compose.getByRole('button', { name: 'Remind me if no reply' })).toHaveCount(0)
    await fits(page)
    await shot(page, info, 'mailgroup-compose')
    await compose.getByRole('button', { name: 'Send', exact: true }).click()
    await expect(page.locator('.mail-toast').getByText('Sent', { exact: true })).toBeVisible({ timeout: 30_000 })
    const cyIds = await accounts(b.cy, '')
    await expect.poll(async () => (await found(b.cy, cyIds.own, `Re: Desk one ${mark}`)).length, { timeout: 30_000 }).toBe(1)
    const got = (await found(b.cy, cyIds.own, `Re: Desk one ${mark}`))[0]
    expect(got.from[0]).toMatchObject({ email: b.desk, name: 'Front desk' })
    expect(got.sender?.[0]?.email).toBe(b.ann.login)
    expect(got.attachments.map((a) => a.name)).toEqual(['opening-hours.txt'])

    // The copy is in the group's Sent, and the reader says which member sent it.
    await toList(page, info)
    await (await folder(page, info, 'Sent')).click()
    await row(page, `Re: Desk one ${mark}`).click()
    await expect(reader.locator('.mail-card-sentby')).toHaveText('Sent by Ann Example', { timeout: 20_000 })
    // (A tap on the row can leave a person's card open over the lines: the subject takes it away.)
    await reader.getByRole('heading', { name: `Re: Desk one ${mark}` }).click()
    await shot(page, info, 'mailgroup-sent')

    // New mail for the group shows while its Inbox is open, with no reload.
    await toList(page, info)
    await (await folder(page, info, 'Inbox')).click()
    await expect(row(page, `Desk one ${mark}`)).toBeVisible()
    await send(b.cy, b.desk, `Desk two ${mark}`)
    await expect(row(page, `Desk two ${mark}`)).toBeVisible({ timeout: 40_000 })

    // Moved to another of the group's folders.
    await row(page, `Desk two ${mark}`).click()
    await reader.getByRole('button', { name: 'Move to' }).click()
    await page.getByRole('menuitem', { name: 'Archive' }).click()
    const folders = await jmap(b.ann, [['Mailbox/get', { accountId: ids.named, properties: ['role'] }, 'm']])
    const archive = folders.m.list.find((m: { role: string }) => m.role === 'archive').id as string
    await expect.poll(async () => (await found(b.ann, ids.named, `Desk two ${mark}`))[0]?.mailboxIds, { timeout: 15_000 }).toEqual({ [archive]: true })
  } finally {
    await wipe(b.admin, b.domainId)
    await b.admin.dispose()
  }
})

test('a group mailbox follows membership while Mail is open', async ({ page, baseURL }, info) => {
  needs()
  needHearthMail('the membership is changed on the server with x:Account/set (urn:hearth-mail:jmap), and only Hearth Mail ends push when groups change')
  test.setTimeout(180_000)
  const b = await bed(baseURL!, info)
  try {
    const mark = unique(info, 'k')
    await send(b.cy, b.desk, `Desk ${mark}`)
    await send(b.cy, b.ann.login, `Own ${mark}`)
    await signIn(page, b.who, password)
    await signedIn(page)
    await openMail(page)
    const failures: string[] = []
    page.on('pageerror', (e) => failures.push(e.message))
    const deskRow = async () => (await mailboxes(page, info)).getByRole('button', { name: new RegExp(`^${b.desk.replace(/\./g, '\\.')}`) })
    await (await deskRow()).click()
    await expect(row(page, `Desk ${mark}`)).toBeVisible({ timeout: 30_000 })
    await row(page, `Desk ${mark}`).click()
    await expect(page.getByRole('region', { name: 'Conversation' }).getByRole('heading', { name: `Desk ${mark}` })).toBeVisible({ timeout: 20_000 })

    // Removed in Administration with the group's message open: one
    // notice, the member's own Inbox, nothing of the group left.
    await b.members()
    const notice = page.locator('.mail-toast').getByText(`${b.desk} is no longer available`, { exact: true })
    await expect(notice).toBeVisible({ timeout: 15_000 })
    await expect(row(page, `Own ${mark}`)).toBeVisible({ timeout: 20_000 })
    await expect(row(page, `Desk ${mark}`)).toHaveCount(0)
    await expect(page.locator('.mail-toast.error')).toHaveCount(0)
    await page.screenshot({ path: `screenshots/${info.project.name}/mailgroup-removed.png`, fullPage: true })
    await expect(await deskRow()).toHaveCount(0)
    await shot(page, info, 'mailgroup-removed-list')
    if (isPhone(info)) await page.keyboard.press('Escape')
    // No kept list brings it back.
    await page.reload()
    await expect(row(page, `Own ${mark}`)).toBeVisible({ timeout: 30_000 })
    await expect(await deskRow()).toHaveCount(0)
    if (isPhone(info)) await page.keyboard.press('Escape')

    // Added again: there without a reload.
    await b.members(b.ann.login)
    if (isPhone(info)) await nav(page, 'Folders')
    await expect(page.getByRole('region', { name: 'Mailboxes' }).getByRole('button', { name: new RegExp(`^${b.desk.replace(/\./g, '\\.')}`) })).toBeVisible({ timeout: 15_000 })
    await (await deskRow()).click()
    await expect(row(page, `Desk ${mark}`)).toBeVisible({ timeout: 30_000 })

    // Removed on the mail server itself, behind Hearth's back: the mail
    // server's next answer to the member says the session changed (or
    // refuses the group mailbox), and the mailbox leaves the same way.
    // Refresh is that next request, unless a push got there first.
    const direct = await fetch(jmapBase() + '/jmap/', {
      method: 'POST', headers: { Authorization: `Bearer ${process.env.MAIL_TEST_ADMIN_TOKEN}`, 'Content-Type': 'application/json' },
      body: JSON.stringify({ using: ['urn:ietf:params:jmap:core', 'urn:hearth-mail:jmap'], methodCalls: [['x:Account/set', { update: { [b.annId]: { [`memberGroupIds/${b.groupId}`]: null } } }, 'u']] }),
    })
    expect(JSON.stringify(await direct.json())).toContain('"updated"')
    await page.getByRole('button', { name: 'Refresh' }).click()
    await expect(notice).toBeVisible({ timeout: 15_000 })
    await expect(row(page, `Own ${mark}`)).toBeVisible({ timeout: 20_000 })
    await expect(await deskRow()).toHaveCount(0)
    expect(failures, 'page errors').toEqual([])
  } finally {
    await wipe(b.admin, b.domainId)
    await b.admin.dispose()
  }
})
