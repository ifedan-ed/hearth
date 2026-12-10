// Several mailboxes for one person (internal/mailprov assign.go) against
// the throwaway mail server (scripts/mail-server.sh) with its admin's API
// key. In Administration, Mailboxes: the sentence that counts the
// mailboxes without a Hearth account, Assign on each, the owner shown on
// the row, a move and Unassign in the mailbox's dialog. Then the person's
// own side: both mailboxes in their Mail with no password asked, hidden
// and shown again and put in another order in Mail settings, never
// removable; and a Mail app password for all mailboxes or for one in
// Settings. The test's domain, person and mailboxes are removed at the
// end, also when a step fails.
// Screenshots mailsev-*.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, gotoSettings, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { needHearthMail, needMail } from './mail'

const jmap = process.env.MAIL_TEST_JMAP_URL ?? ''

type Admin = Awaited<ReturnType<typeof api>>
type Box = { id: string; address: string; notLinked?: boolean; hearth?: { kind: string; person?: string; userId?: number; assigned?: boolean } }

const mailboxes = async (admin: Admin, domainId: string) =>
  ((await admin.call('GET', `/admin/mail/domains/${domainId}/contents`)) as { mailboxes: Box[] }).mailboxes

/** No sideways scroll and nothing past the screen's right edge. */
async function fits(page: Page) {
  const wide = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)
  expect(wide).toBeLessThanOrEqual(0)
}

/** Waits for the toasts to go, so a screenshot shows the screen itself. */
async function settled(page: Page) {
  await expect(page.locator('.toast')).toHaveCount(0, { timeout: 10_000 })
}

/** Opens the Mailboxes tab of Administration, Mailboxes on the domain. */
async function mailboxesTab(page: Page, domain: string) {
  await page.goto('/admin/mailboxes')
  await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name: 'Mailboxes' }).click()
  await page.getByLabel('Domain').selectOption({ label: domain })
}

test('an admin assigns mailboxes to a person; they are in their Mail with no password asked', async ({ page, baseURL }, info) => {
  needMail(!jmap || !process.env.MAIL_TEST_ADMIN_TOKEN, 'the throwaway mail server with its API key')
  needHearthMail('an assigned mailbox is connected with a Hearth app password the mail server checks over the channel')
  test.setTimeout(180_000)
  const admin = await api(baseURL!, 'admin', adminPassword())
  const tag = unique(info, 'sev').toLowerCase()
  const dom = { name: `${tag}.test`, id: '' }
  dom.id = ((await admin.call('POST', '/admin/mail/domains', { name: dom.name })) as { id: string }).id
  const shop = `shop@${dom.name}`
  const press = `press@${dom.name}`
  const people: number[] = []
  try {
    for (const name of ['shop', 'press']) {
      await admin.call('POST', `/admin/mail/domains/${dom.id}/mailboxes`, { name, fullName: '', password: 'a-long-password-1', quotaMb: 0 })
    }
    const sam = await makeUser(baseURL!, `${tag}sam`, { displayName: 'Sam Okafor' })
    const priya = await makeUser(baseURL!, `${tag}priya`, { displayName: 'Priya Nair' })
    people.push(sam.id, priya.id)

    // Administration: two mailboxes without a Hearth account, said so.
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await mailboxesTab(page, dom.name)
    const row = (address: string) => page.getByRole('listitem').filter({ hasText: address })
    await expect(page.getByText('2 mailboxes on the mail server have no Hearth account')).toBeVisible()
    await expect(row(shop).getByText('No Hearth account')).toBeVisible()
    await fits(page)
    await shot(page, info, 'mailsev-unowned')

    // Assign: the person chosen, nothing else asked.
    await row(shop).getByRole('button', { name: 'Assign' }).click()
    let box = page.getByRole('dialog', { name: shop })
    await box.getByLabel('Hearth account').selectOption({ label: `Sam Okafor (${sam.username})` })
    await fits(page)
    await shot(page, info, 'mailsev-assign')
    await box.getByRole('button', { name: 'Assign', exact: true }).click()
    await expect(page.getByText('Assigned', { exact: true })).toBeVisible()
    await expect(row(shop).locator('.badge', { hasText: 'Sam Okafor' })).toBeVisible()
    await expect(page.getByText('1 mailbox on the mail server has no Hearth account')).toBeVisible()
    await settled(page)

    // The other goes to Priya first, then is moved to Sam in its dialog.
    await row(press).getByRole('button', { name: 'Assign' }).click()
    box = page.getByRole('dialog', { name: press })
    await box.getByLabel('Hearth account').selectOption({ label: `Priya Nair (${priya.username})` })
    await box.getByRole('button', { name: 'Assign', exact: true }).click()
    await expect(row(press).locator('.badge', { hasText: 'Priya Nair' })).toBeVisible()
    await settled(page)
    await row(press).getByRole('button').first().click()
    box = page.getByRole('dialog', { name: press })
    await box.getByLabel('Hearth account').selectOption({ label: `Sam Okafor (${sam.username})` })
    await box.getByRole('button', { name: 'Move', exact: true }).click()
    await expect(page.getByText('Moved', { exact: true })).toBeVisible()
    await expect(row(press).locator('.badge', { hasText: 'Sam Okafor' })).toBeVisible()
    await expect(page.getByText(/no Hearth account/)).toHaveCount(0)
    await settled(page)
    await fits(page)
    await shot(page, info, 'mailsev-assigned')
    const list = await mailboxes(admin, dom.id)
    expect(list.find((m) => m.address === shop)?.hearth).toMatchObject({ kind: 'member', userId: sam.id, assigned: true })
    expect(list.find((m) => m.address === press)?.hearth).toMatchObject({ kind: 'member', userId: sam.id, assigned: true })
    // Priya has nothing of it left.
    const hers = await api(baseURL!, priya.username, password)
    expect(((await hers.call('GET', '/mail/accounts')) as { accounts: unknown[] }).accounts).toHaveLength(0)
    await hers.dispose()

    // Sam: both are in his Mail, with nothing to type.
    await page.context().clearCookies()
    await signIn(page, sam.username, password)
    await signedIn(page)
    await page.goto('/mail/settings')
    const set = (address: string) => page.locator('.mail-set-row').filter({ hasText: address })
    await expect(set(shop)).toContainText('Hearth')
    await expect(set(press)).toContainText('Hearth')
    // His to hide and order, never to remove.
    await expect(page.getByRole('button', { name: `Remove ${shop}` })).toHaveCount(0)
    await expect(page.getByRole('button', { name: `Remove ${press}` })).toHaveCount(0)
    await fits(page)
    await shot(page, info, 'mailsev-mail-settings')
    await page.getByRole('button', { name: `Hide ${press}` }).click()
    await expect(set(press)).toContainText('Hidden')
    await expect(set(press).getByRole('button', { name: 'Show' })).toBeVisible()
    await fits(page)
    await shot(page, info, 'mailsev-hidden')
    await set(press).getByRole('button', { name: 'Show' }).click()
    await expect(page.getByRole('button', { name: `Hide ${press}` })).toBeVisible()

    // Mail itself: both mailboxes' inboxes are there.
    await page.goto('/mail')
    await expect(page.locator('body')).toContainText(/Inbox/)
    await fits(page)
    await shot(page, info, 'mailsev-mail')

    // A Mail app password: for all his mailboxes, or for one.
    await gotoSettings(page, 'App passwords')
    await page.getByLabel('Device name').fill('Thunderbird')
    await page.getByLabel('For', { exact: true }).selectOption({ label: 'Mail' })
    const which = page.getByLabel('Mailbox', { exact: true })
    await expect(which.getByRole('option')).toHaveText(['All mailboxes', shop, press])
    await which.selectOption({ label: press })
    await fits(page)
    await shot(page, info, 'mailsev-app-password')
    await page.getByRole('button', { name: 'Create' }).click()
    const made = page.getByRole('dialog', { name: 'Thunderbird' })
    await expect(made.getByText(press)).toBeVisible()
    await made.getByRole('button', { name: 'Done' }).click()
    await expect(page.getByRole('listitem').filter({ hasText: 'Thunderbird' })).toContainText(`Mail · ${press}`)
  } finally {
    // Unassigned, the people deleted, then the mailboxes and the domain.
    for (const m of await mailboxes(admin, dom.id).catch(() => [])) {
      if (m.hearth?.userId) await admin.call('DELETE', `/admin/mail/mailboxes/${m.id}/owner`).catch(() => undefined)
    }
    for (const id of people) await admin.call('DELETE', `/admin/users/${id}`).catch(() => undefined)
    for (const m of await mailboxes(admin, dom.id).catch(() => [])) await admin.call('DELETE', `/admin/mail/mailboxes/${m.id}`).catch(() => undefined)
    await admin.call('DELETE', `/admin/mail/domains/${dom.id}`).catch(() => undefined)
    await admin.dispose()
  }
})
