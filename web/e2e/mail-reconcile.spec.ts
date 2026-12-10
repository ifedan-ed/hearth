// Mailboxes from Hearth (docs/mail-integration.md step 2; internal/
// mailprov reconcile.go) on Administration, Mailboxes, against the
// throwaway mail server (scripts/mail-server.sh) with its admin's API
// key: mailboxes for one group's members, a mailbox from before linked
// by its address, the last check's report, one that is nobody's said to
// have no Hearth account, and a member's own page: quota, alias, and the rename
// offered after their name changed (the old address stays an alias).
// The settings are the server's own and are put back; the test's domain
// and people are removed at the end, also when a step fails.
// Screenshots mailrec-*.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

const jmap = process.env.MAIL_TEST_JMAP_URL ?? ''

type Admin = Awaited<ReturnType<typeof api>>
type Box = { id: string; address: string; name: string; quotaMb: number; aliases: { address: string }[]; notLinked?: boolean; hearth?: { kind: string; person?: string; renameTo?: string } }
type Prov = { settings: Record<string, unknown>; reconcile?: { at: string; made: number; linked: number; notLinked: number; refused?: string } }

const mailboxes = async (admin: Admin, domainId: string) =>
  ((await admin.call('GET', `/admin/mail/domains/${domainId}/contents`)) as { mailboxes: Box[] }).mailboxes

/** Opens a tab of Administration, Mailboxes. */
async function tab(page: Page, name: string) {
  await page.getByRole('tablist', { name: 'Mailboxes' }).getByRole('tab', { name }).click()
}

/** No sideways scroll and nothing past the screen's right edge. */
async function fits(page: Page) {
  const wide = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)
  expect(wide).toBeLessThanOrEqual(0)
}

/** Waits for the toasts to go, so a screenshot shows the screen itself. */
async function settled(page: Page) {
  await expect(page.locator('.toast')).toHaveCount(0, { timeout: 10_000 })
}

test("mailboxes follow Hearth's people: made, linked, checked, renamed", async ({ page, baseURL }, info) => {
  test.skip(!jmap || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
  test.setTimeout(180_000)
  const admin = await api(baseURL!, 'admin', adminPassword())
  const before = (await admin.call('GET', '/admin/mail/provisioning')) as Prov
  const tag = unique(info, 'rec').toLowerCase()
  const dom = { name: `${tag}.test`, id: '' }
  dom.id = ((await admin.call('POST', '/admin/mail/domains', { name: dom.name })) as { id: string }).id
  const group = (await admin.call('POST', '/admin/groups', { name: `Staff ${tag}` })) as { id: number }
  const people: number[] = []
  try {
    // Before provisioning: a mailbox that is Lin's (her Hearth address),
    // one that is nobody's, and two people in the group.
    for (const name of ['lin', 'archive']) {
      await admin.call('POST', `/admin/mail/domains/${dom.id}/mailboxes`, { name, fullName: '', password: 'a-long-password-1', quotaMb: 0 })
    }
    const rita = await makeUser(baseURL!, `${tag}rita`, { displayName: 'Rita Stone', groupIds: [group.id] })
    const lin = await makeUser(baseURL!, `${tag}lin`, { displayName: 'Lin Park', email: `lin@${dom.name}`, groupIds: [group.id] })
    people.push(rita.id, lin.id)

    // Members: the domain, the group, switched on.
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/mailboxes')
    await expect(page.getByText('Hearth Mail connected')).toBeVisible()
    await page.getByLabel('Domain').fill(dom.name)
    await page.getByLabel('For', { exact: true }).selectOption({ label: `Staff ${tag}` })
    await page.getByLabel('Address', { exact: true }).selectOption('first.last')
    await page.getByLabel('Quota (GB)').fill('1')
    await page.getByLabel("Keep a deleted member's mail (days)").fill('0')
    // New members' mailboxes alone bring nobody in; the second switch
    // does.
    for (const name of ['A mailbox for every new member', 'Bring in existing members and mailboxes']) {
      const on = page.getByRole('switch', { name })
      if ((await on.getAttribute('aria-checked')) !== 'true') await on.click()
    }
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()

    // The check: Rita's mailbox made, Lin's linked, the other left.
    const check = page.getByRole('region', { name: 'Last check' })
    await check.getByRole('button', { name: 'Check now' }).click()
    await expect.poll(async () => (await mailboxes(admin, dom.id)).filter((m) => m.hearth?.kind === 'member').length, { timeout: 60_000 }).toBe(2)
    await page.reload()
    await expect(check.getByText('When')).toBeVisible()
    // The check's report as the API has it, in the run's output (a report
    // without the unlinked mailbox was seen on GitHub, 2026-12-10).
    console.log('mail-reconcile report:', JSON.stringify(await admin.call('GET', '/admin/mail/provisioning')))
    await expect(check.getByText(/on the mail server ha(s|ve) no Hearth account/)).toBeVisible()
    // The mailbox linked is named with its person.
    await expect(check.locator('dd', { hasText: `lin@${dom.name} · Lin Park` })).toBeVisible()
    await settled(page)
    await fits(page)
    await shot(page, info, 'mailrec-new-members')
    const list = await mailboxes(admin, dom.id)
    expect(list.find((m) => m.address === `rita.stone@${dom.name}`)?.hearth).toMatchObject({ kind: 'member', person: 'Rita Stone' })
    expect(list.find((m) => m.address === `lin@${dom.name}`)?.hearth).toMatchObject({ kind: 'member', person: 'Lin Park' })
    expect(list.find((m) => m.address === `archive@${dom.name}`)).toMatchObject({ notLinked: true })

    // Mailboxes: who each is.
    await tab(page, 'Mailboxes')
    await page.getByLabel('Domain').selectOption({ label: dom.name })
    const row = (address: string) => page.getByRole('listitem').filter({ hasText: address })
    await expect(row(`rita.stone@${dom.name}`).locator('.badge', { hasText: 'Rita Stone' })).toBeVisible()
    await expect(row(`archive@${dom.name}`).getByText('No Hearth account')).toBeVisible()
    await fits(page)
    await shot(page, info, 'mailrec-mailboxes')

    // Rita's mailbox: her own quota and an alias.
    await row(`rita.stone@${dom.name}`).getByRole('button').first().click()
    let box = page.getByRole('dialog', { name: `rita.stone@${dom.name}` })
    await expect(box.getByLabel('Name', { exact: true })).toBeDisabled()
    await expect(box.getByLabel('Name', { exact: true })).toHaveValue('Rita Stone')
    await box.getByLabel('Quota (GB)').fill('2')
    await box.getByLabel('Aliases').fill(`rita@${dom.name}`)
    await box.getByRole('button', { name: 'Add', exact: true }).click()
    await box.getByRole('button', { name: 'Save' }).first().click()
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()
    await settled(page)

    // Her name changes: the check offers the new address, the admin
    // renames, and the old address stays as an alias.
    const her = await api(baseURL!, rita.username, password)
    await her.call('PATCH', '/me/profile', { displayName: 'Rita Moon' })
    await her.dispose()
    // The mailbox's name follows by the check that the change asked for.
    await expect.poll(async () => (await mailboxes(admin, dom.id)).find((m) => m.address === `rita.stone@${dom.name}`)?.name, { timeout: 60_000 }).toBe('Rita Moon')
    expect((await mailboxes(admin, dom.id)).find((m) => m.address === `rita.stone@${dom.name}`)?.hearth?.renameTo).toBe('rita.moon')
    await page.reload()
    await tab(page, 'Mailboxes')
    await page.getByLabel('Domain').selectOption({ label: dom.name })
    await row(`rita.stone@${dom.name}`).getByRole('button').first().click()
    box = page.getByRole('dialog', { name: `rita.stone@${dom.name}` })
    await expect(box.getByLabel('Address', { exact: true })).toHaveValue('rita.moon')
    await expect(box.getByLabel('Name', { exact: true })).toHaveValue('Rita Moon')
    await fits(page)
    await shot(page, info, 'mailrec-mailbox')
    await box.getByRole('button', { name: 'Rename' }).click()
    await expect(page.getByText('Renamed', { exact: true })).toBeVisible()
    await expect(row(`rita.moon@${dom.name}`)).toContainText('2 aliases')
    const renamed = (await mailboxes(admin, dom.id)).find((m) => m.address === `rita.moon@${dom.name}`)!
    expect(renamed.quotaMb).toBe(2048)
    expect(renamed.aliases.map((a) => a.address).sort()).toEqual([`rita.stone@${dom.name}`, `rita@${dom.name}`])
    expect(renamed.hearth?.renameTo).toBeUndefined()
    // Her Mail opens the mailbox under its new address. Hearth connects
    // it with a Hearth app password the mail server checks over the
    // channel, which only Hearth Mail does (upstream Inbuxa, on GitHub,
    // refuses it as a wrong password and she has no mailbox in Mail):
    // proven where the server is Hearth Mail.
    if (process.env.MAIL_TEST_HEARTH_MAIL) {
      const again = await api(baseURL!, rita.username, password)
      const accounts = (await again.call('GET', '/mail/accounts')) as { accounts: { username: string; native: boolean; error?: string }[] }
      await again.dispose()
      expect(accounts.accounts.find((a) => a.native)).toMatchObject({ username: `rita.moon@${dom.name}` })
    }
    await settled(page)
    await shot(page, info, 'mailrec-renamed')
    if (isPhone(info)) await fits(page)
  } finally {
    // The settings as they were (off, if there were none), the people
    // deleted (their mailboxes go with them: 0 days kept), then what is
    // left on the domain and the domain.
    const { updatedAt: _u, ...was } = before.settings as { domain?: string; updatedAt?: string }
    await admin.call('PUT', '/admin/mail/provisioning', { enabled: true, reconcile: true, domain: dom.name, pattern: 'first.last', quotaMb: 0, retentionDays: 0, groupId: group.id }).catch(() => undefined)
    for (const id of people) await admin.call('DELETE', `/admin/users/${id}`).catch(() => undefined)
    await expect.poll(async () => (await mailboxes(admin, dom.id)).filter((m) => m.hearth).length, { timeout: 60_000 }).toBe(0).catch(() => undefined)
    await admin.call('PUT', '/admin/mail/provisioning', was.domain ? was : { enabled: false, domain: 'example.org', pattern: 'first.last', quotaMb: 0, retentionDays: 30 }).catch(() => undefined)
    for (const m of await mailboxes(admin, dom.id).catch(() => [])) await admin.call('DELETE', `/admin/mail/mailboxes/${m.id}`).catch(() => undefined)
    await admin.call('DELETE', `/admin/mail/domains/${dom.id}`).catch(() => undefined)
    await admin.call('DELETE', `/admin/groups/${group.id}`).catch(() => undefined)
    await admin.dispose()
  }
})
