// Talk's threads and send later (docs/plans/talk.md, section 4b), between
// two browsers, on desktop, phone and iPhone (WebKit): a reply in a
// thread from a message, the root's chip and unread count, the Threads
// view, "Create a thread" from the + menu; a message sent later from the
// send button's menu, the scheduled messages (edit, send now, delete),
// and one that arrives at its time. Screenshots tt1-tt9.
import { expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

async function person(browser: Browser, info: TestInfo, login: string) {
  const ctx = await browser.newContext({ ...info.project.use })
  const page = await ctx.newPage()
  page.on('console', (m) => m.type() === 'error' && console.log(`[${login}] ${m.text()}`))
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

async function startWith(page: Page, login: string, name: string) {
  await page.getByRole('button', { name: 'New', exact: true }).first().click()
  await page.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Find people').fill(login)
  await dlg.getByRole('option').filter({ hasText: name }).getByRole('button').click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible()
}

// send writes in a composer (the chat's, or a thread's) and sends.
async function send(scope: Page | ReturnType<Page['locator']>, text: string, info: TestInfo) {
  const box = scope.getByRole('textbox', { name: 'Message' })
  await box.fill(text)
  if (isPhone(info)) await scope.getByRole('button', { name: 'Send', exact: true }).click()
  else await box.press('Enter')
}

// action shows a message's buttons (hover on a computer, a tap on a
// phone, nothing hover-only) and presses one.
async function action(page: Page, info: TestInfo, text: string, name: string) {
  const msg = page.locator('.talk-messages .talk-msg').filter({ hasText: text })
  if (isPhone(info)) await msg.locator('.talk-bubble').click({ position: { x: 12, y: 10 } })
  else await msg.locator('.talk-bubble').hover()
  await msg.getByRole('button', { name, exact: true }).click()
}

async function pair(browser: Browser, baseURL: string, info: TestInfo, tag: string) {
  const a = unique(info, `${tag}a`)
  const b = unique(info, `${tag}b`)
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  await makeUser(baseURL, a, { displayName: adaName })
  await makeUser(baseURL, b, { displayName: benName })
  const ada = await person(browser, info, a)
  const ben = await person(browser, info, b)
  await openTalk(ben.page)
  await openTalk(ada.page)
  await startWith(ada.page, b, benName)
  return { ada, ben, adaName, benName }
}

test('talk: retry keeps the quote and a refused outbox reply in its thread', async ({ browser, baseURL }, info) => {
  test.setTimeout(150_000)
  const { ada, ben, adaName } = await pair(browser, baseURL!, info, 'rt')
  try {
    await send(ada.page, 'What time?', info)
    await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
    await action(ben.page, info, 'What time?', 'Reply')
    const messages = /\/talk\/rooms\/\d+\/messages$/
    let attempts = 0
    await ben.page.route(messages, async (route) => {
      if (route.request().method() !== 'POST') return route.continue()
      attempts++
      if (attempts === 3) return route.abort()
      if (attempts === 1 || attempts === 4) return route.fulfill({ status: 403, json: { message: 'Refused' } })
      await route.continue()
    })
    await send(ben.page, 'At noon', info)
    const mine = ben.page.locator('.talk-msg.mine').filter({ hasText: 'At noon' })
    await mine.getByRole('button', { name: 'Retry' }).click()
    await expect(ada.page.locator('.talk-msg').filter({ hasText: 'At noon' }).locator('.talk-quote')).toContainText('What time?')
    await expect(mine).toHaveCount(1)
    await expect(mine).not.toHaveClass(/pending/)

    await action(ben.page, info, 'At noon', 'Reply in thread')
    const panel = ben.page.getByRole('complementary', { name: 'Thread' })
    const lost = ben.page.waitForEvent('requestfailed', r => r.method() === 'POST' && messages.test(r.url()))
    await send(panel, 'Bring lunch', info)
    await lost
    await ben.page.evaluate(() => window.dispatchEvent(new Event('online')))
    const reply = panel.locator('.talk-msg.mine').filter({ hasText: 'Bring lunch' })
    await reply.getByRole('button', { name: 'Retry' }).click()
    await expect(reply).not.toHaveClass(/pending/)
    await expect(reply).toHaveCount(1)
    await action(ada.page, info, 'At noon', 'Reply in thread')
    await expect(ada.page.getByRole('complementary', { name: 'Thread' }).locator('.talk-msg').filter({ hasText: 'Bring lunch' })).toHaveCount(1)
    expect(attempts).toBe(5)
  } finally {
    await Promise.all([ada.ctx.close(), ben.ctx.close()])
  }
})

test('talk: threads, the Threads view and Create a thread', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const { ada, ben, adaName } = await pair(browser, baseURL!, info, 'th')
  await send(ada.page, 'Plan the trip', info)
  await expect(ada.page.locator('.talk-msg.mine').filter({ hasText: 'Plan the trip' })).not.toHaveClass(/pending/)

  // Ben replies in a thread from the message.
  await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
  await action(ben.page, info, 'Plan the trip', 'Reply in thread')
  const panel = ben.page.getByRole('complementary', { name: 'Thread' })
  await expect(panel.locator('.talk-msg').filter({ hasText: 'Plan the trip' })).toBeVisible()
  await send(panel, 'May works for me', info)
  await expect(panel.locator('.talk-msg.mine').filter({ hasText: 'May works for me' })).not.toHaveClass(/pending/)
  await shot(ben.page, info, 'tt1-thread-panel')
  // The reply is the thread's, not the chat's.
  await expect(ben.page.locator('.talk-messages .talk-msg').filter({ hasText: 'May works for me' })).toHaveCount(0)

  // Ada sees the root's chip with one unread, and the Threads row's count;
  // the chat's own unread is untouched.
  const chip = ada.page.locator('.talk-thread-chip')
  await expect(chip).toContainText('1 reply')
  await expect(chip.locator('.talk-unread')).toHaveText('1')
  if (isPhone(info)) await ada.page.getByRole('button', { name: 'Back to chats' }).click()
  const threadsRow = ada.page.getByRole('link', { name: /Threads/ })
  await expect(threadsRow.locator('.talk-unread')).toHaveText('1')
  await shot(ada.page, info, 'tt2-threads-row')
  await threadsRow.click()
  const item = ada.page.getByRole('list', { name: 'Threads' }).getByRole('listitem').filter({ hasText: 'Plan the trip' })
  await expect(item).toContainText('1 reply')
  await shot(ada.page, info, 'tt3-threads-view')
  await item.click()
  const adaPanel = ada.page.getByRole('complementary', { name: 'Thread' })
  await expect(adaPanel.locator('.talk-msg').filter({ hasText: 'May works for me' })).toBeVisible()
  // Opened: read, the counts gone.
  await adaPanel.getByRole('button', { name: 'Close sidebar' }).click()
  await expect(ada.page.locator('.talk-thread-chip .talk-unread')).toHaveCount(0)
  // Ada's reply reaches Ben's open panel live.
  await action(ada.page, info, 'Plan the trip', 'Reply in thread')
  await send(ada.page.getByRole('complementary', { name: 'Thread' }), 'Booking now', info)
  await expect(panel.locator('.talk-msg').filter({ hasText: 'Booking now' })).toBeVisible()
  await expect(ben.page.locator('.talk-thread-chip')).toContainText('2 replies')
  await ada.page.getByRole('complementary', { name: 'Thread' }).getByRole('button', { name: 'Close sidebar' }).click()

  // Create a thread from the + menu: a title and a first message.
  await ada.page.getByRole('button', { name: 'Add', exact: true }).click()
  await ada.page.getByRole('menuitem', { name: 'Create a thread' }).click()
  const made = ada.page.getByRole('complementary', { name: 'New thread' })
  await made.getByLabel('Thread title').fill('Packing list')
  await made.getByRole('textbox', { name: 'Message' }).fill('What do we bring?')
  await shot(ada.page, info, 'tt4-new-thread')
  await made.getByRole('button', { name: 'Create' }).click()
  const opened = ada.page.getByRole('complementary', { name: 'Thread' })
  await expect(opened.getByRole('heading', { name: 'Packing list' })).toBeVisible()
  await expect(ben.page.locator('.talk-msg-title').filter({ hasText: 'Packing list' })).toBeVisible()
  await shot(ben.page, info, 'tt5-thread-title')
  for (const p of [ada, ben]) await p.ctx.close()
})

test('talk: send later, the scheduled messages, and one arriving at its time', async ({ browser, baseURL }, info) => {
  test.setTimeout(240_000)
  const { ada, ben, adaName } = await pair(browser, baseURL!, info, 'sl')
  await send(ada.page, 'Hello', info)
  await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'Hello' })).toBeVisible()

  // The send button's menu: times in the person's zone and a custom one.
  const box = ada.page.getByRole('textbox', { name: 'Message' })
  await box.fill('See you tomorrow')
  await ada.page.getByRole('button', { name: 'Send later' }).click()
  const tomorrow = ada.page.getByRole('menuitem', { name: /^Tomorrow, / })
  await expect(tomorrow).toBeVisible()
  await expect(ada.page.getByRole('menuitem', { name: 'Custom time' })).toBeVisible()
  await shot(ada.page, info, 'tt6-send-later-menu')
  await tomorrow.click()
  await expect(box).toHaveValue('')
  const bar = ada.page.getByRole('button', { name: '1 scheduled message' })
  await expect(bar).toBeVisible()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'See you tomorrow' })).toHaveCount(0)

  // The scheduled messages: edit the text, then send now.
  await bar.click()
  const list = ada.page.getByRole('complementary', { name: 'Scheduled messages' })
  await expect(list.getByText('See you tomorrow')).toBeVisible()
  await shot(ada.page, info, 'tt7-scheduled')
  await list.getByRole('button', { name: 'Edit' }).click()
  await list.getByRole('textbox', { name: 'Message' }).fill('See you tomorrow at nine')
  await list.getByRole('button', { name: 'Save' }).click()
  await expect(list.getByText('See you tomorrow at nine')).toBeVisible()
  await list.getByRole('button', { name: 'Send now' }).click()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'See you tomorrow at nine' })).toBeVisible()
  await expect(list.getByText('No scheduled messages')).toBeVisible()
  // The panel is a page on a phone: closed to write again.
  await list.getByRole('button', { name: 'Close sidebar' }).click()

  // Another, deleted.
  await box.fill('Never mind')
  await ada.page.getByRole('button', { name: 'Send later' }).click()
  await ada.page.getByRole('menuitem', { name: /^Tomorrow, / }).click()
  await ada.page.getByRole('button', { name: '1 scheduled message' }).click()
  await expect(list.getByText('Never mind')).toBeVisible()
  await list.getByRole('button', { name: 'Delete' }).click()
  await ada.page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await expect(list.getByText('No scheduled messages')).toBeVisible()
  await list.getByRole('button', { name: 'Close sidebar' }).click()

  // A custom time a little ahead: it arrives in Ben's chat by itself.
  // The field has minutes, so the time is the next whole minute at least
  // 20 seconds away, in Ada's zone (the browser's here); the wait is real
  // time on the server's clock, which releases it from its jobs process.
  await box.fill('Right on time')
  await ada.page.getByRole('button', { name: 'Send later' }).click()
  await ada.page.getByRole('menuitem', { name: 'Custom time' }).click()
  const custom = ada.page.getByRole('dialog', { name: 'Send later' })
  const when = await ada.page.evaluate(() => {
    const t = new Date(Date.now() + 20_000)
    t.setSeconds(0, 0)
    t.setMinutes(t.getMinutes() + 1)
    const p = (n: number) => String(n).padStart(2, '0')
    return { value: `${t.getFullYear()}-${p(t.getMonth() + 1)}-${p(t.getDate())}T${p(t.getHours())}:${p(t.getMinutes())}`, at: t.getTime() }
  })
  await custom.getByLabel('Date and time').fill(when.value)
  await shot(ada.page, info, 'tt8-custom-time')
  await custom.getByRole('button', { name: 'Schedule' }).click()
  await expect(ada.page.getByRole('button', { name: '1 scheduled message' })).toBeVisible()
  const arrived = ben.page.locator('.talk-msg').filter({ hasText: 'Right on time' })
  await expect(arrived).toHaveCount(0)
  await expect(arrived).toBeVisible({ timeout: Math.max(0, when.at - Date.now()) + 75_000 })
  expect(Date.now()).toBeGreaterThanOrEqual(when.at - 2_000)
  await expect(ada.page.getByRole('button', { name: /scheduled message/ })).toHaveCount(0)
  await shot(ben.page, info, 'tt9-arrived')
  for (const p of [ada, ben]) await p.ctx.close()
})

// The messages are true and sealed; what the server says of them is not
// (docs/talk-format.md, "What a reader checks"): who wrote it, which chat
// it is of, which message it answers. None is shown as the server says.
test('talk: a sealed message is not shown as another person\'s, in another chat or as another answer', async ({ browser, baseURL }, info) => {
  test.setTimeout(150_000)
  const { ada, ben, adaName, benName } = await pair(browser, baseURL!, info, 'hc')
  type Wire = { room: number; seq: number; sender: number; kind: number; ref?: number; [k: string]: unknown }
  const said = (text: string) => ada.page.locator('.talk-messages .talk-msg').filter({ hasText: text })
  const idOf = () => Number(new URL(ada.page.url()).pathname.split('/').pop())
  const get = async (path: string) => (await (await ada.page.request.get(`/api/v1/talk/rooms/${path}`)).json() as { messages: Wire[] }).messages
  const written = async (room: number) => (await get(`${room}/messages?limit=50`)).filter((m) => m.kind === 1).sort((x, y) => x.seq - y.seq)
  await expect.poll(idOf).toBeGreaterThan(0)
  const chat = idOf()
  await send(ada.page, 'Shall we sell?', info)
  await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'Shall we sell?' })).toBeVisible()
  await send(ben.page, 'Certainly not', info)
  await expect(said('Certainly not')).toBeVisible()
  await action(ben.page, info, 'Shall we sell?', 'Reply in thread')
  await send(ben.page.getByRole('complementary', { name: 'Thread' }), 'Only the old ones', info)
  await expect.poll(async () => (await written(chat)).length).toBe(2)
  const [question, answer] = await written(chat)
  const replies = async () => (await get(`${chat}/threads/${question.seq}?after=0&limit=50`)).filter((m) => m.ref === question.seq)
  await expect.poll(async () => (await replies()).length).toBe(1)
  const [reply] = await replies()

  // A second encrypted chat, Ada's own.
  if (isPhone(info)) await ada.page.getByRole('button', { name: 'Back to chats' }).click()
  await ada.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.page.getByRole('menuitem', { name: 'Note to self' }).click()
  await expect(ada.page.getByRole('heading', { name: 'Note to self', level: 1 })).toBeVisible()
  const own = idOf()
  await send(ada.page, 'Sell the boat', info)
  await expect.poll(async () => (await written(own)).length).toBe(1)
  const [note] = await written(own)

  let messages: Wire[] = []
  await ada.page.route(new RegExp(`/api/v1/talk/rooms/${chat}/messages(\\?.*)?$`), async (route) => {
    if (route.request().method() !== 'GET' || route.request().url().includes('after=')) return route.fallback()
    const res = await route.fetch()
    await route.fulfill({ response: res, json: { ...await res.json() as object, messages, more: false } })
  })
  const show = async (say: Wire[]) => {
    messages = say
    await ada.page.goto(`/talk/r/${chat}`)
    await expect(ada.page.locator('.talk-messages .talk-msg')).toHaveCount(say.length)
  }
  const unread = ada.page.locator('.talk-messages').getByText('This message could not be opened')

  // As they are, they open.
  await show([answer, question])
  await expect(said('Certainly not')).toBeVisible()
  await expect(unread).toHaveCount(0)

  // Ben's reply in the thread as his word in the chat; Ada's note as of
  // this chat, and as what it is; Ben's words as Ada's.
  await show([
    { ...reply, ref: undefined, seq: question.seq + 53 }, { ...note, seq: question.seq + 52 }, { ...note, room: chat, seq: question.seq + 51 },
    { ...answer, sender: question.sender }, question,
  ])
  await expect(said('Shall we sell?')).toBeVisible()
  await expect(unread).toHaveCount(4)
  for (const text of ['Certainly not', 'Sell the boat', 'Only the old ones']) await expect(said(text)).toHaveCount(0)
  await shot(ada.page, info, 'tt10-not-as-the-server-says')

  // The list's line likewise.
  await ada.page.route(/\/api\/v1\/talk\/rooms(\?.*)?$/, async (route) => {
    if (route.request().method() !== 'GET') return route.fallback()
    const res = await route.fetch()
    const list = await res.json() as { rooms: { id: number; last?: Wire }[] }
    for (const r of list.rooms) if (r.id === chat) r.last = note
    await route.fulfill({ response: res, json: list })
  })
  await openTalk(ada.page)
  const line = ada.page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: benName })
  await expect(line).toContainText('Message')
  await expect(line).not.toContainText('Sell the boat')
  await Promise.all([ada.ctx.close(), ben.ctx.close()])
})
