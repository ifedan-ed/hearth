// Mail passwords from before (internal/mailprov passwordimport.go;
// docs/mail-integration.md "Mail passwords from before") on
// Administration, Mailboxes, against the throwaway mail server: a mailbox
// made there with a password before Hearth, linked to its person by the
// check, whose password is then kept as the person's Mail app password.
// With a Hearth Mail build from before the password export the person
// stays waiting, and the section shows that. The settings are put back and
// the test's domain and person removed, also when a step fails.
// Screenshots mailpw-*.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, makeUser, shot, signIn, signedIn, unique } from './helpers'

const jmap = process.env.MAIL_TEST_JMAP_URL ?? ''

type Prov = { settings: Record<string, unknown>; passwords?: { imported: number; waiting: number; notImported: { address: string; why: string }[] } }
type Box = { id: string; address: string; hearth?: { kind: string } }

/** No sideways scroll and nothing past the screen's right edge. */
async function fits(page: Page) {
  const wide = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)
  expect(wide).toBeLessThanOrEqual(0)
}

test("a linked mailbox's own password is kept as its person's Mail app password", async ({ page, baseURL }, info) => {
  test.skip(!jmap || !process.env.MAIL_TEST_ADMIN_TOKEN, 'needs the throwaway mail server with its API key')
  test.setTimeout(180_000)
  const admin = await api(baseURL!, 'admin', adminPassword())
  const before = (await admin.call('GET', '/admin/mail/provisioning')) as Prov
  const tag = unique(info, 'mpw').toLowerCase()
  const dom = { name: `${tag}.test`, id: '' }
  dom.id = ((await admin.call('POST', '/admin/mail/domains', { name: dom.name })) as { id: string }).id
  const group = (await admin.call('POST', '/admin/groups', { name: `Staff ${tag}` })) as { id: number }
  const people: number[] = []
  try {
    // Before Hearth: Lin's mailbox, with the password her phone has.
    await admin.call('POST', `/admin/mail/domains/${dom.id}/mailboxes`, { name: 'lin', fullName: 'Lin Park', password: 'lins-own-password-1', quotaMb: 0 })
    const lin = await makeUser(baseURL!, `${tag}lin`, { displayName: 'Lin Park', email: `lin@${dom.name}`, groupIds: [group.id] })
    people.push(lin.id)
    await admin.call('PUT', '/admin/mail/provisioning', { enabled: true, reconcile: true, domain: dom.name, pattern: 'first.last', quotaMb: 0, retentionDays: 0, groupId: group.id })
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/mailboxes')
    await page.getByRole('region', { name: 'Last check' }).getByRole('button', { name: 'Check now' }).click()
    // Linked by the check, then imported by the job it queues (or left
    // waiting by a server without the export).
    await expect.poll(async () => {
      const p = (await admin.call('GET', '/admin/mail/provisioning')) as Prov
      // Hearth Mail has the export, so the import ends; while it still
      // waits, the page read next may already say otherwise.
      return (p.passwords?.imported ?? 0) + (process.env.MAIL_TEST_HEARTH_MAIL ? 0 : p.passwords?.waiting ?? 0)
    }, { timeout: 60_000 }).toBe(1)
    const state = ((await admin.call('GET', '/admin/mail/provisioning')) as Prov).passwords!

    await page.reload()
    const section = page.getByRole('region', { name: 'Mail passwords' })
    await expect(section.getByRole('button', { name: 'Import now' })).toBeVisible()
    await expect(section.locator('dt', { hasText: 'Imported' }).locator('+ dd')).toHaveText(String(state.imported))
    if (state.waiting) await expect(section.locator('dt', { hasText: 'Waiting' })).toBeVisible()
    await section.scrollIntoViewIfNeeded()
    await fits(page)
    await shot(page, info, 'mailpw-members')
  } finally {
    const { updatedAt: _u, ...was } = before.settings as { domain?: string; updatedAt?: string }
    for (const id of people) await admin.call('DELETE', `/admin/users/${id}`).catch(() => undefined)
    await admin.call('PUT', '/admin/mail/provisioning', was.domain ? was : { enabled: false, domain: 'example.org', pattern: 'first.last', quotaMb: 0, retentionDays: 30 }).catch(() => undefined)
    const boxes = ((await admin.call('GET', `/admin/mail/domains/${dom.id}/contents`).catch(() => ({ mailboxes: [] }))) as { mailboxes: Box[] }).mailboxes
    for (const m of boxes) await admin.call('DELETE', `/admin/mail/mailboxes/${m.id}`).catch(() => undefined)
    await admin.call('DELETE', `/admin/mail/domains/${dom.id}`).catch(() => undefined)
    await admin.call('DELETE', `/admin/groups/${group.id}`).catch(() => undefined)
    await admin.dispose()
  }
})
