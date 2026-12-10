// Mail found by a search opens as what it is (web/src/screens/mail/core/open.ts).
// A draft opens in the composer, as from Drafts, whether Mail's own search
// or Hearth's search box found it: bare (a subject and nothing else, the
// one whose reading took the page down on 2026-12-10), whole, without a
// subject, and as a reply inside a conversation, which opens under it.
// Mail in Sent, Archive, Trash and Junk reads, with no words in it too,
// and a message deleted since it was found is said to be gone. At
// desktop, phone, on an iPhone (WebKit) and in Firefox, where it was met.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, nav, password, shot, signIn, signedIn, unique } from './helpers'
import { boxes, connect, deliver, jmap, jmapSession, message, openMail, releaseMail, roles, row, type Box } from './mail'

/**
 * The words the running test's messages carry, one made-up word each (a
 * search for it finds that message and no other), and their mailbox:
 * what the test left in the shared test mailbox is removed after it by
 * those words (a draft opened and closed is saved anew, under a new id).
 */
let left: { box: Box, words: string[] } | null = null

test.afterEach(async ({ baseURL }, info) => {
  await releaseMail(baseURL!, info.testId)
  if (!left) return
  const { box, words } = left
  left = null
  if (!words.length) return
  const accountId = await jmapSession(box)
  await jmap(box, [
    ['Email/query', { accountId, filter: { operator: 'OR', conditions: words.map((text) => ({ text })) }, limit: 100 }, 'q'],
    ['Email/set', { accountId, '#destroy': { resultOf: 'q', name: 'Email/query', path: '/ids' } }, 'd'],
  ]).catch(() => undefined)
})

/** The mailbox's folder with a role, made when the mailbox has none yet. */
async function folder(box: Box, role: string): Promise<string> {
  const have = (await roles(box))[role]
  if (have) return have
  const r = await jmap(box, [['Mailbox/set', { accountId: await jmapSession(box), create: { n: { name: role[0].toUpperCase() + role.slice(1), role, parentId: null } } }, 'c']])
  expect(r.c.created?.n, JSON.stringify(r.c)).toBeTruthy()
  return r.c.created.n.id as string
}

/**
 * A message put straight into a folder, in the shape the composer saves
 * (core/compose.ts toEmailCreate): both body parts, empty when there are
 * no words. Returns its id on the mail server.
 */
async function put(box: Box, role: string, o: { subject: string, to?: string, text?: string, answers?: string, receivedAt?: string }): Promise<string> {
  const text = o.text ?? ''
  const html = text ? `<p>${text}</p>` : ''
  const r = await jmap(box, [['Email/set', { accountId: await jmapSession(box), create: { m: {
    mailboxIds: { [await folder(box, role)]: true }, keywords: role === 'drafts' ? { $seen: true, $draft: true } : { $seen: true },
    from: [{ name: null, email: box.login }], to: o.to ? [{ name: null, email: o.to }] : [], subject: o.subject,
    ...(o.answers ? { inReplyTo: [o.answers], references: [o.answers] } : {}), ...(o.receivedAt ? { receivedAt: o.receivedAt } : {}),
    bodyValues: { text: { value: text }, html: { value: `<!doctype html><html><head><meta charset="utf-8"></head><body>${html}</body></html>` } },
    textBody: [{ partId: 'text', type: 'text/plain' }], htmlBody: [{ partId: 'html', type: 'text/html' }],
  } } }, 'e']])
  expect(r.e.created?.m, JSON.stringify(r.e)).toBeTruthy()
  return r.e.created.m.id as string
}

/** A person with the first test mailbox connected, on the mail screen. */
async function setup(page: Page, baseURL: string, info: TestInfo) {
  test.setTimeout(240_000)
  const [one, two] = boxes()
  const who = unique(info, 'dsr')
  await makeUser(baseURL, who, { displayName: 'Dee Drafts' })
  const [acct] = await connect(baseURL, who, password, [one])
  // The page falling over is a script error first: none may happen.
  const errors: string[] = []
  // (WebKit words a request cut short by the test's own page.goto as an
  // error "due to access control checks": that one is the test's doing.)
  page.on('pageerror', (e) => { if (!e.message.includes('due to access control checks')) errors.push(e.message) })
  // Search by meaning is not set up on the test server: a search never
  // asks for it (it used to, and was answered 409 each time).
  if (!process.env.MAIL_TEST_QDRANT_URL) page.on('request', (r) => { if (r.url().includes('/mail/semantic/search')) errors.push(`asked ${r.url()}`) })
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  const mark = unique(info, 'q').replace(/[^a-z0-9]/gi, '')
  const words: string[] = []
  left = { box: one, words }
  /** A message's own word. */
  const word = (name: string) => {
    words.push(`${mark}${name}`)
    return `${mark}${name}`
  }
  return { one, two, acct, errors, word }
}

/**
 * Mail's own search for a word, asked again until the mail server's index
 * has the message (and, with `count`, that many messages with the word).
 */
async function searchMail(page: Page, word: string, shows: string, count?: number) {
  const box = page.getByLabel('Search mail')
  await expect(async () => {
    await box.fill('')
    await box.fill(word)
    await box.press('Enter')
    await expect(row(page, shows)).toBeVisible({ timeout: 4_000 })
    if (count) await expect(row(page, word)).toHaveCount(count, { timeout: 4_000 })
  }).toPass({ timeout: 40_000 })
  return row(page, shows)
}

/**
 * Hearth's search box (the header's) for a term: its mail result with
 * this text. Asked again when the results did not show: the box closes
 * them a moment after it lost the focus, and a test that clicked
 * elsewhere just before types faster than that moment.
 */
async function searchTop(page: Page, info: TestInfo, term: string, shows: string) {
  const box = page.getByRole('combobox', { name: 'Search' })
  const hit = page.getByRole('listbox', { name: 'Search results' }).getByRole('option').filter({ hasText: shows }).first()
  await expect(async () => {
    // A phone's box is behind the header's Search button (and goes back
    // behind it with the results, when it is empty).
    if (isPhone(info) && !(await box.isVisible())) await page.getByRole('button', { name: 'Search', exact: true }).click()
    await box.fill('', { timeout: 5_000 })
    await box.fill(term, { timeout: 5_000 })
    await expect(hit).toBeVisible({ timeout: 5_000 })
  }).toPass({ timeout: 40_000 })
  return hit
}

const composer = (page: Page) => page.getByRole('dialog', { name: 'New message' })
const reader = (page: Page) => page.getByRole('region', { name: 'Conversation' })

/** The page stands: no error page in place of the screen, and no error told. */
async function stands(page: Page) {
  await expect(page.getByText('This page could not be shown')).toHaveCount(0)
  await expect(page.locator('.mail-toast.error')).toHaveCount(0)
  // Nor a line about search by meaning, where the server has none.
  if (!process.env.MAIL_TEST_QDRANT_URL) await expect(page.getByText(/Search by meaning/)).toHaveCount(0)
}

/** Close the composer (it saves the draft again) and wait for it to go. */
async function closeComposer(page: Page) {
  await composer(page).getByRole('button', { name: 'Close' }).click()
  await expect(composer(page)).toHaveCount(0, { timeout: 20_000 })
}

/** Leave the open conversation: the toolbar's Mark as unread closes it at every width. */
async function leaveConversation(page: Page) {
  await page.getByRole('toolbar', { name: 'Conversation' }).getByRole('button', { name: 'Mark as unread' }).click()
  await expect(reader(page).getByRole('heading', { level: 2 })).toHaveCount(0)
}

test('a draft found by a search opens in the composer, as from Drafts', async ({ page, baseURL }, info) => {
  const { one, two, errors, word } = await setup(page, baseURL!, info)
  const [bare, whole, untitled] = [word('bare'), word('whole'), word('untitled')]

  // Bare: written here, a subject and nothing else, saved by closing.
  await (isPhone(info) ? page.getByRole('main').getByRole('button', { name: 'New message' }) : page.getByRole('navigation', { name: 'Folders' }).getByRole('button', { name: 'New message' })).click()
  await composer(page).getByLabel('Subject').fill(`Bare ${bare}`)
  await closeComposer(page)
  // Whole, and one with words but no subject.
  await put(one, 'drafts', { subject: `Whole ${whole}`, to: two.login, text: 'The whole plan, in a sentence.' })
  await put(one, 'drafts', { subject: '', to: two.login, text: `Thoughts ${untitled} without a title.` })

  const cases = [
    { word: bare, shows: `Bare ${bare}`, top: `Bare ${bare}`, subject: `Bare ${bare}`, to: null, text: '' },
    { word: whole, shows: `Whole ${whole}`, top: `Whole ${whole}`, subject: `Whole ${whole}`, to: two.login, text: 'The whole plan, in a sentence.' },
    { word: untitled, shows: `Thoughts ${untitled}`, top: '(no subject)', subject: '', to: two.login, text: `Thoughts ${untitled} without a title.` },
  ]
  const opened = async (c: typeof cases[number]) => {
    const compose = composer(page)
    await expect(compose).toBeVisible({ timeout: 20_000 })
    await expect(compose.getByLabel('Subject')).toHaveValue(c.subject)
    if (c.to) await expect(compose.getByTitle(new RegExp(c.to.replace(/[.+]/g, '\\$&')))).toBeVisible()
    if (c.text) await expect(compose.getByRole('textbox', { name: 'Message' })).toContainText(c.text)
    else await expect(compose.getByRole('textbox', { name: 'Message' })).toHaveText('')
    // In the composer, not read as received mail.
    await expect(reader(page).locator('.mail-card')).toHaveCount(0)
    await stands(page)
  }
  for (const c of cases) {
    // Mail's own search.
    await (await searchMail(page, c.word, c.shows)).click()
    await opened(c)
    if (c === cases[0]) await shot(page, info, 'mail-draft-from-search')
    await closeComposer(page)
    // Hearth's search box.
    await (await searchTop(page, info, c.word, c.top)).click()
    await opened(c)
    await closeComposer(page)
  }

  // From Drafts it opens the same way.
  await openMail(page)
  if (isPhone(info)) await nav(page, 'Folders')
  await page.getByRole('button', { name: 'Drafts' }).first().click()
  await row(page, `Bare ${bare}`).click()
  await opened(cases[0])
  await composer(page).getByRole('button', { name: 'Discard' }).click()
  expect(errors).toEqual([])
})

test('a draft reply found by a search opens its conversation, the draft in the composer', async ({ page, baseURL }, info) => {
  const { one, two, errors, word } = await setup(page, baseURL!, info)
  const [thread, answer] = [word('thread'), word('answer')]
  const raw = message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Thread ${thread}`, text: 'When can we meet?' })
  await deliver(one, raw)
  const answers = /Message-ID: <([^>]+)>/.exec(raw)![1]
  await put(one, 'drafts', { subject: `Re: Thread ${thread}`, to: two.login, text: `On Friday ${answer} at ten.`, answers })

  const opened = async () => {
    const compose = composer(page)
    await expect(compose).toBeVisible({ timeout: 20_000 })
    await expect(compose.getByLabel('Subject')).toHaveValue(`Re: Thread ${thread}`)
    await expect(compose.getByRole('textbox', { name: 'Message' })).toContainText(`On Friday ${answer} at ten.`)
    await stands(page)
    // On a computer the conversation shows beside the composer; a phone's
    // composer is the whole screen, and the conversation is under it.
    if (!isPhone(info)) await expect(reader(page).getByRole('heading', { name: `Thread ${thread}` })).toBeVisible()
    if (!isPhone(info)) await shot(page, info, 'mail-draft-reply-from-search')
    await closeComposer(page)
    await expect(reader(page).getByRole('heading', { name: `Thread ${thread}` })).toBeVisible()
    await expect(reader(page).frameLocator('iframe[title="Message"]').getByText('When can we meet?')).toBeVisible()
    // The reply being written is not one of the messages read.
    await expect(reader(page).locator('.mail-card')).toHaveCount(1)
    if (isPhone(info)) await shot(page, info, 'mail-draft-reply-from-search')
    // Marked unread at once, while the list still has the draft's copy
    // from before it was saved again: no error for the copy that is gone.
    await leaveConversation(page)
    await stands(page)
  }
  // Found by a word only the draft has.
  await (await searchMail(page, answer, `Thread ${thread}`)).click()
  await opened()
  await (await searchTop(page, info, answer, `Thread ${thread}`)).click()
  await opened()
  expect(errors).toEqual([])
})

test('found mail in Sent, Archive, Trash and Junk reads; one deleted meanwhile is gone', async ({ page, baseURL }, info) => {
  const { one, two, acct, errors, word } = await setup(page, baseURL!, info)
  const read = async (subject: string) => {
    await expect(reader(page).getByRole('heading', { name: subject })).toBeVisible({ timeout: 20_000 })
    await expect(reader(page).locator('.mail-card')).toHaveCount(1)
    await expect(composer(page)).toHaveCount(0)
    await stands(page)
  }

  // Sent and Archive are searched; the mail has no words but its subject.
  for (const role of ['sent', 'archive']) {
    const its = word(role)
    const subject = `In ${role} ${its}`
    await put(one, role, { subject, to: two.login })
    await (await searchMail(page, its, subject)).click()
    await read(subject)
    await leaveConversation(page)
    await (await searchTop(page, info, its, subject)).click()
    await read(subject)
    await leaveConversation(page)
    // The same result again is opened again.
    await (await searchTop(page, info, its, subject)).click()
    await read(subject)
    await leaveConversation(page)
  }
  // Trash and Junk are left out of searches: their mail is opened by its
  // link, as a result found before it was moved there would be.
  for (const role of ['trash', 'junk']) {
    const subject = `In ${role} ${word(role)}`
    const id = await put(one, role, { subject, to: two.login })
    await openMail(page, `/mail?open=${acct}:${encodeURIComponent(id)}`)
    await read(subject)
  }
  // Received mail with no words at all reads too.
  const wordless = `Wordless ${word('wordless')}`
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: wordless }))
  await openMail(page)
  await expect(row(page, wordless)).toBeVisible({ timeout: 20_000 })
  await row(page, wordless).click()
  await read(wordless)
  await shot(page, info, 'mail-wordless-read')

  // Deleted after Hearth's search box found it.
  const gone = page.locator('.mail-toast').getByText('This message is gone')
  const destroy = async (id: string) => jmap(one, [['Email/set', { accountId: await jmapSession(one), destroy: [id] }, 'd']])
  const leaving = word('leaving')
  const first = await put(one, 'sent', { subject: `Leaving ${leaving}`, to: two.login })
  const hit = await searchTop(page, info, leaving, `Leaving ${leaving}`)
  await destroy(first)
  await hit.click()
  await expect(gone).toBeVisible({ timeout: 20_000 })
  await stands(page)
  await shot(page, info, 'mail-message-gone')
  await expect(gone).toHaveCount(0, { timeout: 15_000 })

  // Deleted after Mail's own search listed it, in a window that has not
  // heard yet (its event stream held back, as on a poor connection). The
  // oldest of ten found: the list reads the first conversations ahead,
  // and this one must be asked for when it is opened.
  await page.route('**/api/v1/events', (r) => r.abort())
  await openMail(page)
  const parting = word('parting')
  const second = await put(one, 'sent', { subject: `Parting ${parting}`, to: two.login, receivedAt: new Date(Date.now() - 3_600_000).toISOString().replace(/\.\d+Z$/, 'Z') })
  const sent = await folder(one, 'sent')
  const newer = await jmap(one, [['Email/set', { accountId: await jmapSession(one), create: Object.fromEntries(Array.from({ length: 9 }, (_, i) => [`n${i}`, {
    mailboxIds: { [sent]: true }, keywords: { $seen: true }, from: [{ name: null, email: one.login }], to: [{ name: null, email: two.login }], subject: `Newer ${i} ${parting}`,
    bodyValues: { text: { value: 'Later mail.' } }, textBody: [{ partId: 'text', type: 'text/plain' }],
  }])) }, 'e']])
  expect(Object.keys(newer.e.created ?? {}), JSON.stringify(newer.e)).toHaveLength(9)
  const listed = await searchMail(page, parting, `Parting ${parting}`, 10)
  await destroy(second)
  await listed.click()
  await expect(gone).toBeVisible({ timeout: 20_000 })
  await expect(listed).toHaveCount(0)
  await expect(reader(page).locator('.mail-card')).toHaveCount(0)
  await stands(page)
  expect(errors).toEqual([])
})
