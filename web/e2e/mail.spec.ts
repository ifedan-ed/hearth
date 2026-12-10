// Mail, end to end, against a real Hearth and a throwaway JMAP server
// (Hearth Mail) with three test mailboxes. Every screen at desktop and phone
// width, with screenshots.
import { expect, test } from '@playwright/test'
import { api, expectInside, isPhone, makeUser, nav, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { boxes, connect, deliver, following, jmap, jmapBase, jmapSession, message, needMail, openMail, putFile, releaseMail, row } from './mail'

test.afterEach(async ({ baseURL }, info) => releaseMail(baseURL!, info.testId))

test('add a mailbox, read, reply with undo, new mail live', async ({ page, baseURL }, info) => {
  const [one, two] = boxes()
  const policy = watchPolicy(page)
  const who = unique(info, 'mia')
  await makeUser(baseURL!, who, { displayName: 'Mia Mail' })
  following(who)
  const mark = unique(info, 'm')
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Welcome ${mark}`,
    text: 'Hello there.\n\nThe plan is ready.\n\n-- \nTest Two\nHead of Planning | Example Ltd\n+44 20 7946 0000\nhttps://example.org' }))

  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/mail')
  await expect(page.getByRole('heading', { name: 'Add a mailbox' })).toBeVisible()
  await shot(page, info, 'mail-connect')
  await page.getByLabel('Email address or server').fill(jmapBase())
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByRole('link', { name: /Sign in with/ })).toBeVisible()
  await page.getByLabel('User name').fill(one.login)
  await page.getByLabel('Password or app password').fill(one.password)
  await shot(page, info, 'mail-add-account')
  await page.getByRole('button', { name: 'Add mailbox' }).click()
  await expect(row(page, `Welcome ${mark}`)).toBeVisible()

  // The inbox draws from the page itself on a reload: no request first.
  await page.reload()
  await expect(row(page, `Welcome ${mark}`)).toBeVisible()
  const usable = await page.evaluate(() => performance.getEntriesByName('hearth-usable')[0]?.startTime ?? -1)
  console.log(`mail inbox usable ${Math.round(usable)} ms after navigation (${info.project.name})`)
  await shot(page, info, 'mail-inbox')

  await row(page, `Welcome ${mark}`).click()
  const reader = page.getByRole('region', { name: 'Conversation' })
  await expect(reader.getByRole('heading', { name: `Welcome ${mark}` })).toBeVisible()
  await expect(reader.frameLocator('iframe[title="Message"]').getByText('The plan is ready.')).toBeVisible()
  await expect(reader.getByRole('button', { name: 'Contact details' })).toBeVisible()
  await shot(page, info, 'mail-conversation')

  // Contact details from the signature, into Hearth Contacts.
  await reader.getByRole('button', { name: 'Contact details' }).click()
  const dialog = page.getByRole('dialog', { name: 'Save contact' })
  await expect(dialog.getByLabel('Phone')).toHaveValue('+44 20 7946 0000')
  await expect(dialog.getByLabel('Company')).toHaveValue('Example Ltd')
  await shot(page, info, 'mail-contact-dialog')
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved to Contacts')).toBeVisible()

  // Reply, with five seconds to take it back; then really send.
  await reader.getByRole('button', { name: 'Reply', exact: true }).last().click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  await expect(compose.getByTitle(`Test Two <${two.login}>`)).toBeVisible()
  await compose.getByRole('textbox', { name: 'Message' }).pressSequentially('Thanks, looks good.')
  await shot(page, info, 'mail-reply')
  await compose.getByRole('button', { name: 'Send', exact: true }).click()
  await page.getByRole('button', { name: 'Undo' }).click()
  await expect(compose).toBeVisible()
  await compose.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.locator('.mail-toast').getByText('Sent', { exact: true })).toBeVisible({ timeout: 15_000 })

  // New mail arrives by itself: the server's watcher tells the tab.
  if (isPhone(info)) await page.getByRole('button', { name: 'Back' }).click()
  await deliver(one, message({ from: two.login, to: one.login, subject: `Live ${mark}`, text: 'Arrives on its own.' }))
  await expect(row(page, `Live ${mark}`)).toBeVisible({ timeout: 15_000 })
  await shot(page, info, 'mail-live')
  expect(policy).toEqual([])
})

test('two mailboxes: combined inbox, search, the top bar, the person card', async ({ page, baseURL }, info) => {
  const [one, two, three] = boxes()
  const policy = watchPolicy(page)
  const who = unique(info, 'max')
  await makeUser(baseURL!, who, { displayName: 'Max Two' })
  await connect(baseURL!, who, password, [one, three])
  const mark = unique(info, 'c')
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Budget ${mark}`, text: 'The quarterly budget is attached in spirit.' }))
  await deliver(three, message({ from: two.login, fromName: 'Test Two', to: three.login, subject: `Budget follow-up ${mark}`, text: 'More on the budget.' }))
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  if (isPhone(info)) await nav(page, 'Folders')
  await page.getByRole('button', { name: 'All mailboxes' }).click()
  await expect(row(page, `Budget ${mark}`)).toBeVisible()
  await expect(row(page, `Budget follow-up ${mark}`)).toBeVisible()
  await shot(page, info, 'mail-all-inboxes')
  if (isPhone(info)) {
    await nav(page, 'Folders')
    await page.waitForTimeout(300) // the navigation slides in
    await shot(page, info, 'mail-folders-drawer')
    await page.keyboard.press('Escape')
  }

  // The mail screen's search covers every mailbox from All mailboxes.
  await page.getByLabel('Search mail').fill(mark)
  await page.getByLabel('Search mail').press('Enter')
  await expect(page.getByRole('heading', { name: 'Search' })).toBeVisible()
  await expect(row(page, `Budget ${mark}`)).toBeVisible()
  await expect(row(page, `Budget follow-up ${mark}`)).toBeVisible()
  await shot(page, info, 'mail-search')

  // Hearth's own search box finds mail too, and opens it in Mail.
  if (isPhone(info)) await page.getByRole('button', { name: 'Search', exact: true }).click()
  await page.getByRole('combobox', { name: 'Search' }).fill(`follow-up ${mark}`)
  const hit = page.getByRole('listbox', { name: 'Search results' }).getByRole('option').filter({ hasText: `Budget follow-up ${mark}` })
  await expect(hit).toBeVisible()
  await shot(page, info, 'mail-topbar-search')
  await hit.click()
  const reader = page.getByRole('region', { name: 'Conversation' })
  await expect(reader.getByRole('heading', { name: `Budget follow-up ${mark}` })).toBeVisible()

  // The sender's person card: Send mail opens Hearth's composer to them.
  await reader.locator('.mail-card-name').first().hover()
  const card = page.getByRole('tooltip')
  await expect(card.getByRole('link', { name: /Send mail/ })).toBeVisible()
  await shot(page, info, 'mail-person-card')
  await card.getByRole('link', { name: /Send mail/ }).click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  await expect(compose.getByTitle(new RegExp(two.login))).toBeVisible()
  await expect(compose.getByLabel('From', { exact: true })).toBeVisible()
  await shot(page, info, 'mail-compose-from')
  await compose.getByRole('button', { name: 'Discard' }).click()
  expect(policy).toEqual([])
})

test('compose: a file from Files, a share link, send later and cancel, snooze and unsnooze', async ({ page, baseURL }, info) => {
  const [one, two] = boxes()
  const policy = watchPolicy(page)
  const who = unique(info, 'kit')
  await makeUser(baseURL!, who, { displayName: 'Kit Compose' })
  await connect(baseURL!, who, password, [one])
  const files = await api(baseURL!, who, password)
  await files.call('POST', '/files/folder', { path: '/Reports' })
  await files.dispose()
  await putFile(baseURL!, who, password, '/Reports/q3.txt', 'Quarter three.')
  const mark = unique(info, 's')
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Snooze me ${mark}`, text: 'Later.' }))

  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await page.getByRole('button', { name: 'New message' }).click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  await compose.getByRole('combobox', { name: 'To' }).fill(two.login)
  await compose.getByRole('combobox', { name: 'To' }).press('Enter')
  await compose.getByLabel('Subject').fill(`Report ${mark}`)
  await compose.getByRole('textbox', { name: 'Message' }).pressSequentially('Here it is.')
  await compose.getByRole('button', { name: 'Attach from Files' }).click()
  const picker = page.getByRole('dialog', { name: 'Attach from Files' })
  await picker.getByRole('button', { name: 'Reports' }).click()
  await picker.getByRole('option', { name: /q3\.txt/ }).click()
  await shot(page, info, 'mail-file-picker')
  await picker.getByRole('button', { name: 'Attach' }).click()
  await expect(compose.locator('.mail-attach.ready')).toHaveCount(1)
  await compose.getByRole('button', { name: 'Attach from Files' }).click()
  await picker.getByRole('button', { name: 'Reports' }).click()
  await picker.getByRole('option', { name: /q3\.txt/ }).click()
  await picker.getByRole('button', { name: 'Send as links' }).click()
  await expect(compose.locator('.mail-attach.ready')).toHaveCount(2)
  await shot(page, info, 'mail-compose-attachments')

  // Send later, then take it back from the toast.
  await compose.getByRole('button', { name: 'Send later' }).click()
  const when = page.getByRole('dialog', { name: 'Send later' })
  await shot(page, info, 'mail-send-later')
  await when.getByRole('button', { name: /Tomorrow morning/ }).click()
  await expect(page.getByText(/Scheduled for/)).toBeVisible({ timeout: 15_000 })
  await page.getByRole('button', { name: 'Undo' }).click()
  await expect(compose).toBeVisible({ timeout: 15_000 })
  await compose.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.locator('.mail-toast').getByText('Sent', { exact: true })).toBeVisible({ timeout: 15_000 })
  await expect.poll(async () => {
    const r = await jmap(two, [['Email/query', { accountId: (await jmapSession(two)), filter: { subject: `Report ${mark}` } }, 'q']])
    return r.q.ids.length
  }, { timeout: 15_000 }).toBe(1)

  // Snooze a conversation, see it in Snoozed, bring it back.
  await row(page, `Snooze me ${mark}`).click()
  await page.getByRole('button', { name: 'Snooze', exact: true }).click()
  const snooze = page.getByRole('dialog', { name: 'Snooze until' })
  await shot(page, info, 'mail-snooze')
  await snooze.getByRole('button', { name: /Tomorrow/ }).click()
  await expect(page.getByText(/Snoozed until/).first()).toBeVisible()
  await expect(row(page, `Snooze me ${mark}`)).toHaveCount(0)
  if (isPhone(info)) await nav(page, 'Folders')
  await page.getByRole('button', { name: 'Snoozed' }).click()
  await row(page, `Snooze me ${mark}`).click()
  const reader = page.getByRole('region', { name: 'Conversation' })
  await expect(reader.getByText(/Snoozed until/)).toBeVisible()
  await shot(page, info, 'mail-snoozed')
  await reader.getByRole('button', { name: 'Unsnooze' }).click()
  if (isPhone(info)) {
    await page.getByRole('button', { name: 'Back' }).click()
    await nav(page, 'Folders')
  }
  await page.getByRole('button', { name: 'Inbox' }).click()
  await expect(row(page, `Snooze me ${mark}`)).toBeVisible({ timeout: 15_000 })
  expect(policy).toEqual([])
})

test('an invitation into Hearth Calendar, Add to calendar', async ({ page, baseURL }, info) => {
  const [first, two, third] = boxes()
  const one = isPhone(info) ? third : first
  const policy = watchPolicy(page)
  const who = unique(info, 'ivy')
  // Her Hearth address is her mailbox's, as Maintainer's is his. An address
  // belongs to one person: the other projects' runs of this test free it
  // when they end (releaseMail).
  await makeUser(baseURL!, who, { displayName: 'Ivy Invite', email: one.login })
  await connect(baseURL!, who, password, [one])
  const mark = unique(info, 'i')
  const uid = `${mark}@example.org`
  const ics = ['BEGIN:VCALENDAR', 'VERSION:2.0', 'PRODID:-//Test//EN', 'METHOD:REQUEST', 'BEGIN:VEVENT', `UID:${uid}`, 'DTSTAMP:20261120T090000Z',
    'DTSTART:20270212T100000Z', 'DTEND:20270212T110000Z', `SUMMARY:Planning ${mark}`, 'LOCATION:https://meet.jit.si/hearth-plan', 'SEQUENCE:0',
    `ORGANIZER;CN=Test Two:mailto:${two.login}`, `ATTENDEE;CN=Test One;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:${one.login}`, 'END:VEVENT', 'END:VCALENDAR'].join('\r\n')
  const raw = [`From: "Test Two" <${two.login}>`, `To: <${one.login}>`, `Subject: Invitation: Planning ${mark}`, `Date: ${new Date().toUTCString()}`,
    `Message-ID: <${mark}.inv@example.org>`, 'MIME-Version: 1.0', 'Content-Type: multipart/mixed; boundary="mx"', '',
    '--mx', 'Content-Type: multipart/alternative; boundary="al"', '', '--al', 'Content-Type: text/plain; charset=utf-8', '', 'Planning on 12 February.',
    '--al', 'Content-Type: text/calendar; charset=utf-8; method=REQUEST', '', ics, '--al--',
    '--mx', 'Content-Type: application/ics; name="invite.ics"', 'Content-Disposition: attachment; filename="invite.ics"', '', ics, '--mx--', ''].join('\n')
  await deliver(one, raw)
  // A message mentioning a time: offered as "Add to calendar".
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Dinner ${mark}`, text: 'Shall we meet on 14 December 2027 at 19:30 at the usual place?' }))

  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await row(page, `Invitation: Planning ${mark}`).click()
  const reader = page.getByRole('region', { name: 'Conversation' })
  const card = reader.getByRole('region', { name: 'Invitation' })
  await expect(card.getByText(`Planning ${mark}`)).toBeVisible()
  await expect(card.getByRole('link', { name: 'Join' })).toBeVisible()
  await shot(page, info, 'mail-invitation')
  await card.getByRole('button', { name: 'Accept' }).click()
  await expect(page.getByText(new RegExp(`Accepted · sent to ${two.login}`))).toBeVisible({ timeout: 15_000 })
  await expect(card.getByRole('button', { name: 'Accept' })).toHaveAttribute('aria-pressed', 'true')
  await shot(page, info, 'mail-invitation-accepted')
  // The event is in Hearth Calendar, accepted.
  const ev = await page.evaluate(async () => (await fetch('/api/v1/pim/events?from=2027-02-12T00:00:00Z&to=2027-02-13T00:00:00Z')).json())
  expect(ev.events.map((e: { title: string, myPartStat?: string }) => [e.title, e.myPartStat])).toContainEqual([`Planning ${mark}`, 'ACCEPTED'])

  if (isPhone(info)) await page.getByRole('button', { name: 'Back' }).click()
  await row(page, `Dinner ${mark}`).click()
  await reader.getByRole('button', { name: 'Add to calendar' }).click()
  const add = page.getByRole('dialog', { name: 'Add to calendar' })
  await expect(add.getByLabel('Starts')).toHaveValue('2027-12-14T19:30')
  // Every field inside the dialog (Ends once ran past its right edge).
  await expectInside(add)
  await shot(page, info, 'mail-add-to-calendar')
  await add.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText(/Added to/)).toBeVisible()
  // Saved: the suggestion now says so and opens the calendar at that day.
  await expect(reader.getByRole('link', { name: 'In your calendar' })).toHaveAttribute('href', '/calendar/day/2027-12-14')
  await expect(reader.getByRole('button', { name: 'Add to calendar' })).toHaveCount(0)
  const din = await page.evaluate(async () => (await fetch('/api/v1/pim/events?from=2027-12-14T00:00:00Z&to=2027-12-16T00:00:00Z')).json())
  expect(din.events.map((e: { title: string }) => e.title)).toContain(`Dinner ${mark}`)
  expect(policy).toEqual([])
})

test('suggestions: a meeting link to join, a deadline as a task, found again once saved', async ({ page, baseURL }, info) => {
  const [first, two, third] = boxes()
  const one = isPhone(info) ? third : first
  const policy = watchPolicy(page)
  const who = unique(info, 'dee')
  await makeUser(baseURL!, who, { displayName: 'Dee Deadline' })
  await connect(baseURL!, who, password, [one])
  const mark = unique(info, 'h')
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Design review ${mark}`,
    text: 'Can we do the design review on 9 March 2028 at 15:00? Join at https://meet.google.com/abc-defg-hij please.' }))
  await deliver(one, message({ from: two.login, fromName: 'Shop', to: one.login, subject: `Your voucher ${mark}`, text: 'Your voucher expires on 20 March 2028 at 17:00.' }))
  // The same meeting already in the calendar, saved by hand with another title.
  const a = await api(baseURL!, who, password)
  const cal = ((await a.call('GET', '/pim/collections')).collections as { id: number, kind: string }[]).find((c) => c.kind === 'calendar')!.id
  await a.call('POST', `/pim/calendars/${cal}/events`, { title: 'Design review with Test', start: '2028-03-09T15:00:00', end: '2028-03-09T16:00:00', timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone })
  await a.dispose()

  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  const reader = page.getByRole('region', { name: 'Conversation' })
  await row(page, `Design review ${mark}`).click()
  await expect(reader.getByRole('link', { name: 'Join' })).toHaveAttribute('href', 'https://meet.google.com/abc-defg-hij')
  await expect(reader.getByRole('link', { name: 'In your calendar' })).toHaveAttribute('href', '/calendar/day/2028-03-09')
  await expect(reader.getByRole('button', { name: 'Add to calendar' })).toHaveCount(0)
  await shot(page, info, 'mail-hint-in-calendar')

  if (isPhone(info)) await page.getByRole('button', { name: 'Back' }).click()
  await row(page, `Your voucher ${mark}`).click()
  await expect(reader.getByText(/^Due /)).toBeVisible()
  await reader.getByRole('button', { name: 'Remind me' }).click()
  const dlg = page.getByRole('dialog', { name: 'Remind me' })
  await expect(dlg.getByRole('radio', { name: 'Task' })).toBeChecked()
  await expect(dlg.getByLabel('Due')).toHaveValue('2028-03-20T17:00')
  await expectInside(dlg)
  await shot(page, info, 'mail-hint-deadline')
  await dlg.getByRole('radio', { name: 'Reminder' }).check()
  await expect(dlg.getByLabel('When')).toBeVisible()
  await expectInside(dlg)
  await dlg.getByRole('radio', { name: 'Task' }).check()
  await dlg.getByRole('button', { name: 'Save' }).click()
  await expect(reader.getByRole('link', { name: 'In your tasks' })).toBeVisible()
  const tasks = await page.evaluate(async () => (await fetch('/api/v1/tasks')).json())
  const t = (tasks.tasks as { summary: string, due: string }[]).find((x) => x.summary === `Your voucher ${mark}`)
  expect(t?.due).toBeTruthy()
  expect(policy).toEqual([])
})

test("the reader's menus show whole: Move to, More", async ({ page, baseURL }, info) => {
  const [first, two, third] = boxes()
  const one = isPhone(info) ? third : first
  const who = unique(info, 'mo')
  await makeUser(baseURL!, who, { displayName: 'Mo Menus' })
  await connect(baseURL!, who, password, [one])
  const mark = unique(info, 'm')
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Menus ${mark}`, text: 'Where should this go?' }))
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await row(page, `Menus ${mark}`).click()
  // The toolbar scrolls sideways on narrow screens; a menu inside it was
  // clipped to the toolbar's height and never seen.
  await page.getByRole('button', { name: 'Move to' }).click()
  const menu = page.getByRole('menu')
  await expect(menu.getByRole('menuitem', { name: 'Archive' })).toBeVisible()
  const m = (await menu.boundingBox())!
  const vp = page.viewportSize()!
  expect(m.height).toBeGreaterThan(80)
  expect(m.x).toBeGreaterThanOrEqual(0)
  expect(m.x + m.width).toBeLessThanOrEqual(vp.width)
  expect(m.y + m.height).toBeLessThanOrEqual(vp.height)
  await shot(page, info, 'mail-move-menu')
  // Escape closes the menu only, not the conversation behind it.
  await page.keyboard.press('Escape')
  await expect(menu).toBeHidden()
  await expect(page.getByRole('button', { name: 'Move to' })).toBeVisible()
  await page.getByRole('region', { name: 'Conversation' }).getByRole('button', { name: 'More' }).last().click()
  await expect(page.getByRole('menuitem', { name: 'Forward' })).toBeVisible()
  const more = (await page.getByRole('menu').boundingBox())!
  expect(more.x + more.width).toBeLessThanOrEqual(vp.width)
})

test('settings: mailboxes, notifications, out of office, rules and blocking', async ({ page, baseURL }, info) => {
  const [, , three] = boxes()
  const policy = watchPolicy(page)
  const who = unique(info, 'set')
  await makeUser(baseURL!, who, { displayName: 'Seth Settings' })
  await connect(baseURL!, who, password, [three])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page, '/mail/settings')
  await expect(page.getByRole('heading', { name: 'Mail settings' })).toBeVisible()
  await expect(page.locator('.mail-settings').getByText(three.login).first()).toBeVisible()
  await shot(page, info, 'mail-settings')

  await page.getByRole('link', { name: 'Out of office' }).click()
  await page.getByRole('switch', { name: 'Out of office' }).click()
  await page.getByLabel('Subject').fill('Away')
  await page.getByLabel('Message').fill('Back on Monday.')
  await shot(page, info, 'mail-vacation')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Out of office is on')).toBeVisible({ timeout: 15_000 })

  const mark = unique(info, 'r')
  await page.getByRole('link', { name: 'Rules' }).click()
  await page.getByLabel('Contains').fill(`news-${mark}`)
  await page.getByLabel('Move to').selectOption({ label: 'Archive' })
  await page.getByRole('button', { name: 'Add rule' }).click()
  await expect(page.getByText(`From contains “news-${mark}”`)).toBeVisible({ timeout: 15_000 })
  await shot(page, info, 'mail-rules')
  // Turned off again: the test mailbox goes back to how it was.
  await page.getByRole('button', { name: 'Remove rule' }).first().click()
  await expect(page.getByText('Rule removed')).toBeVisible({ timeout: 15_000 })
  await page.getByRole('button', { name: 'Back' }).click()
  await page.getByRole('link', { name: 'Out of office' }).click()
  await page.getByRole('switch', { name: 'Out of office' }).click()
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Out of office is off')).toBeVisible({ timeout: 15_000 })

  await page.getByRole('link', { name: 'Add a mailbox' }).click()
  await expect(page.getByLabel('Email address or server')).toBeVisible()
  await shot(page, info, 'mail-settings-add')
  expect(policy).toEqual([])
})

test('sign in to a mailbox with the mail server\'s own page', async ({ page, baseURL, browserName }, info) => {
  // Playwright's WebKit driver, not Hearth: the way back from the mail
  // server's page to Hearth is a cross-origin navigation into pages that
  // send Cross-Origin-Opener-Policy, which WebKit runs in a new process,
  // and the driver's bookkeeping of that swap fails with a bare
  // "Assertion error" (playwright-core 1.65.1, its provisional-page
  // asserts), whatever the test waits on. The mailbox is added by then:
  // the traces show the callback's 302 to /mail?account=N (2026-12-05,
  // desktop-webkit and iphone-webkit, Hearth Mail and Inbuxa alike).
  // webkit-coop-redirect.spec reproduces the driver fault with no Hearth
  // and turns red when a Playwright upgrade mends it.
  test.skip(browserName === 'webkit', 'Playwright\'s WebKit driver fails the cross-origin process swap back to Hearth')
  const [, , three] = boxes()
  needMail(!process.env.MAIL_TEST_OAUTH_CLIENT, 'no OAuth client on the test server')
  // The mail server accepts only the redirect it registered, so it must be
  // this server's callback (scripts/mail-server.sh with the same E2E_PORT);
  // otherwise its page answers only "Temporary server failure".
  const callback = `${baseURL}/api/v1/mail/oauth/callback`
  expect((process.env.MAIL_TEST_REDIRECTS ?? '').split(/\s+/), `start the mail server with E2E_PORT=${new URL(baseURL!).port}`).toContain(callback)
  const who = unique(info, 'oak')
  await makeUser(baseURL!, who, { displayName: 'Oak OAuth' })
  following(who)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/mail')
  await page.getByLabel('Email address or server').fill(jmapBase())
  await page.getByRole('button', { name: 'Continue' }).click()
  await page.getByRole('link', { name: /Sign in with/ }).click()
  // The mail server's own sign-in page (Hearth Mail's).
  await page.waitForURL((u) => u.toString().startsWith(jmapBase()))
  await shot(page, info, 'mail-oauth-server-page')
  await page.locator('input[type=email], input[name=username], input[autocomplete=username], input[type=text]').first().fill(three.login)
  await page.locator('input[type=password]').first().fill(three.password)
  await page.locator('button[type=submit]').first().click()
  // Some servers ask to confirm the app's access; Hearth Mail goes straight
  // back to Hearth. Whichever comes is waited for, then answered.
  const allow = page.getByRole('button', { name: /allow|authori[sz]e|accept|grant/i })
  const folders = page.getByRole('navigation', { name: 'Folders', exact: true, includeHidden: true })
  await expect(folders.or(allow).first()).toBeAttached({ timeout: 15_000 })
  if (await allow.count()) await allow.first().click()
  await page.waitForURL(/\/mail/, { timeout: 15_000 })
  await expect(folders.getByText(three.login)).toBeAttached({ timeout: 15_000 })
  await expect(page.getByRole('region', { name: 'Messages' })).toBeVisible()
  await shot(page, info, 'mail-oauth-done')
})

test('dark: the inbox, a designed newsletter and a plain message', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const [one, two] = boxes()
  const who = unique(info, 'dee')
  await makeUser(baseURL!, who, { displayName: 'Dee Dark' })
  await connect(baseURL!, who, password, [one])
  const mark = unique(info, 'd')
  // The remote picture points at a closed port that browsers allow (port 9,
  // used before, is one Chromium refuses as unsafe without a request), so
  // Show images makes a real request that fails as a dead tracker would.
  await deliver(one, message({ from: two.login, fromName: 'Newsletter', to: one.login, subject: `Weekly ${mark}`, text: 'Weekly news',
    html: '<table width="100%" bgcolor="#f4f4f4"><tr><td><h1 style="color:#123">Weekly news</h1><p>Read <a href="https://example.org">more</a>.</p><img src="http://127.0.0.1:65535/pixel.gif" alt=""></td></tr></table>',
    headers: { 'List-Unsubscribe': '<https://example.org/unsub>', 'List-Unsubscribe-Post': 'List-Unsubscribe=One-Click' } }))
  await page.emulateMedia({ colorScheme: 'dark' })
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await row(page, `Weekly ${mark}`).click()
  const reader = page.getByRole('region', { name: 'Conversation' })
  const heading = reader.frameLocator('iframe[title="Message"]').getByRole('heading', { name: 'Weekly news' })
  await expect(heading).toBeVisible()
  // The newsletter's own inline style applies inside the frame, and making
  // it cost no policy complaint in Hearth's page (Safari's engine checks a
  // style attribute wherever it is parsed: core/html.ts, HELD_STYLE).
  await expect(heading).toHaveCSS('color', 'rgb(17, 34, 51)')
  await expect(reader.getByText('Images hidden')).toBeVisible()
  await expect(reader.getByRole('button', { name: 'Unsubscribe' })).toBeVisible()
  await shot(page, info, 'mail-dark-newsletter')
  await reader.getByRole('button', { name: 'Show' }).click()
  await expect(reader.getByText('Images hidden')).toHaveCount(0)
  if (isPhone(info)) await page.getByRole('button', { name: 'Back' }).click()
  await expect(row(page, `Weekly ${mark}`)).toBeVisible()
  await shot(page, info, 'mail-dark-inbox')
  expect(policy).toEqual([])
})

test('new mail on another screen: a desktop notification; shortcuts, similar, print, block', async ({ page, context, baseURL }, info) => {
  const [one, two] = boxes()
  const policy = watchPolicy(page)
  const who = unique(info, 'nia')
  await makeUser(baseURL!, who, { displayName: 'Nia Notify' })
  await connect(baseURL!, who, password, [one])
  await context.grantPermissions(['notifications'])
  // Notifications are recorded rather than shown.
  await page.addInitScript(() => {
    const seen: string[] = []
    ;(window as unknown as { __notes: string[] }).__notes = seen
    class Fake { onclick: (() => void) | null = null; constructor(title: string, o?: { body?: string; requireInteraction?: boolean }) { seen.push(`${title}|${o?.body ?? ''}|stays ${o?.requireInteraction === true}`) } close() { seen.push('closed') } static permission = 'granted'; static requestPermission = async () => 'granted' }
    ;(window as unknown as { Notification: unknown }).Notification = Fake
  })
  const mark = unique(info, 'n')
  // A message already waiting: the unread count in the tab title shows
  // once the server follows the mailbox, so the test knows the watcher
  // is there before the mail it must announce arrives (no fixed pause).
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Waiting ${mark}`, text: 'Already here.' }))
  await signIn(page, who, password)
  await signedIn(page)
  // On Files, not Mail: Hearth's event stream brings the news anyway.
  await page.goto('/files')
  await expect(page).toHaveTitle(/^\(\d+\+?\) /, { timeout: 15_000 })
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Ping ${mark}`, text: 'Are you there?' }))
  await expect.poll(() => page.evaluate(() => (window as unknown as { __notes: string[] }).__notes.join('\n')), { timeout: 15_000 }).toContain(`Ping ${mark}`)
  // It asks to stay until pressed or dismissed (a browser's own few
  // seconds were too short to read it), and Hearth does not close it.
  expect(await page.evaluate(() => (window as unknown as { __notes: string[] }).__notes.join('\n'))).toContain('|stays true')
  expect(await page.evaluate(() => (window as unknown as { __notes: string[] }).__notes.includes('closed'))).toBe(false)
  // The unread count is on Mail's tile in the launcher.
  await page.getByRole('button', { name: 'Apps', exact: true }).click()
  await expect(page.getByRole('link', { name: /^Mail, \d+ unread$/ })).toBeVisible()
  await shot(page, info, 'mail-unread-topbar')

  await openMail(page)
  await page.keyboard.press('?')
  await expect(page.getByRole('dialog', { name: 'Keyboard shortcuts' })).toBeVisible()
  await shot(page, info, 'mail-shortcuts')
  await page.keyboard.press('Escape')

  await row(page, `Ping ${mark}`).click()
  const reader = page.getByRole('region', { name: 'Conversation' })
  await reader.getByRole('button', { name: 'More' }).click()
  await shot(page, info, 'mail-message-menu')
  await page.getByRole('menuitem', { name: 'Print' }).click()
  await expect(page.locator('#mail-print')).toBeAttached()
  await reader.getByRole('button', { name: 'More' }).click()
  await page.getByRole('menuitem', { name: 'Similar messages' }).click()
  await expect(page.getByRole('heading', { name: 'Similar messages' })).toBeVisible()
  await shot(page, info, 'mail-similar')
  expect(policy).toEqual([])
})
