// Talk's two kinds of room (docs/plans/talk-standard.md), on desktop,
// phone and iPhone (WebKit): a direct chat starts Encrypted (no mark); a
// conversation starts Standard (the open lock in the list and header);
// its link lets a signed-in member in with the whole history and a guest
// with no account in under a name; the guest's message reaches the
// owner, named as a guest; the list's search finds a Standard chat's
// message on the server; the details list the guest. Screenshots ts1-ts8.
import { expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

async function person(browser: Browser, info: TestInfo, login: string) {
  const ctx = await browser.newContext({ ...info.project.use })
  const page = await ctx.newPage()
  page.on('pageerror', (e) => console.log(`[${login}] ${e.message}`))
  watchPolicy(page)
  await signIn(page, login, password)
  await signedIn(page)
  return { ctx, page }
}

async function openTalk(page: Page) {
  await page.goto('/talk')
  await expect(page.getByRole('list', { name: 'Chats' }).or(page.getByText('No chats yet'))).toBeVisible()
}

async function newFrom(page: Page, item: string) {
  await page.getByRole('button', { name: 'New', exact: true }).first().click()
  await page.getByRole('menuitem', { name: item }).click()
}

async function say(page: Page, info: TestInfo, text: string) {
  const box = page.locator('.talk-room').getByRole('textbox', { name: 'Message' }).first()
  await box.fill(text)
  if (isPhone(info)) await page.locator('.talk-room').getByRole('button', { name: 'Send', exact: true }).first().click()
  else await box.press('Enter')
}

test('Standard and Encrypted rooms, search and guests by link', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const a = unique(info, 'sta')
  const b = unique(info, 'stb')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })
  const ada = await person(browser, info, a)
  await openTalk(ada.page)

  // A direct chat: Encrypted unless chosen otherwise, and no mark.
  await newFrom(ada.page, 'New chat')
  const dlg = ada.page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Find people').fill(b)
  await dlg.getByRole('option').filter({ hasText: benName }).getByRole('button').click()
  await expect(dlg.getByRole('tab', { name: 'Encrypted' })).toHaveAttribute('aria-selected', 'true')
  await shot(ada.page, info, 'ts1-new-chat-kind')
  await dlg.getByRole('button', { name: 'Start' }).click()
  const head = ada.page.locator('.talk-room-head')
  await expect(head.getByRole('heading', { name: benName, level: 1 })).toBeVisible()
  await expect(head.getByRole('img', { name: 'Standard' })).toHaveCount(0)

  // A conversation: Standard by default, marked in the header.
  if (isPhone(info)) await ada.page.getByRole('button', { name: 'Back to chats' }).click()
  await newFrom(ada.page, 'New conversation')
  const conv = ada.page.getByRole('dialog', { name: 'New conversation' })
  await conv.getByLabel('Name').fill('Picnic')
  await expect(conv.getByRole('tab', { name: 'Standard' })).toHaveAttribute('aria-selected', 'true')
  await shot(ada.page, info, 'ts2-new-conversation-kind')
  await conv.getByRole('button', { name: 'Create' }).click()
  await expect(head.getByRole('heading', { name: 'Picnic', level: 1 })).toBeVisible()
  await expect(head.getByRole('img', { name: 'Standard' })).toBeVisible()
  await say(ada.page, info, 'Orange juice for the picnic')
  await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Orange juice' })).toBeVisible()
  await shot(ada.page, info, 'ts3-standard-room')

  // A link, read from the room list as the page has it.
  await ada.page.getByRole('button', { name: 'Chat details' }).click()
  await ada.page.getByRole('button', { name: 'Make a link' }).click()
  await expect(ada.page.getByRole('button', { name: 'Remove link' })).toBeVisible()
  const rooms = await (await ada.page.request.get('/api/v1/talk/rooms')).json() as { rooms: { name: string; link?: string }[] }
  const link = rooms.rooms.find((r) => r.name === 'Picnic')!.link!
  expect(link).toMatch(/^[A-Za-z0-9_-]{22}$/)
  await ada.page.keyboard.press('Escape')

  // Ben, signed in, comes by the guest address: he joins as a member and
  // reads what was said before he came.
  const ben = await person(browser, info, b)
  await ben.page.goto(`/talk/guest/${link}`)
  await ben.page.getByRole('button', { name: 'Join', exact: true }).click()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'Orange juice' })).toBeVisible()

  // A guest with no account: a name, then the history and the field.
  const gctx = await browser.newContext({ ...info.project.use })
  const guest = await gctx.newPage()
  guest.on('pageerror', (e) => console.log(`[guest] ${e.message}`))
  await guest.goto(`/talk/guest/${link}`)
  await expect(guest.getByRole('heading', { name: 'Picnic' })).toBeVisible()
  await shot(guest, info, 'ts4-guest-join')
  await guest.getByLabel('Your name').fill('Gwen Guest')
  await guest.getByRole('button', { name: 'Join' }).click()
  await expect(guest.getByRole('log', { name: 'Messages' }).getByText('Orange juice for the picnic')).toBeVisible()
  await guest.getByRole('textbox', { name: 'Message' }).fill('Hello from Gwen')
  await guest.getByRole('button', { name: 'Send' }).click()
  await expect(guest.getByRole('log', { name: 'Messages' }).getByText('Hello from Gwen')).toBeVisible()
  await shot(guest, info, 'ts5-guest-chat')

  // The owner sees the guest's message, named as a guest's.
  const fromGwen = ada.page.locator('.talk-msg').filter({ hasText: 'Hello from Gwen' })
  await expect(fromGwen).toBeVisible({ timeout: 15_000 })
  await expect(ada.page.locator('.talk-msg-name').filter({ hasText: 'Gwen Guest' })).toContainText('Guest')
  await shot(ada.page, info, 'ts6-guest-message')

  // The details list the guest, with Remove for the owner.
  await ada.page.getByRole('button', { name: 'Chat details' }).click()
  await expect(ada.page.getByRole('button', { name: 'Remove Gwen Guest' })).toBeVisible()
  await shot(ada.page, info, 'ts7-details-guest')
  await ada.page.keyboard.press('Escape')

  // The list's search finds the message on the server.
  await openTalk(ada.page)
  await ada.page.getByRole('searchbox', { name: 'Search chats' }).fill('orange')
  const found = ada.page.getByRole('list', { name: 'Messages' })
  await expect(found.getByRole('listitem').filter({ hasText: 'Picnic' })).toBeVisible()
  await shot(ada.page, info, 'ts8-search')
  await found.getByRole('listitem').first().click()
  await expect(head.getByRole('heading', { name: 'Picnic', level: 1 })).toBeVisible()

  await Promise.all([ada.ctx.close(), ben.ctx.close(), gctx.close()])
})
