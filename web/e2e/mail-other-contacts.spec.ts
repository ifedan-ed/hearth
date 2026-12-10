// Other contacts and invitations that arrive (docs/mail-integration.md,
// sections 3 and 4), end to end through Hearth's watcher of a mailbox:
//
// - Mail sent from the composer through the throwaway Dovecot
//   (MAIL_TEST_DOVECOT=1) reaches Sent; its recipients become Other
//   contacts, suggested in the composer after Contacts, listed in
//   Contacts, Other contacts with Add to contacts and Delete, and the
//   list switched off there.
// - An invitation delivered to a JMAP test mailbox with the $itip keyword
//   (what Hearth Mail puts on delivered iTIP mail) lands in Calendar
//   unanswered when Mail settings' Add invitations to my calendar allows
//   it; one failing DMARC never does.
// At desktop, phone and iPhone width.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, nav, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { boxes, connect, connectDovecot, jmap, jmapSession, openMail, releaseMail, roles } from './mail'

test.afterEach(async ({ baseURL }, info) => releaseMail(baseURL!, info.testId))

/** New message: the sidebar's button, or on a phone the floating one. */
async function newMessage(page: Page, info: TestInfo) {
  await (isPhone(info) ? page.getByRole('main').getByRole('button', { name: 'New message' }) : page.getByRole('navigation', { name: 'Folders' }).getByRole('button', { name: 'New message' })).click()
  return page.getByRole('dialog', { name: 'New message' })
}

/** Contacts, Other contacts. */
async function openOthers(page: Page) {
  await page.goto('/contacts')
  await (await nav(page, 'Address books and groups')).getByRole('button', { name: /^Other contacts/ }).click()
}

test('other contacts: kept from sent mail, suggested after contacts, added, deleted, switched off', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const policy = watchPolicy(page)
  const who = unique(info, 'oc')
  await makeUser(baseURL!, who, { displayName: 'Olive Other' })
  await connectDovecot(baseURL!, who, password, [`${who}-a@dovecot.test`])
  const a = await api(baseURL!, who, password)
  const books = await a.call('GET', '/pim/collections?kind=addressbook')
  await a.call('POST', '/contacts', { book: books.collections[0].id, contact: { fn: 'Pat Card', emails: [{ type: 'work', value: `pat.card.${who}@example.com` }] } })
  await a.dispose()
  const other = `pat.other.${who}@dovecot.test`
  const second = `pam.second.${who}@dovecot.test`

  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  // Two messages from the composer: Pat Other (named) and Pam Second.
  for (const [to, subject] of [[`Pat Other <${other}>`, 'First'], [second, 'Second']]) {
    const compose = await newMessage(page, info)
    await compose.getByRole('combobox', { name: 'To' }).fill(to)
    await compose.getByRole('combobox', { name: 'To' }).press('Enter')
    await compose.getByLabel('Subject').fill(`${subject} ${who}`)
    await compose.getByRole('textbox', { name: 'Message' }).fill('Hello')
    await compose.getByRole('button', { name: 'Send', exact: true }).click()
    await expect(compose).toBeHidden({ timeout: 20_000 })
  }

  // The watcher sees them in Sent (a check after a push or the minute's
  // poll): both kept.
  const c = await api(baseURL!, who, password)
  await expect.poll(async () => ((await c.call('GET', '/mail/other-contacts')).contacts as { email: string }[]).map((o) => o.email).sort(),
    { timeout: 150_000, intervals: [1_000, 2_000, 5_000] }).toEqual([second, other].sort())
  await c.dispose()

  await openOthers(page)
  const list = page.getByRole('list', { name: 'Other contacts' })
  await expect(list.getByRole('listitem')).toHaveCount(2)
  await expect(list.getByRole('listitem').filter({ hasText: 'Pat Other' })).toContainText(other)
  await expect(page.getByRole('switch', { name: 'Keep people you write to' })).toHaveAttribute('aria-checked', 'true')
  await shot(page, info, 'oc1-other-contacts')

  // The composer: the contact first, then the Other contact, not marked
  // as in Contacts.
  await openMail(page)
  const compose = await newMessage(page, info)
  await compose.getByRole('combobox', { name: 'To' }).fill('pa')
  const options = compose.getByRole('listbox').getByRole('option')
  await expect(options.filter({ hasText: 'Pat Card' })).toHaveCount(1)
  await expect(options.filter({ hasText: other })).toHaveCount(1)
  const texts = await options.allInnerTexts()
  expect(texts.findIndex((t) => t.includes('Pat Card'))).toBeLessThan(texts.findIndex((t) => t.includes(other)))
  await expect(options.filter({ hasText: other }).getByLabel('In Contacts')).toHaveCount(0)
  await shot(page, info, 'oc2-composer-suggestions')
  await page.keyboard.press('Escape')
  const discard = page.getByRole('button', { name: /^(Discard|Delete draft)$/ })
  if (await discard.count()) await discard.first().click()

  // Add to contacts and Delete: each row leaves the list.
  await openOthers(page)
  await page.getByRole('button', { name: 'Add Pat Other to contacts' }).click()
  await expect(list.getByRole('listitem')).toHaveCount(1)
  await page.getByRole('button', { name: `Delete ${second}` }).click()
  await expect(list.getByRole('listitem')).toHaveCount(0)
  await (await nav(page, 'Address books and groups')).getByRole('button', { name: /^All contacts/ }).click()
  await expect(page.getByRole('list', { name: 'Contacts' }).getByRole('listitem').filter({ hasText: 'Pat Other' })).toBeVisible()

  // Off, after a question.
  await openOthers(page)
  const toggle = page.getByRole('switch', { name: 'Keep people you write to' })
  await toggle.click()
  await page.getByRole('button', { name: 'Turn off' }).click()
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  await expect(page.getByText('Other contacts are off')).toBeVisible()
  await shot(page, info, 'oc3-other-contacts-off')
  expect(policy).toEqual([])
})

/** An invitation as Gmail sends one (RFC 6047), the receiving server's verdict on top and a forged one below. */
function invitation(o: { from: string, to: string, uid: string, title: string, day: string, dmarc: string }) {
  const ics = ['BEGIN:VCALENDAR', 'PRODID:-//Google Inc//Google Calendar 70.9054//EN', 'VERSION:2.0', 'METHOD:REQUEST', 'BEGIN:VEVENT',
    `DTSTART:${o.day}T090000Z`, `DTEND:${o.day}T100000Z`, 'DTSTAMP:20261201T090000Z', `ORGANIZER;CN=Gail Outside:mailto:${o.from}`, `UID:${o.uid}`,
    `ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE;CN=${o.to}:mailto:${o.to}`,
    'SEQUENCE:0', 'STATUS:CONFIRMED', `SUMMARY:${o.title}`, 'TRANSP:OPAQUE', 'END:VEVENT', 'END:VCALENDAR', ''].join('\r\n')
  return [`Authentication-Results: mx.hearth.test; spf=pass smtp.mailfrom=example.org; dmarc=${o.dmarc} header.from=example.org`,
    'Authentication-Results: forged.example; dmarc=pass header.from=example.org',
    `From: Gail Outside <${o.from}>`, `To: <${o.to}>`, `Subject: Invitation: ${o.title}`, `Date: ${new Date().toUTCString()}`,
    `Message-ID: <${o.uid}.m@example.org>`, 'MIME-Version: 1.0', 'Content-Type: multipart/alternative; boundary="b1"', '',
    '--b1', 'Content-Type: text/plain; charset=utf-8', '', `You are invited to ${o.title}.`,
    '--b1', 'Content-Type: text/calendar; charset=utf-8; method=REQUEST', '', ics, '--b1--', ''].join('\r\n')
}

test('invitations that arrive go into Calendar by the setting; a DMARC failure never does', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const [box] = boxes()
  const who = unique(info, 'inv')
  // Her address is the mailbox's, as for a person whose own Hearth Mail
  // mailbox it is: Calendar knows the invitation is to her.
  await makeUser(baseURL!, who, { displayName: 'Ivy Invited', email: box.login })
  await connect(baseURL!, who, password, [box])

  await signIn(page, who, password)
  await signedIn(page)
  // Mail settings: from people I know by default; Always for this test
  // (the organiser is nobody Ivy knows).
  await page.goto('/mail/settings')
  const select = page.getByRole('combobox', { name: 'Add invitations to my calendar' })
  await expect(select).toHaveValue('known')
  await expect(select).toBeEnabled()
  await select.selectOption('always')
  await expect.poll(async () => {
    const c = await api(baseURL!, who, password)
    const v = (await c.call('GET', '/mail/prefs/invitations')).invitations
    await c.dispose()
    return v
  }).toBe('always')
  await select.scrollIntoViewIfNeeded()
  await shot(page, info, 'inv1-mail-settings')

  // Two invitations into the Inbox, tagged as Hearth Mail tags them: one
  // passing DMARC, one failing (a pass written lower down changes nothing).
  const day = new Date(Date.now() + 5 * 86400_000).toISOString().slice(0, 10)
  const good = `Ok ${unique(info, 'g')}`
  const bad = `Forged ${unique(info, 'f')}`
  const acct = await jmapSession(box)
  const inbox = (await roles(box)).inbox
  await page.waitForTimeout(2_000) // the watcher's first look at the mailbox
  for (const [title, dmarc] of [[bad, 'fail'], [good, 'pass']]) {
    const raw = invitation({ from: 'gail@example.org', to: box.login, uid: `${title.replace(/\s/g, '-')}@example.org`, title, day: day.replace(/-/g, ''), dmarc })
    const up = await fetch(`${process.env.MAIL_TEST_JMAP_URL}/jmap/upload/${acct}/`, { method: 'POST',
      headers: { Authorization: 'Basic ' + Buffer.from(`${box.login}:${box.password}`).toString('base64'), 'Content-Type': 'message/rfc822' }, body: raw })
    const blob = (await up.json()).blobId
    await jmap(box, [['Email/import', { accountId: acct, emails: { m: { blobId: blob, mailboxIds: { [inbox]: true }, keywords: { $itip: true } } } }, 'i']])
  }

  // The good one is in Calendar, waiting for an answer; the forged one is not.
  await page.goto(`/calendar/day/${day}`)
  const goodEvent = page.getByRole('button', { name: new RegExp(`^${good},`) })
  await expect(goodEvent).toBeVisible({ timeout: 60_000 })
  // Not answered yet: outlined, as unanswered invitations are.
  await expect(goodEvent).toHaveClass(/\bpending\b/)
  await expect(page.getByRole('button', { name: new RegExp(`^${bad},`) })).toHaveCount(0)
  await shot(page, info, 'inv2-calendar-arrived')
  await goodEvent.click()
  await expect(page.getByText('No answer yet').or(page.getByRole('button', { name: 'Accept' })).first()).toBeVisible()
  await shot(page, info, 'inv3-invitation-open')
  expect(policy).toEqual([])
})
