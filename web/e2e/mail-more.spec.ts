// Mail in the browser beyond JMAP mailboxes: an IMAP and SMTP mailbox
// through Hearth's connector (a throwaway Dovecot, plain on loopback),
// and search by meaning (a throwaway Qdrant, bge-m3 through LiteLLM).
// Each skips without its servers: scripts/mail-server.sh with
// MAIL_TEST_DOVECOT=1 and MAIL_TEST_QDRANT=1, and E2E_LITELLM_KEY_FILE.
import { expect, test } from '@playwright/test'
import { adminPassword, api, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { boxes, connect, deliver, message, openMail, releaseMail, row } from './mail'

test.afterEach(async ({ baseURL }, info) => releaseMail(baseURL!, info.testId))

test('an IMAP mailbox: added with its servers, mail both ways, live', async ({ page, baseURL }, info) => {
  const imap = process.env.MAIL_TEST_DOVECOT_IMAP ?? ''
  const smtp = process.env.MAIL_TEST_DOVECOT_SMTP ?? ''
  test.skip(!imap || !smtp, 'MAIL_TEST_DOVECOT_* not set')
  const policy = watchPolicy(page)
  const who = unique(info, 'ivy')
  await makeUser(baseURL!, who, { displayName: 'Ivy Imap' })
  // The test Dovecot makes a mailbox for any address on first sign-in.
  const me = `${who}@dovecot.test`
  const mark = unique(info, 'g')
  const [host, iport] = imap.split(':')
  const sport = smtp.split(':')[1]

  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/mail')
  await page.getByLabel('Email address or server').fill(me)
  await page.getByRole('button', { name: 'Continue' }).click()
  // Nothing is found for a made-up domain: the IMAP form, to fill in.
  await expect(page.getByText('Incoming (IMAP)')).toBeVisible({ timeout: 40_000 })
  await page.getByLabel('Your name').fill('Ivy Imap')
  await page.getByLabel('User name').fill(me)
  await page.getByLabel('Password or app password').fill('pass')
  const incoming = page.getByRole('group', { name: 'Incoming (IMAP)' })
  const outgoing = page.getByRole('group', { name: 'Outgoing (SMTP)' })
  await incoming.getByLabel('Server').fill(host)
  await incoming.getByLabel('Port').fill(iport)
  await incoming.getByRole('combobox').selectOption('none')
  await outgoing.getByLabel('Server').fill(host)
  await outgoing.getByLabel('Port').fill(sport)
  await outgoing.getByRole('combobox').selectOption('none')
  await shot(page, info, 'mail-imap-add')
  await page.getByRole('button', { name: 'Add mailbox' }).click()
  await expect(page.getByRole('heading', { name: /^Inbox/ })).toBeVisible({ timeout: 20_000 })

  // Send to itself over SMTP: it arrives through IMAP, seen by IDLE.
  await page.getByRole('button', { name: 'New message' }).click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  await compose.getByRole('combobox', { name: 'To' }).fill(me)
  await compose.getByRole('combobox', { name: 'To' }).press('Enter')
  await compose.getByLabel('Subject').fill(`Over IMAP ${mark}`)
  await compose.getByRole('textbox', { name: 'Message' }).pressSequentially('Through the connector.')
  await compose.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(row(page, `Over IMAP ${mark}`)).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'mail-imap-inbox')
  await row(page, `Over IMAP ${mark}`).click()
  const reader = page.getByRole('region', { name: 'Conversation' })
  await expect(reader.frameLocator('iframe[title="Message"]').last().getByText('Through the connector.')).toBeVisible()
  await shot(page, info, 'mail-imap-conversation')
  // Archive by its exact id: it leaves the Inbox.
  await reader.getByRole('button', { name: 'Archive' }).first().click()
  // (On a phone the list comes back by itself after archiving.)
  await expect(row(page, `Over IMAP ${mark}`)).toHaveCount(0)
  expect(policy).toEqual([])
})

test('search by meaning: on by default, indexed, found without the words', async ({ page, baseURL }, info) => {
  test.skip(!process.env.MAIL_TEST_QDRANT_URL || !process.env.E2E_LITELLM_KEY_FILE, 'search by meaning not set up for this run')
  test.setTimeout(180_000)
  const [one, two] = boxes()
  const who = unique(info, 'sam')
  await makeUser(baseURL!, who, { displayName: 'Sam Seek' })
  const mark = unique(info, 's')
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Holiday plans ${mark}`,
    text: 'We are flying to Lisbon in May and staying near the sea for a week.' }))
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Invoice ${mark}`,
    text: 'Please pay the attached invoice for the printer repair by Friday.' }))
  // Mail is found by meaning through the content index's one embedding
  // model, the admins' setting (bge-m3 with its calibrated cutoff).
  const admin = await api(baseURL!, 'admin', adminPassword())
  const before = (await admin.call('GET', '/admin/index')) as { settings: Record<string, unknown> }
  await admin.call('PUT', '/admin/index', { ...before.settings, embedModel: 'cloudflare-bge-m3', minScore: 0.43 })
  await admin.dispose()
  await connect(baseURL!, who, password, [one])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page, '/mail/settings')
  // Nobody switches anything on: mail is searched unless switched off.
  const toggle = page.getByRole('switch', { name: 'Search by meaning' })
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  await expect(page.locator('.mail-index-label.ready').first()).toBeVisible({ timeout: 150_000 })
  await shot(page, info, 'mail-meaning-settings')

  await openMail(page)
  const search = page.getByRole('searchbox', { name: 'Search mail' })
  await search.fill(`trip abroad by the ocean`)
  await search.press('Enter')
  await expect(row(page, `Holiday plans ${mark}`)).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'mail-meaning-search')
})
