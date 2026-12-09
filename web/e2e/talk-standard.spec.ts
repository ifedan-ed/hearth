// Talk's two kinds of room (docs/plans/talk-standard.md), on desktop,
// phone and iPhone (WebKit): a direct chat starts Encrypted (no mark); a
// conversation starts Standard (the open lock in the list and header);
// its link lets a signed-in member in with the whole history and a guest
// with no account in under a name; the guest's message reaches the
// owner, named as a guest; the list's search finds a Standard chat's
// message on the server; the details list the guest. Screenshots ts1-ts8.
// And a room's kind is the device's own record: a server that calls an
// Encrypted chat Standard and puts a message in the clear into it gets
// neither the mark, nor the message read, nor an unsealed answer.
import { expect, test, type Browser, type Locator, type Page, type TestInfo } from '@playwright/test'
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
  // The guest's fields are the shared text boxes (.field), never the
  // browser's bare ones: their padding is the design system's.
  const padded = (f: Locator) => f.evaluate((el) => getComputedStyle(el).paddingLeft)
  expect(await padded(guest.getByLabel('Your name'))).toBe('10px')
  await guest.getByLabel('Your name').fill('Gwen Guest')
  await guest.getByRole('button', { name: 'Join' }).click()
  await expect(guest.getByRole('log', { name: 'Messages' }).getByText('Orange juice for the picnic')).toBeVisible()
  expect(await padded(guest.getByRole('textbox', { name: 'Message' }))).toBe('10px')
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

// plainMessage is a message in the clear as a server could forge one
// (docs/talk-format.md, "Standard rooms"), in base64.
function plainMessage(room: number, sender: number, text: string): string {
  const payload = Buffer.from(JSON.stringify({ v: 1, text }))
  const head = Buffer.alloc(54)
  head.write('HRTC', 0, 'latin1')
  head[4] = 1
  head[5] = 1
  head.writeBigInt64BE(BigInt(room), 6)
  head.writeBigInt64BE(BigInt(sender), 18)
  head.fill(9, 38, 54)
  return Buffer.concat([head, payload]).toString('base64')
}

test('an Encrypted chat stays Encrypted whatever the server says', async ({ browser, baseURL }, info) => {
  test.setTimeout(120_000)
  const a = unique(info, 'ska')
  const b = unique(info, 'skb')
  const benName = `Ben ${b}`
  await makeUser(baseURL!, a, { displayName: `Ada ${a}` })
  const benUser = await makeUser(baseURL!, b, { displayName: benName })
  // Ben opens Talk once, so he has keys and Ada's first message is sealed for both.
  const ben = await person(browser, info, b)
  await openTalk(ben.page)
  const ada = await person(browser, info, a)
  await openTalk(ada.page)
  await newFrom(ada.page, 'New chat')
  const dlg = ada.page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Find people').fill(b)
  await dlg.getByRole('option').filter({ hasText: benName }).getByRole('button').click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  const head = ada.page.locator('.talk-room-head')
  await expect(head.getByRole('heading', { name: benName, level: 1 })).toBeVisible()
  await say(ada.page, info, 'Sealed hello')
  // Sent, not only drawn: the message shows while it is still in the
  // outbox, and a reload before it left would leave the chat without it
  // (seen on the test machine: the page loaded again 50 ms after Send).
  await expect(ada.page.locator('.talk-msg:not(.pending)').filter({ hasText: 'Sealed hello' })).toBeVisible()
  const rooms = await (await ada.page.request.get('/api/v1/talk/rooms')).json() as { rooms: { id: number; kind: string; standard: boolean; lastSeq: number }[] }
  const room = rooms.rooms.find((r) => r.kind === 'direct')!
  expect(room.standard).toBe(false)

  // From here the server lies to Ada's device: every room is "standard",
  // and the chat's pages end with a message in the clear in Ben's name.
  await ada.page.route(/\/api\/v1\/talk\/rooms(\?.*)?$/, async (route) => {
    if (route.request().method() !== 'GET') return route.fallback()
    const res = await route.fetch()
    const list = await res.json() as { rooms: { standard: boolean }[] }
    for (const r of list.rooms) r.standard = true
    await route.fulfill({ response: res, json: list })
  })
  await ada.page.route(/\/api\/v1\/talk\/rooms\/\d+\/messages(\?.*)?$/, async (route) => {
    if (route.request().method() !== 'GET' || route.request().url().includes('after=')) return route.fallback()
    const res = await route.fetch()
    const page = await res.json() as { messages: Record<string, unknown>[] }
    page.messages.unshift({ room: room.id, seq: room.lastSeq + 50, sender: benUser.id, kind: 1, gen: 0, at: new Date().toISOString(), body: plainMessage(room.id, benUser.id, 'Forged by the server') })
    await route.fulfill({ response: res, json: page })
  })
  const sent: string[] = []
  ada.page.on('request', (r) => {
    if (r.method() === 'POST' && /\/talk\/rooms\/\d+\/messages$/.test(new URL(r.url()).pathname)) sent.push((r.postDataJSON() as { body: string }).body)
  })
  // A fresh load: the worker starts again from what the device kept.
  await openTalk(ada.page)
  await ada.page.getByRole('listitem').filter({ hasText: benName }).click()
  await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Sealed hello' })).toBeVisible()
  // No mark, the forged message not read, and what Ada writes still sealed.
  await expect(head.getByRole('img', { name: 'Standard' })).toHaveCount(0)
  await expect(ada.page.getByText('This message could not be opened')).toBeVisible()
  await expect(ada.page.getByText('Forged by the server')).toHaveCount(0)
  await say(ada.page, info, 'Still sealed')
  await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Still sealed' })).toBeVisible()
  await expect.poll(() => sent.length).toBeGreaterThan(0)
  for (const body of sent) expect(Buffer.from(body, 'base64').subarray(0, 4).toString('latin1')).not.toBe('HRTC')
  // Ben reads it: it was sealed for the room as before.
  await ben.page.getByRole('listitem').filter({ hasText: `Ada ${a}` }).click()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'Still sealed' })).toBeVisible({ timeout: 15_000 })
  await shot(ada.page, info, 'ts9-forged-not-opened')

  await Promise.all([ada.ctx.close(), ben.ctx.close()])
})

// Two direct chats with one person, one of each kind (decisions.md, "Two
// direct chats per pair"): New chat with the same person opens the chat
// of the kind chosen, making it the first time; the list shows both
// under the person's name, the Standard one with the open lock and the
// Encrypted one with the closed lock, and so does the other person's.
// Screenshots td1-td3.
test('a Standard and an Encrypted chat with the same person', async ({ browser, baseURL }, info) => {
  test.setTimeout(120_000)
  const a = unique(info, 'dka')
  const b = unique(info, 'dkb')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })
  const ada = await person(browser, info, a)
  await openTalk(ada.page)
  const head = ada.page.locator('.talk-room-head')
  const chatWithBen = async (kind: 'Encrypted' | 'Standard') => {
    if (isPhone(info) && await ada.page.getByRole('button', { name: 'Back to chats' }).isVisible()) {
      await ada.page.getByRole('button', { name: 'Back to chats' }).click()
    }
    await newFrom(ada.page, 'New chat')
    const dlg = ada.page.getByRole('dialog', { name: 'New chat' })
    await dlg.getByLabel('Find people').fill(b)
    await dlg.getByRole('option').filter({ hasText: benName }).getByRole('button').click()
    await dlg.getByRole('tab', { name: kind }).click()
    await expect(dlg.getByRole('tab', { name: kind })).toHaveAttribute('aria-selected', 'true')
    await dlg.getByRole('button', { name: 'Start' }).click()
    await expect(dlg).toBeHidden()
    await expect(head.getByRole('heading', { name: benName, level: 1 })).toBeVisible()
    return Number(new URL(ada.page.url()).pathname.split('/').pop())
  }

  const sealed = await chatWithBen('Encrypted')
  await expect(head.getByRole('img', { name: 'Standard' })).toHaveCount(0)
  await say(ada.page, info, 'Only for us')
  await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Only for us' })).toBeVisible()

  const open = await chatWithBen('Standard')
  expect(open).not.toBe(sealed)
  await expect(head.getByRole('img', { name: 'Standard' })).toBeVisible()
  await say(ada.page, info, 'Searchable plans')
  await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Searchable plans' })).toBeVisible()
  await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Only for us' })).toHaveCount(0)
  await shot(ada.page, info, 'td1-standard-beside-encrypted')

  // Asked again: the chat of that kind, not a third.
  expect(await chatWithBen('Encrypted')).toBe(sealed)
  await expect(head.getByRole('img', { name: 'Standard' })).toHaveCount(0)
  await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Only for us' })).toBeVisible()
  expect(await chatWithBen('Standard')).toBe(open)

  // The list: both under Ben's name, each with its kind's mark.
  if (isPhone(info)) await ada.page.getByRole('button', { name: 'Back to chats' }).click()
  const list = ada.page.getByRole('list', { name: 'Chats' })
  const rows = list.getByRole('listitem').filter({ hasText: benName })
  await expect(rows).toHaveCount(2)
  await expect(list.locator(`a[href="/talk/r/${open}"]`).getByRole('img', { name: 'Standard' })).toBeVisible()
  await expect(list.locator(`a[href="/talk/r/${sealed}"]`).getByRole('img', { name: 'Encrypted' })).toBeVisible()
  await shot(ada.page, info, 'td2-list-both-kinds')

  // Ben sees the same two chats with Ada, each with its own message.
  const ben = await person(browser, info, b)
  await openTalk(ben.page)
  const benList = ben.page.getByRole('list', { name: 'Chats' })
  await expect(benList.getByRole('listitem').filter({ hasText: adaName })).toHaveCount(2)
  await expect(benList.locator(`a[href="/talk/r/${open}"]`).getByRole('img', { name: 'Standard' })).toBeVisible()
  await expect(benList.locator(`a[href="/talk/r/${sealed}"]`).getByRole('img', { name: 'Encrypted' })).toBeVisible()
  await shot(ben.page, info, 'td3-other-side')
  await benList.locator(`a[href="/talk/r/${sealed}"]`).click()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'Only for us' })).toBeVisible({ timeout: 15_000 })

  await Promise.all([ada.ctx.close(), ben.ctx.close()])
})
