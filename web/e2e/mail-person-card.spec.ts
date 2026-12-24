// The person card in Mail (web/src/screens/mail/Person.tsx) and Other
// contacts from mail sent in the past (internal/mailapp senthistory.go),
// against a throwaway JMAP mailbox, at desktop, phone and iPhone width:
//
// - A name in the reader opens the person's card from every header (From,
//   To, Cc, Bcc, Reply-To) and from a folded message of the thread, by
//   pointer and by keyboard: the address as text, Copy address, New
//   message, Add to contacts (then Open contact) and Search mail.
// - A recipient chip in the composer opens the address with Copy address.
// - Someone written to before the mailbox came to Hearth (a message put
//   straight into Sent, dated weeks back) is suggested in the composer.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, makeUser, nav, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { boxes, connect, jmap, jmapSession, openMail, releaseMail, roles, row, type Box } from './mail'

test.afterEach(async ({ baseURL }, info) => releaseMail(baseURL!, info.testId))

// Safari's engine grants no page the right to read the clipboard, so there
// the test stands in for navigator.clipboard and reads what was written;
// in Chromium it reads the real clipboard.
const webkit = (info: TestInfo) => info.project.use.browserName === 'webkit' || info.project.use.defaultBrowserType === 'webkit'

async function watchClipboard(page: Page, info: TestInfo) {
  if (!webkit(info)) return page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
  await page.addInitScript(() => {
    const w = window as unknown as { copied: string[] }
    w.copied = []
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async (t: string) => { w.copied.push(t) } } })
  })
}

const copied = (page: Page, info: TestInfo) => (webkit(info)
  ? page.evaluate(() => (window as unknown as { copied: string[] }).copied.at(-1) ?? '')
  : page.evaluate(() => navigator.clipboard.readText()))

type Who = { name: string, email: string }

/** A message made straight in a folder of the test mailbox, read already. */
async function put(box: Box, role: 'inbox' | 'sent', m: { from: Who, to: Who[], cc?: Who[], bcc?: Who[], replyTo?: Who[], subject: string, at: string, id: string, answers?: string }) {
  const acct = await jmapSession(box)
  const folder = (await roles(box))[role]
  // Only the headers the message has: the server refuses a null list.
  const lists = Object.fromEntries(Object.entries({ cc: m.cc, bcc: m.bcc, replyTo: m.replyTo, inReplyTo: m.answers && [m.answers], references: m.answers && [m.answers] }).filter(([, v]) => v))
  const r = await jmap(box, [['Email/set', { accountId: acct, create: { m: {
    mailboxIds: { [folder]: true }, keywords: { $seen: true }, from: [m.from], to: m.to, ...lists,
    subject: m.subject, sentAt: m.at, receivedAt: m.at, messageId: [m.id],
    bodyValues: { t: { value: 'Shall we meet on Thursday?' } }, textBody: [{ partId: 't', type: 'text/plain' }] } } }, 'e']])
  expect(r.e.created?.m, JSON.stringify(r.e)).toBeTruthy()
}

test('person card: every header, copy, add to contacts, search, new message; a person from old sent mail is suggested', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const policy = watchPolicy(page)
  await watchClipboard(page, info)
  const [box] = boxes()
  const who = unique(info, 'pc')
  const mark = unique(info, 'p')
  const person = (name: string, domain = 'example.org'): Who => ({ name, email: `${name.toLowerCase().replace(' ', '.')}.${who}@${domain}` })
  const me = { name: 'Paula Person', email: box.login }
  const [fay, otto, cy, rita, tess, bea] = [person('Fay First'), person('Otto Other'), person('Cy Copied'), person('Rita Reply'), person('Tess Told', 'example.net'), person('Bea Blind', 'example.net')]
  const now = Date.now()
  const first = `${mark}.1@example.org`
  // A conversation of two in the Inbox (new: a phone shows few rows of a
  // mailbox other tests filled), and a message sent on 29 October,
  // all there before the mailbox is connected to Hearth.
  await put(box, 'inbox', { from: fay, to: [me], subject: `Plans ${mark}`, at: new Date(now - 20_000).toISOString(), id: first })
  await put(box, 'inbox', { from: otto, to: [me], cc: [cy], replyTo: [rita], subject: `Re: Plans ${mark}`, at: new Date(now - 10_000).toISOString(), id: `${mark}.2@example.org`, answers: first })
  await put(box, 'sent', { from: me, to: [tess], bcc: [bea], subject: `Thesis ${mark}`, at: '2026-10-29T10:00:00Z', id: `${mark}.3@example.org` })

  await makeUser(baseURL!, who, { displayName: 'Paula Person' })
  await connect(baseURL!, who, password, [box])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  const reader = page.getByRole('region', { name: 'Conversation' })
  const name = (w: Who) => reader.getByRole('button', { name: w.name, exact: true })
  const card = (w: Who) => page.getByRole('dialog', { name: w.name, exact: true })
  const openThread = async () => {
    await row(page, `Plans ${mark}`).click()
    await expect(name(otto)).toBeVisible()
  }

  // Cc: the card has the name, the whole address and the four actions.
  await openThread()
  await name(cy).click()
  await expect(card(cy).getByText(cy.email, { exact: true })).toBeVisible()
  for (const action of ['Copy address', 'New message', 'Add to contacts', 'Search mail']) await expect(card(cy).getByRole('button', { name: action, exact: true })).toBeVisible()
  await expect(card(cy).getByRole('button', { name: 'Add to contacts' })).toBeEnabled()
  // Inside the window, whichever way it opens (a card at the name, a sheet).
  const boxOf = (await card(cy).boundingBox())!
  const view = page.viewportSize()!
  expect(boxOf.x).toBeGreaterThanOrEqual(0)
  expect(boxOf.x + boxOf.width).toBeLessThanOrEqual(view.width + 1)
  expect(boxOf.y + boxOf.height).toBeLessThanOrEqual(view.height + 1)
  await shot(page, info, 'person-card-1-cc')
  await card(cy).getByRole('button', { name: 'Copy address' }).click()
  await expect(card(cy)).toBeHidden()
  await expect(page.getByText('Address copied')).toBeVisible()
  expect(await copied(page, info)).toBe(cy.email)

  // Reply-To, by keyboard: Enter opens, the focus is inside, Escape
  // closes and the focus is back on the name.
  await name(rita).focus()
  await page.keyboard.press('Enter')
  await expect(card(rita).getByText(rita.email, { exact: true })).toBeVisible()
  await expect(card(rita).locator(':focus')).toHaveCount(1)
  await page.keyboard.press('Escape')
  await expect(card(rita)).toBeHidden()
  await expect(name(rita)).toBeFocused()

  // From: Add to contacts makes the contact, and the card says Open contact.
  await name(otto).click()
  await card(otto).getByRole('button', { name: 'Add to contacts' }).click()
  await expect(card(otto).getByRole('button', { name: 'Open contact' })).toBeVisible()
  await expect(card(otto).getByRole('button', { name: 'Add to contacts' })).toHaveCount(0)
  const a = await api(baseURL!, who, password)
  const found = (await a.call('GET', `/contacts?q=${encodeURIComponent(otto.email)}`)).contacts as { fn: string, email: string }[]
  expect(found.map((c) => `${c.fn} <${c.email}>`)).toEqual([`${otto.name} <${otto.email}>`])
  await shot(page, info, 'person-card-2-open-contact')
  await card(otto).getByRole('button', { name: 'Open contact' }).click()
  await expect(page).toHaveURL(/\/contacts\/c\//)
  await expect(page.getByRole('heading', { name: otto.name })).toBeVisible()

  // A folded message of the conversation: its sender's name opens the
  // card too, and the message stays folded. Search mail finds their mail.
  await openMail(page)
  await openThread()
  // (By class: with the card open the page behind it is inert, and roles find nothing there.)
  const folded = reader.locator('.mail-card').first()
  await expect(folded).toContainText(fay.name)
  await name(fay).click()
  await expect(card(fay).getByText(fay.email, { exact: true })).toBeVisible()
  await expect(folded).not.toHaveClass(/open/)
  await card(fay).getByRole('button', { name: 'Search mail' }).click()
  await expect(card(fay)).toBeHidden()
  await expect(page.getByRole('searchbox', { name: 'Search mail' })).toHaveValue(fay.email)
  await expect(row(page, `Plans ${mark}`)).toBeVisible()

  // A message sent: To and Bcc. New message writes to the person, and
  // their chip in the composer has the address and Copy address only.
  await (await nav(page, 'Folders')).getByRole('button', { name: /^Sent( \d+)?$/ }).first().click()
  await row(page, `Thesis ${mark}`).click()
  await name(bea).click()
  await expect(card(bea).getByText(bea.email, { exact: true })).toBeVisible()
  await card(bea).getByRole('button', { name: 'Close' }).click()
  await expect(card(bea)).toBeHidden()
  await name(tess).click()
  await expect(card(tess).getByText(tess.email, { exact: true })).toBeVisible()
  await shot(page, info, 'person-card-3-to')
  await card(tess).getByRole('button', { name: 'New message' }).click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  await expect(compose.getByTitle(`${tess.name} <${tess.email}>`)).toBeVisible()
  await compose.getByRole('button', { name: tess.name, exact: true }).click()
  await expect(card(tess).getByText(tess.email, { exact: true })).toBeVisible()
  await expect(card(tess).getByRole('button', { name: 'New message' })).toHaveCount(0)
  await shot(page, info, 'person-card-4-chip')
  await card(tess).getByRole('button', { name: 'Copy address' }).click()
  await expect(card(tess)).toBeHidden()
  expect(await copied(page, info)).toBe(tess.email)

  // Old sent mail was read when the mailbox was connected: Bea, written
  // to on 29 October and nowhere in Contacts, is suggested.
  await expect.poll(async () => ((await a.call('GET', '/mail/other-contacts')).contacts as { email: string, name: string }[]).filter((o) => o.email.includes(who)).map((o) => `${o.name} <${o.email}>`).sort(),
    { timeout: 120_000, intervals: [500, 1_000, 2_000] }).toEqual([`${bea.name} <${bea.email}>`, `${tess.name} <${tess.email}>`])
  await a.dispose()
  await compose.getByRole('button', { name: `Remove ${tess.name}` }).click()
  await compose.getByRole('combobox', { name: 'To' }).fill('bea bl')
  await expect(compose.getByRole('listbox').getByRole('option').filter({ hasText: bea.email })).toBeVisible()
  await shot(page, info, 'person-card-5-suggested')
  expect(policy).toEqual([])
})
