// Several mailboxes in one Mail (docs/design.md, "Mail: mailboxes"):
// All mailboxes as the combined inbox with each row in its mailbox's
// colour, switching between mailboxes in the sidebar (and with the
// keyboard), the folders following the selection, Starred for all or one,
// From picked by itself, the colour changed in settings, and the phone's
// mailbox sheet. Three IMAP mailboxes on the throwaway Dovecot
// (MAIL_TEST_DOVECOT=1), at desktop, phone and in WebKit on an iPhone.
import { expect, test, type Page } from '@playwright/test'
import { isPhone, makeUser, nav, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { connectDovecot, message, openMail, row, smtpDeliver } from './mail'

/** Three Dovecot mailboxes for a new person, two messages in each, signed in on the mail screen. */
async function threeMailboxes(page: Page, baseURL: string, info: Parameters<typeof unique>[0]) {
  test.setTimeout(150_000)
  const who = unique(info, 'tri')
  await makeUser(baseURL, who, { displayName: 'Tri Boxes' })
  const addresses = ['a', 'b', 'c'].map((x) => `${who}-${x}@dovecot.test`)
  await connectDovecot(baseURL, who, password, addresses)
  const mark = unique(info, 'm')
  await smtpDeliver(addresses.flatMap((to, i) => [1, 2].map((n) => ({
    to, from: 'sender@example.org', raw: message({ from: 'sender@example.org', fromName: `Sender ${'ABC'[i]}`, to, subject: `Box ${'ABC'[i]} ${n} ${mark}`, text: `Message ${n} for ${to}.` }),
  }))))
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  return { who, addresses, mark }
}

/** A folder in the sidebar's Folders, with or without its count ("Inbox 2"). */
const folder = (page: Page, name: string) => page.getByRole('region', { name: 'Folders' }).getByRole('button', { name: new RegExp(`^${name}( \\d+)?$`) })

/** New message: the sidebar's button, or on a phone the floating one (the drawer's may still be sliding away). */
const newMessage = (page: Page, info: Parameters<typeof isPhone>[0]) =>
  (isPhone(info) ? page.getByRole('main').getByRole('button', { name: 'New message' }) : page.getByRole('navigation', { name: 'Folders' }).getByRole('button', { name: 'New message' })).click()

/** The sidebar's Mailboxes list (opening the drawer on a phone). */
async function mailboxes(page: Page, info: Parameters<typeof isPhone>[0]) {
  if (isPhone(info)) await nav(page, 'Folders')
  return page.getByRole('region', { name: 'Mailboxes' })
}

test('three mailboxes: the combined inbox, switching, folders follow the selection', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const { addresses: [a, b, c], mark } = await threeMailboxes(page, baseURL!, info)

  // All mailboxes is where Mail opens: every mailbox's mail, each row in its colour.
  for (const x of ['A', 'B', 'C']) await expect(row(page, `Box ${x} 2 ${mark}`)).toBeVisible({ timeout: 30_000 })
  await expect(page.getByRole('heading', { name: /^Inbox/ })).toBeVisible()
  const bars = await Promise.all(['A', 'B', 'C'].map((x) => row(page, `Box ${x} 2 ${mark}`).locator('.mail-row-bar').evaluate((el) => getComputedStyle(el).backgroundColor)))
  expect(new Set(bars).size, `row colours ${bars}`).toBe(3)
  // The row names its mailbox for a screen reader.
  await expect(row(page, `Box B 2 ${mark}`)).toContainText(b)

  const boxes = await mailboxes(page, info)
  await expect(boxes.getByRole('button', { name: 'All mailboxes' })).toHaveAttribute('aria-current', 'true')
  for (const x of [a, b, c]) await expect(boxes.getByRole('button', { name: x })).toBeVisible()
  await expect(boxes.getByRole('link', { name: 'Add mailbox' })).toBeVisible()
  for (const f of ['Inbox', 'Starred', 'Sent', 'Drafts', 'Archive', 'Junk', 'Trash']) await expect(folder(page, f)).toBeVisible()
  await shot(page, info, 'mailboxes-all-sidebar')
  if (isPhone(info)) await page.keyboard.press('Escape')
  await shot(page, info, 'mailboxes-all')

  // The reader says which mailbox the message arrived in; starring it
  // puts it under Starred of All mailboxes.
  await row(page, `Box B 1 ${mark}`).click()
  const reader = page.getByRole('region', { name: 'Conversation' })
  await expect(reader.locator('.mail-reader-acct')).toHaveText(b)
  await shot(page, info, 'mailboxes-reader-chip')
  await reader.getByRole('button', { name: 'Star', exact: true }).first().click()
  if (isPhone(info)) await page.getByRole('button', { name: 'Back' }).click()
  if (isPhone(info)) await nav(page, 'Folders')
  await folder(page, 'Starred').click()
  await expect(row(page, `Box B 1 ${mark}`)).toBeVisible()
  await expect(row(page, `Box A 1 ${mark}`)).toHaveCount(0)

  // One mailbox: its mail only, its own folders, and Starred stays Starred.
  await (await mailboxes(page, info)).getByRole('button', { name: a }).click()
  await expect(page.getByRole('heading', { name: 'Starred' })).toBeVisible()
  await expect(row(page, `Box B 1 ${mark}`)).toHaveCount(0)
  await (await mailboxes(page, info)).getByRole('button', { name: b }).click()
  await expect(row(page, `Box B 1 ${mark}`)).toBeVisible()
  await (await mailboxes(page, info)).getByRole('button', { name: b }).waitFor()
  await folder(page, 'Inbox').click()
  await expect(row(page, `Box B 2 ${mark}`)).toBeVisible()
  await expect(row(page, `Box A 2 ${mark}`)).toHaveCount(0)
  await expect(page.locator('.mail-list-sub')).toHaveText(b)
  // No bar on a list of one mailbox.
  await expect(row(page, `Box B 2 ${mark}`).locator('.mail-row-bar')).toHaveCount(0)
  await (await mailboxes(page, info)).getByRole('button', { name: b }).waitFor()
  await expect(page.getByRole('region', { name: 'Mailboxes' }).getByRole('button', { name: b })).toHaveAttribute('aria-current', 'true')
  await shot(page, info, 'mailboxes-one-sidebar')
  if (isPhone(info)) await page.keyboard.press('Escape')

  // The keyboard: Tab reaches the mailboxes, Enter selects one.
  if (!isPhone(info)) {
    const all = page.getByRole('region', { name: 'Mailboxes' }).getByRole('button', { name: 'All mailboxes' })
    await all.focus()
    await page.keyboard.press('Tab')
    await page.keyboard.press('Tab')
    await page.keyboard.press('Tab')
    await expect(page.getByRole('region', { name: 'Mailboxes' }).getByRole('button', { name: c })).toBeFocused()
    await page.keyboard.press('Enter')
    await expect(row(page, `Box C 2 ${mark}`)).toBeVisible()
    await expect(row(page, `Box B 2 ${mark}`)).toHaveCount(0)
  }

  // Dark: the same screens.
  await page.emulateMedia({ colorScheme: 'dark' })
  const back = await mailboxes(page, info)
  await back.getByRole('button', { name: 'All mailboxes' }).click()
  await expect(row(page, `Box A 2 ${mark}`)).toBeVisible()
  if (isPhone(info)) await nav(page, 'Folders')
  await shot(page, info, 'mailboxes-all-dark')
  expect(policy).toEqual([])
})

test('From: the address the message went to, the selected mailbox, else the first', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const { addresses: [a, b, c], mark } = await threeMailboxes(page, baseURL!, info)
  const compose = page.getByRole('dialog', { name: 'New message' })
  const from = compose.getByLabel('From', { exact: true })
  const fromText = () => from.evaluate((s: HTMLSelectElement) => s.selectedOptions[0]?.textContent ?? '')

  // A reply, from All mailboxes: from the mailbox it was sent to.
  await row(page, `Box C 1 ${mark}`).click()
  const reader = page.getByRole('region', { name: 'Conversation' })
  await reader.getByRole('button', { name: 'Reply', exact: true }).last().click()
  await expect(from).toBeVisible()
  expect(await fromText()).toContain(c)
  await shot(page, info, 'mailboxes-reply-from')
  // One click to change it.
  await from.selectOption({ label: (await from.locator('option').filter({ hasText: a }).first().textContent()) ?? '' })
  expect(await fromText()).toContain(a)
  // Nothing in the composer reaches past the screen's edge (a long address
  // in From once pushed Discard off a phone's screen).
  const wide = await compose.evaluate((el) => [el, ...el.querySelectorAll('*')].filter((x) => x.getBoundingClientRect().right > innerWidth + 1)
    .map((x) => `${x.tagName.toLowerCase()}.${(x as HTMLElement).className} ${Math.round(x.getBoundingClientRect().right)}`))
  expect(wide, `past the edge at ${await page.evaluate(() => innerWidth)} px`).toEqual([])
  await compose.getByRole('button', { name: 'Discard' }).click()
  if (isPhone(info)) await page.getByRole('button', { name: 'Back' }).click()

  // New mail with All mailboxes: the default (no native mailbox here: the first).
  await newMessage(page, info)
  expect(await fromText()).toContain(a)
  await compose.getByRole('button', { name: 'Discard' }).click()
  // With one mailbox selected: that one.
  await (await mailboxes(page, info)).getByRole('button', { name: b }).click()
  await expect(page.locator('.mail-list-sub')).toHaveText(b)
  await newMessage(page, info)
  expect(await fromText()).toContain(b)
  await compose.getByRole('button', { name: 'Discard' }).click()
  expect(policy).toEqual([])
})

test('a mailbox colour, changed in Mail settings', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const { addresses: [a], mark } = await threeMailboxes(page, baseURL!, info)
  await expect(row(page, `Box A 2 ${mark}`)).toBeVisible({ timeout: 30_000 })
  const barOf = () => row(page, `Box A 2 ${mark}`).locator('.mail-row-bar').evaluate((el) => getComputedStyle(el).backgroundColor)
  const before = await barOf()
  await page.goto('/mail/settings')
  const picker = page.getByRole('button', { name: `Colour of ${a}: Blue` })
  await picker.click()
  const menu = page.getByRole('menu', { name: `Colour of ${a}` })
  await expect(menu.getByRole('menuitemradio')).toHaveCount(8)
  await expect(menu.getByRole('menuitemradio', { name: 'Blue' })).toBeFocused()
  await shot(page, info, 'mailboxes-colour-menu')
  // Arrows move between the colours; Enter picks.
  await page.keyboard.press('ArrowRight')
  await page.keyboard.press('ArrowRight')
  await page.keyboard.press('ArrowRight')
  await expect(menu.getByRole('menuitemradio', { name: 'Green' })).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('button', { name: `Colour of ${a}: Green` })).toBeFocused()
  // Kept by the server: still green after a reload, in the list too.
  await page.reload()
  await expect(page.getByRole('button', { name: `Colour of ${a}: Green` })).toBeVisible()
  await page.goto('/mail')
  await expect(row(page, `Box A 2 ${mark}`)).toBeVisible()
  expect(await barOf()).not.toBe(before)
  expect(policy).toEqual([])
})

test('phone: the mailbox sheet from Mail\'s header', async ({ page, baseURL }, info) => {
  test.skip(!isPhone(info), 'phones only: computers list the mailboxes in the sidebar')
  const policy = watchPolicy(page)
  const { addresses: [a, b, c], mark } = await threeMailboxes(page, baseURL!, info)
  await expect(row(page, `Box A 2 ${mark}`)).toBeVisible({ timeout: 30_000 })
  const open = page.getByRole('button', { name: 'Mailboxes', exact: true })
  await expect(open).toHaveAttribute('aria-haspopup', 'dialog')
  await open.click()
  const sheet = page.getByRole('dialog', { name: 'Mailboxes' })
  await expect(sheet).toBeVisible()
  await expect(sheet.getByRole('button', { name: /All mailboxes/ })).toHaveAttribute('aria-current', 'true')
  for (const x of [a, b, c]) await expect(sheet.getByRole('button', { name: new RegExp(x) })).toBeVisible()
  await expect(sheet.getByRole('link', { name: 'Add mailbox' })).toBeVisible()
  // Targets of 44 px or more, inside the screen.
  for (const el of await sheet.locator('.mail-sheet-row').all()) {
    const box = (await el.boundingBox())!
    expect(box.height).toBeGreaterThanOrEqual(44)
    expect(box.x + box.width).toBeLessThanOrEqual(page.viewportSize()!.width + 0.5)
  }
  await page.waitForTimeout(300)
  await shot(page, info, 'mailboxes-sheet')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'mailboxes-sheet-dark')
  await page.emulateMedia({ colorScheme: 'light' })

  // Back closes it, and stays in Mail.
  await page.goBack()
  await expect(sheet).toHaveCount(0)
  await expect(page).toHaveURL(/\/mail/)
  // Picking a mailbox shows its mail.
  await open.click()
  await sheet.getByRole('button', { name: new RegExp(b) }).click()
  await expect(sheet).toHaveCount(0)
  await expect(row(page, `Box B 2 ${mark}`)).toBeVisible()
  await expect(row(page, `Box A 2 ${mark}`)).toHaveCount(0)
  await shot(page, info, 'mailboxes-one-phone')
  // Escape closes it too.
  await open.click()
  await expect(sheet).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(sheet).toHaveCount(0)
  expect(policy).toEqual([])
})
