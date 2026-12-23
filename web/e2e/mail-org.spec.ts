// The organisation's mail (docs/plans/organisations.md, "Order after
// O3", 2 and 4): Administration, Mailboxes (each new member's Hearth Mail
// mailbox, made on the throwaway mail server with its admin's API key)
// and a group's mail policy, which switches off a mailbox it does not
// allow: the person sees it in Mail, nothing is removed. Needs the
// throwaway JMAP server (scripts/mail-server.sh); the provisioning test
// also its API key (MAIL_TEST_ADMIN_TOKEN). The settings are the server's
// own: each test puts them back. Screenshots mailorg-*.
import { expect, test } from '@playwright/test'
import { adminPassword, api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { needMail } from './mail'

const jmap = process.env.MAIL_TEST_JMAP_URL ?? ''
const mailUsers = (process.env.MAIL_TEST_USERS ?? '').split(' ').filter(Boolean).map((p) => p.split(/:(.*)/s))

test('an admin sets up a mailbox for every new member', async ({ page, baseURL }, info) => {
  needMail(!jmap || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/mailboxes')
  await expect(page.getByRole('heading', { name: 'Mailboxes', level: 1 })).toBeVisible()
  await expect(page.getByText('Hearth Mail connected')).toBeVisible()
  await page.getByLabel('Domain').fill('example.org')
  await page.getByLabel('Address').selectOption('first.last')
  await page.getByLabel('Quota (GB)').fill('2')
  await page.getByLabel("Keep a deleted member's mail (days)").fill('30')
  // Bringing in the members who are already there is a switch of its
  // own, off, and only to be had beside new members' mailboxes.
  const existing = page.getByRole('switch', { name: 'Bring in existing members and mailboxes' })
  await expect(existing).toBeDisabled()
  await page.getByRole('switch', { name: 'A mailbox for every new member' }).click()
  await expect(existing).toBeEnabled()
  await expect(existing).not.toBeChecked()
  // Mail in phone profiles is on until an admin switches it off (on is
  // the default since 2026-12-05; an earlier run may have left it either
  // way): switched over, it is kept so, then put back on below.
  const inProfile = page.getByRole('switch', { name: 'Mail in phone profiles' })
  const wasOn = (await inProfile.getAttribute('aria-checked')) === 'true'
  await inProfile.click()
  await shot(page, info, 'mailorg-mailboxes')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  await page.reload()
  await expect(inProfile).toBeChecked({ checked: !wasOn })
  // A domain the server does not host is refused.
  await page.getByLabel('Domain').fill('nowhere.example')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Hearth Mail does not host this domain')).toBeVisible()
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('PUT', '/admin/mail/provisioning', { enabled: false, domain: 'example.org', pattern: 'first.last', quotaMb: 0, retentionDays: 30, mailInProfile: true })
  await admin.dispose()
})

test("a group's mail policy switches a mailbox off, and back on", async ({ page, baseURL }, info) => {
  needMail(!jmap || mailUsers.length < 3, 'needs the throwaway mail server')
  const admin = await api(baseURL!, 'admin', adminPassword())
  const group = (await admin.call('POST', '/admin/groups', { name: unique(info, 'Mail ward ') })) as { id: number }
  const who = unique(info, 'mp').toLowerCase()
  await makeUser(baseURL!, who, { groupIds: [group.id] })
  const person = await api(baseURL!, who, password)
  const [login, secret] = mailUsers[2]
  await person.call('POST', '/mail/accounts', { address: jmap, username: login, secret, auth: 'password' })
  await person.dispose()
  try {
    // The policy dialog, as the admin sets it.
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/security')
    await page.getByRole('button', { name: 'Add policy' }).click()
    const dialog = page.getByRole('dialog', { name: 'Add policy' })
    await dialog.getByLabel('For').selectOption(String(group.id))
    await dialog.getByRole('switch', { name: 'Two-factor required' }).click()
    await dialog.getByLabel('Other mailboxes').selectOption('domains')
    await dialog.getByLabel('Allowed domains').fill('hospital.org')
    await shot(page, info, 'mailorg-policy')
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('listitem').filter({ hasText: 'Mail: hospital.org' })).toBeVisible()

    // The person's mailbox is switched off at its next use.
    await page.context().clearCookies()
    await signIn(page, who, password)
    await signedIn(page)
    await page.goto('/mail')
    // The sidebar says so on a computer (a phone keeps it in its sheet);
    // Mail settings everywhere.
    if (!info.project.name.match(/phone/)) {
      await expect(page.locator('.mail-problem').getByText('Switched off')).toBeVisible({ timeout: 20_000 })
      await shot(page, info, 'mailorg-switched-off')
    }
    await page.goto('/mail/settings')
    await expect(page.getByText('Switched off by your organisation')).toBeVisible({ timeout: 20_000 })
    await shot(page, info, 'mailorg-settings-off')
  } finally {
    await admin.call('DELETE', `/admin/security/policies/${group.id}`)
    await admin.dispose()
  }
  // No policy: it works again (nothing was removed).
  await page.reload()
  await expect(page.getByText('Switched off by your organisation')).toHaveCount(0, { timeout: 20_000 })
})
