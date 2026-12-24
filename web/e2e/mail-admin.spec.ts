// Hearth Mail administration (Administration, Mailboxes; internal/
// mailadmin) against the throwaway mail server (scripts/mail-server.sh)
// with its admin's API key: a domain of the test's own with its DNS
// records, a mailbox with an alias, a group mailbox with a member, a
// mailing list; then the alias as a From address in Mail's composer, and
// the message arriving from it. Everything made on the shared server is
// removed at the end, also when a step fails. Screenshots mailadm-*.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { needMail, signInAs } from './mail'
const jmap = process.env.MAIL_TEST_JMAP_URL ?? ''
const needs = () => needMail(!jmap || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')

type Admin = Awaited<ReturnType<typeof api>>

/** A domain of the test's own, removed with everything on it afterwards. */
async function testDomain(admin: Admin, info: TestInfo) {
  const name = `${unique(info, 'adm').toLowerCase()}.test`
  const made = await admin.call('POST', '/admin/mail/domains', { name }) as { id: string }
  return { name, id: made.id }
}

/** Removes a test domain and what is on it through the page's own API. */
async function wipe(admin: Admin, domainId: string) {
  const c = await admin.call('GET', `/admin/mail/domains/${domainId}/contents`).catch(() => null) as
    { mailboxes: { id: string }[]; groups: { id: string }[]; lists: { id: string }[] } | null
  if (c) {
    for (const l of c.lists) await admin.call('DELETE', `/admin/mail/lists/${l.id}`)
    for (const g of c.groups) await admin.call('DELETE', `/admin/mail/groups/${g.id}`)
    for (const m of c.mailboxes) await admin.call('DELETE', `/admin/mail/mailboxes/${m.id}`)
  }
  await admin.call('DELETE', `/admin/mail/domains/${domainId}`).catch(() => undefined)
}

/** Opens a tab of Administration, Mailboxes. */
async function tab(page: Page, name: string) {
  await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name }).click()
}

/** Waits for the toasts to go, so a screenshot shows the screen itself. */
async function settled(page: Page) {
  await expect(page.locator('.toast')).toHaveCount(0, { timeout: 10_000 })
}

/** No sideways scroll and nothing past the screen's right edge. */
async function fits(page: Page) {
  const wide = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)
  expect(wide).toBeLessThanOrEqual(0)
}

test('an admin runs Hearth Mail: domains, mailboxes, aliases, groups, lists', async ({ page, baseURL }, info) => {
  needs()
  const admin = await api(baseURL!, 'admin', adminPassword())
  const dom = await testDomain(admin, info)
  try {
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/mailboxes')
    await expect(page.getByRole('heading', { name: 'Mailboxes', level: 1 })).toBeVisible()

    // Domains: the list, a domain's state and records.
    await tab(page, 'Domains')
    await expect(page.getByRole('button', { name: new RegExp(dom.name.replace(/\./g, '\\.')) })).toBeVisible()
    await fits(page)
    await shot(page, info, 'mailadm-domains')
    await page.getByRole('button', { name: new RegExp(dom.name.replace(/\./g, '\\.')) }).click()
    const domDialog = page.getByRole('dialog', { name: dom.name })
    await expect(domDialog.getByLabel(`MX ${dom.name}`)).toBeVisible()
    await expect(domDialog.getByRole('button', { name: 'Copy zone file' })).toBeVisible()
    await shot(page, info, 'mailadm-domain')
    await fits(page)
    await (isPhone(info) ? domDialog.getByRole('button', { name: 'Back' }) : domDialog.getByRole('button', { name: 'Close' })).click()

    // Mailboxes: a new one on the test's domain.
    await tab(page, 'Mailboxes')
    await page.getByLabel('Domain').selectOption({ label: dom.name })
    await page.getByRole('button', { name: 'New mailbox' }).click()
    const made = page.getByRole('dialog', { name: 'New mailbox' })
    await made.getByLabel('Address').fill('ann')
    await made.getByLabel('Name').fill('Ann Example')
    await made.getByLabel('Password', { exact: true }).fill('a-long-password-1')
    await made.getByLabel('Quota (GB)').fill('1')
    await shot(page, info, 'mailadm-new-mailbox')
    await made.getByRole('button', { name: 'Make' }).first().click()
    await expect(page.getByText('Mailbox made', { exact: true })).toBeVisible()
    const annRow = page.getByRole('button', { name: new RegExp(`ann@${dom.name.replace(/\./g, '\\.')}`) })
    await expect(annRow).toBeVisible()

    // Its alias, saved.
    await annRow.click()
    const box = page.getByRole('dialog', { name: `ann@${dom.name}` })
    await box.getByLabel('Aliases').fill(`info@${dom.name}`)
    await box.getByRole('button', { name: 'Add', exact: true }).click()
    await expect(box.getByRole('button', { name: `Remove info@${dom.name}` })).toBeVisible()
    await shot(page, info, 'mailadm-mailbox')
    await fits(page)
    await box.getByRole('button', { name: 'Save' }).first().click()
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()
    await expect(annRow).toContainText('1 alias')
    await fits(page)
    await settled(page)
    await shot(page, info, 'mailadm-mailboxes')

    // Groups: a group mailbox with Ann in it.
    await tab(page, 'Groups')
    await page.getByRole('button', { name: 'New group mailbox' }).click()
    const newGroup = page.getByRole('dialog', { name: 'New group mailbox' })
    await newGroup.getByLabel('Address').fill('ward')
    await newGroup.getByLabel('Name').fill('Ward')
    await newGroup.getByRole('button', { name: 'Make' }).first().click()
    await page.getByRole('button', { name: new RegExp(`ward@`) }).click()
    const group = page.getByRole('dialog', { name: `ward@${dom.name}` })
    await group.getByLabel('Members').fill(`ann@${dom.name}`)
    await group.getByLabel('Members').press('Enter')
    await expect(group.getByRole('button', { name: `Remove ann@${dom.name}` })).toBeVisible()
    await shot(page, info, 'mailadm-group')
    await group.getByRole('button', { name: 'Save' }).first().click()
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()
    const members = await admin.call('GET', `/admin/mail/groups/${(await contents(admin, dom.id)).groups[0].id}/members`) as { members: { address: string }[] }
    expect(members.members.map((m) => m.address)).toEqual([`ann@${dom.name}`])

    // Lists: everyone, with someone elsewhere too.
    await tab(page, 'Lists')
    await page.getByRole('button', { name: 'New mailing list' }).click()
    const list = page.getByRole('dialog', { name: 'New mailing list' })
    await list.getByLabel('Address').fill('everyone')
    await list.getByLabel('Recipients').fill(`ann@${dom.name}, outside@example.net`)
    await list.getByRole('button', { name: 'Add', exact: true }).click()
    await expect(list.getByRole('button', { name: 'Remove outside@example.net' })).toBeVisible()
    await shot(page, info, 'mailadm-new-list')
    await list.getByRole('button', { name: 'Make' }).first().click()
    await expect(page.getByRole('button', { name: /everyone@/ })).toContainText('2 recipients')
    await fits(page)
    await settled(page)
    await shot(page, info, 'mailadm-lists')

    // A domain with mailboxes on it is not removed.
    await tab(page, 'Domains')
    await page.getByRole('button', { name: new RegExp(dom.name.replace(/\./g, '\\.')) }).click()
    const again = page.getByRole('dialog', { name: dom.name })
    await again.getByRole('button', { name: 'Remove domain' }).click()
    // The question is a dialog named for its action on every server: the
    // plain one, or the list of published records on a server that keeps
    // it, nested in the domain's dialog. "The last Remove domain button"
    // was the domain dialog's own there, behind the question.
    await page.getByRole('dialog', { name: 'Remove domain' }).getByRole('button', { name: 'Remove domain' }).click()
    await expect(again.getByText("Remove the domain's mailboxes, groups and lists first")).toBeVisible()
  } finally {
    await wipe(admin, dom.id)
    await admin.dispose()
  }
})

async function contents(admin: Admin, domainId: string) {
  return admin.call('GET', `/admin/mail/domains/${domainId}/contents`) as Promise<{ groups: { id: string }[]; mailboxes: { id: string; address: string }[] }>
}

test('an alias is a From address in Mail, and mail goes out from it', async ({ page, baseURL }, info) => {
  needs()
  const admin = await api(baseURL!, 'admin', adminPassword())
  const dom = await testDomain(admin, info)
  try {
    const box = await admin.call('POST', `/admin/mail/domains/${dom.id}/mailboxes`, { name: 'sam', fullName: 'Sam', password: 'a-long-password-2', quotaMb: 0 }) as { id: string; address: string }
    await admin.call('PUT', `/admin/mail/mailboxes/${box.id}`, { fullName: 'Sam', quotaMb: 0, aliases: [`desk@${dom.name}`] })
    const who = unique(info, 'ma').toLowerCase()
    await makeUser(baseURL!, who)
    const person = await api(baseURL!, who, password)
    signInAs({ login: box.address, password: 'a-long-password-2' })
    await person.call('POST', '/mail/accounts', { address: jmap, username: box.address, secret: 'a-long-password-2', auth: 'password' })
    await person.dispose()

    await signIn(page, who, password)
    await signedIn(page)
    await page.goto('/mail')
    await (isPhone(info) ? page.getByRole('main').getByRole('button', { name: 'New message' }) : page.getByRole('navigation', { name: 'Folders' }).getByRole('button', { name: 'New message' })).click()
    const compose = page.getByRole('dialog', { name: 'New message' })
    const from = compose.getByLabel('From', { exact: true })
    await expect(from.locator('option', { hasText: `desk@${dom.name}` })).toHaveCount(1)
    await from.selectOption({ label: `Sam <desk@${dom.name}>` })
    const subject = `From the desk ${unique(info, 's')}`
    await compose.getByRole('combobox', { name: 'To' }).fill(box.address)
    await compose.getByRole('combobox', { name: 'To' }).press('Enter')
    await compose.getByLabel('Subject').fill(subject)
    await compose.getByRole('textbox', { name: 'Message' }).pressSequentially('Sent as the desk.')
    await shot(page, info, 'mailadm-compose-from')
    await compose.getByRole('button', { name: 'Send', exact: true }).click()
    await expect(page.locator('.mail-toast').getByText('Sent', { exact: true })).toBeVisible({ timeout: 20_000 })
    // It arrives at Sam's from the alias.
    await expect.poll(() => fromOf(box.address, 'a-long-password-2', subject), { timeout: 30_000 }).toBe(`desk@${dom.name}`)
  } finally {
    await wipe(admin, dom.id)
    await admin.dispose()
  }
})

/** The From address of the message with this subject in a mailbox, read on the mail server. */
async function fromOf(login: string, secret: string, subject: string) {
  const auth = `Basic ${Buffer.from(`${login}:${secret}`).toString('base64')}`
  const session = await (await fetch(`${jmap}/jmap/session`, { headers: { Authorization: auth } })).json() as { primaryAccounts: Record<string, string> }
  const accountId = session.primaryAccounts['urn:ietf:params:jmap:mail']
  const res = await fetch(`${jmap}/jmap/`, {
    method: 'POST',
    headers: { Authorization: auth, 'Content-Type': 'application/json' },
    body: JSON.stringify({
      using: ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail'],
      methodCalls: [
        ['Email/query', { accountId, filter: { subject } }, 'q'],
        ['Email/get', { accountId, '#ids': { resultOf: 'q', name: 'Email/query', path: '/ids' }, properties: ['from', 'mailboxIds', 'keywords'] }, 'g'],
      ],
    }),
  })
  const body = await res.json() as { methodResponses: [string, { list?: { from: { email: string }[]; keywords: Record<string, boolean> }[] }][] }
  // The copy delivered, not the one in Sent.
  const got = (body.methodResponses[1]?.[1].list ?? []).find((m) => !m.keywords?.$seen)
  return got?.from?.[0]?.email ?? ''
}
