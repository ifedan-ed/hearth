// Talk: two people chat with nothing asked about keys, on every project
// (desktop, phone, iPhone in WebKit). Covers: the first visit making keys
// silently, a chat started with someone who has no keys yet (pending,
// answered by the other device), live delivery, typing and presence, read
// state, a new device reading all history with one unlock request and no
// dialog, a reload with no unlock request, sign-out leaving no keys, and
// the speed budgets of docs/plans/talk.md section 8 that a browser
// measures. Screenshots t0-t9.
import { existsSync } from 'node:fs'
import { expect, test, type Browser, type Page } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, openDetails, password, section, shot, signIn, signedIn, unique, uploadFile, watchPolicy } from './helpers'

// A person in their own browser context, signed in, with every request
// to Talk's unlock route counted and any dialog failing the test.
async function person(browser: Browser, info: Parameters<typeof shot>[1], login: string) {
  const ctx = await browser.newContext({ ...info.project.use })
  const page = await ctx.newPage()
  const unlocks: string[] = []
  page.on('request', (r) => {
    if (r.url().includes('/api/v1/talk/unlock')) unlocks.push(r.url())
  })
  // The page's errors, printed: a failure in WebKit's worker shows here.
  page.on('console', (m) => m.type() === 'error' && console.log(`[${login}] ${m.text()}`))
  page.on('pageerror', (e) => console.log(`[${login}] ${e.message}`))
  page.on('dialog', (d) => {
    throw new Error(`a dialog appeared: ${d.message()}`)
  })
  await signIn(page, login, password)
  await signedIn(page)
  return { ctx, page, unlocks }
}

// openTalk opens Talk and waits for the list.
async function openTalk(page: Page) {
  await page.goto('/talk')
  await expect(page.getByRole('list', { name: 'Chats' }).or(page.getByText('No chats yet'))).toBeVisible()
}

// No key, recovery or verify prompt anywhere on the way.
async function nothingAsked(page: Page) {
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(page.getByText(/recovery key|passphrase|verify this device|encryption key/i)).toHaveCount(0)
}

async function sendText(page: Page, text: string, info: Parameters<typeof isPhone>[0]) {
  const box = page.getByRole('textbox', { name: 'Message' })
  await box.fill(text)
  if (isPhone(info)) await page.getByRole('button', { name: 'Send', exact: true }).click()
  else await box.press('Enter')
}

test('talk: chat with nothing asked, live, on a new device too', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const a = unique(info, 'ta')
  const b = unique(info, 'tb')
  // Display names carry the login, so a search finds one person whatever
  // other runs left in the database.
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })

  const ada = await person(browser, info, a)
  const policy = watchPolicy(ada.page)
  await openTalk(ada.page)
  await nothingAsked(ada.page)
  await expect(ada.page.getByText('No chats yet')).toBeVisible()
  await shot(ada.page, info, 't0-talk-empty')

  // A chat with Ben, who has never opened Talk.
  await newFrom(ada.page, 'New chat')
  const dlg = ada.page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Find people').fill(b)
  await dlg.getByRole('option').filter({ hasText: benName }).getByRole('button').click()
  await shot(ada.page, info, 't1-new-chat')
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(ada.page.getByRole('heading', { name: benName, level: 1 })).toBeVisible()

  // Sending shows the message in the same frame as the key press.
  const sameFrame = await ada.page.evaluate(() => new Promise<boolean>((resolve) => {
    const box = document.querySelector<HTMLTextAreaElement>('textarea[aria-label="Message"]')!
    box.value = 'Hello Ben, this is our first chat'
    box.dispatchEvent(new Event('input', { bubbles: true }))
    const before = document.querySelectorAll('.talk-msg').length
    let frames = 0
    const tick = () => {
      if (document.querySelectorAll('.talk-msg').length > before) return resolve(frames === 0)
      if (++frames > 10) return resolve(false)
      requestAnimationFrame(tick)
    }
    box.form!.requestSubmit()
    requestAnimationFrame(tick)
  }))
  expect(sameFrame, 'the message shows in the frame of the send').toBe(true)
  const failed = ada.page.locator('.talk-msg.mine .talk-failed')
  if (await failed.count()) console.log('not sent:', await failed.first().getAttribute('title'))
  await expect(ada.page.locator('.talk-msg.mine').filter({ hasText: 'Hello Ben' })).not.toHaveClass(/pending/)
  await shot(ada.page, info, 't2-first-message')

  // Ben opens Talk: his keys are made unasked; Ada's open tab gives him
  // the chat's keys, and he reads her message.
  const ben = await person(browser, info, b)
  await openTalk(ben.page)
  await nothingAsked(ben.page)
  const row = ben.page.getByRole('listitem').filter({ hasText: adaName })
  await expect(row).toContainText('Hello Ben', { timeout: 20_000 })
  await expect(row.locator('.talk-unread')).toHaveText('1')
  await shot(ben.page, info, 't3-list-unread')
  await row.click()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'Hello Ben, this is our first chat' })).toBeVisible()
  await expect(row.locator('.talk-unread')).toHaveCount(0)

  // Presence and typing reach Ada live; then Ben's answer.
  await expect(ada.page.locator('.talk-room-sub')).toHaveText('Online')
  await ben.page.getByRole('textbox', { name: 'Message' }).pressSequentially('Hi Ada')
  await expect(ada.page.locator('.talk-room-sub')).toHaveText('typing…')
  await shot(ada.page, info, 't4-typing')
  await ben.page.getByRole('textbox', { name: 'Message' }).fill('')
  await sendText(ben.page, 'Hi Ada! **Bold** and a link https://example.org', info)
  await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Hi Ada!' })).toBeVisible()
  // His message takes "typing…" away, and the next one, begun at once,
  // brings it back; then it goes by itself.
  await expect(ada.page.locator('.talk-room-sub')).toHaveText('Online', { timeout: 1_000 })
  await ben.page.getByRole('textbox', { name: 'Message' }).pressSequentially('And')
  await expect(ada.page.locator('.talk-room-sub')).toHaveText('typing…', { timeout: 1_500 })
  await expect(ada.page.locator('.talk-room-sub')).toHaveText('Online', { timeout: 8_000 })
  await ben.page.getByRole('textbox', { name: 'Message' }).fill('')
  await expect(ada.page.locator('.talk-msg strong').filter({ hasText: 'Bold' })).toBeVisible()
  await shot(ben.page, info, 't5-conversation')
  await shot(ada.page, info, 't5-conversation-other')

  // Ada on a new device: signed in with her password, every message there,
  // one unlock request, nothing asked.
  const ada2 = await person(browser, info, a)
  await openTalk(ada2.page)
  await nothingAsked(ada2.page)
  await ada2.page.getByRole('listitem').filter({ hasText: benName }).click()
  await expect(ada2.page.locator('.talk-msg').filter({ hasText: 'Hello Ben, this is our first chat' })).toBeVisible()
  await expect(ada2.page.locator('.talk-msg').filter({ hasText: 'Hi Ada!' })).toBeVisible()
  expect(ada2.unlocks.length, 'one unlock on a new device').toBe(1)
  await shot(ada2.page, info, 't6-new-device')

  // A reload, and a second tab: no unlock request; the keys were kept.
  await ada2.page.reload()
  await expect(ada2.page.locator('.talk-msg').filter({ hasText: 'Hi Ada!' })).toBeVisible()
  const tab = await ada2.ctx.newPage()
  let tabUnlocks = 0
  tab.on('request', (r) => r.url().includes('/talk/unlock') && tabUnlocks++)
  await openTalk(tab)
  await expect(tab.getByRole('listitem').filter({ hasText: benName })).toContainText('Hi Ada!')
  expect(ada2.unlocks.length + tabUnlocks, 'no unlock on reload or a second tab').toBe(1)
  await tab.close()

  // Sign-out leaves no Talk keys in the browser.
  await ada2.page.goto('/')
  await ada2.page.getByRole('button', { name: 'Account menu' }).click()
  await ada2.page.getByRole('dialog', { name: 'Account' }).getByRole('button', { name: 'Sign out' }).click()
  await expect(ada2.page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  await expect.poll(() => ada2.page.evaluate(async () => (await indexedDB.databases()).some((d) => d.name === 'hearth-talk'))).toBe(false)

  // Phone: the list and the chat are two screens; back returns.
  if (isPhone(info)) {
    await expect(ben.page.getByRole('list', { name: 'Chats' })).toBeHidden()
    await ben.page.getByRole('button', { name: 'Back to chats' }).click()
    await expect(ben.page.getByRole('list', { name: 'Chats' })).toBeVisible()
    await shot(ben.page, info, 't7-phone-list')
  }

  // The chat's details.
  await ada.page.getByRole('button', { name: 'Chat details' }).click()
  await expect(ada.page.getByRole('complementary').getByText(benName).first()).toBeVisible()
  await shot(ada.page, info, 't8-details')

  expect(policy, 'no policy violations').toEqual([])
  for (const p of [ada, ben, ada2]) await p.ctx.close()
})

// newFrom opens one of the chat list's New menu's items.
async function newFrom(page: Page, item: string) {
  await page.getByRole('button', { name: 'New', exact: true }).first().click()
  await page.getByRole('menuitem', { name: item }).click()
}

// startWith opens a direct chat with someone found by their login.
async function startWith(page: Page, login: string, name: string) {
  await newFrom(page, 'New chat')
  const dlg = page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Find people').fill(login)
  await dlg.getByRole('option').filter({ hasText: name }).getByRole('button').click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible()
}

// reactTo opens a message's reactions (a hover on a computer, a tap on a
// phone, where nothing is hover-only) and picks emoji from the quick row.
async function reactTo(page: Page, info: Parameters<typeof isPhone>[0], text: string, emoji: string) {
  const msg = page.locator('.talk-msg').filter({ hasText: text })
  if (isPhone(info)) await msg.locator('.talk-bubble').click()
  else await msg.locator('.talk-bubble').hover()
  await msg.getByRole('button', { name: 'React' }).click()
  const picker = page.getByRole('dialog', { name: 'React' })
  await picker.getByRole('group', { name: 'Quick reactions' }).getByRole('button', { name: emoji }).click()
  await expect(picker).toHaveCount(0)
}

// Reactions and the emoji picker: a reaction given in one browser shows
// in the other at once, both people's count together, a second press
// takes it back, and a reaction is never an unread message. The picker
// is its own chunk, fetched only when first wanted. Screenshots t10-t12.
test('talk: reactions live between two browsers, and the emoji picker', async ({ browser, baseURL }, info) => {
  test.setTimeout(150_000)
  const a = unique(info, 'ra')
  const b = unique(info, 'rb')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })
  const ada = await person(browser, info, a)
  const ben = await person(browser, info, b)
  await openTalk(ben.page)
  await openTalk(ada.page)
  const chunks: string[] = []
  ada.page.on('request', (r) => /\/Picker-[\w-]+\.js$/.test(r.url()) && chunks.push(r.url()))
  await startWith(ada.page, b, benName)
  await sendText(ada.page, 'Lunch at one?', info)
  await expect(ada.page.locator('.talk-msg.mine').filter({ hasText: 'Lunch at one?' })).not.toHaveClass(/pending/)
  expect(chunks, 'the picker is not fetched with the screen').toEqual([])

  // Ben reacts; Ada sees it at once.
  await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'Lunch at one?' })).toBeVisible()
  await reactTo(ben.page, info, 'Lunch at one?', '👍')
  const adaChip = ada.page.locator('.talk-msg').filter({ hasText: 'Lunch at one?' }).getByRole('button', { name: '👍 1' })
  await expect(adaChip).toBeVisible()
  await expect(adaChip).toHaveAttribute('aria-pressed', 'false')
  await shot(ben.page, info, 't10-reacted')
  // Ada adds hers by the chip: two, pressed for her, and Ben sees two.
  await adaChip.click()
  await expect(ada.page.getByRole('button', { name: '👍 2' })).toHaveAttribute('aria-pressed', 'true')
  await expect(ben.page.getByRole('button', { name: '👍 2' })).toBeVisible()
  // Ben takes his back: one again, on both sides.
  await ben.page.getByRole('button', { name: '👍 2' }).click()
  await expect(ada.page.getByRole('button', { name: '👍 1' })).toHaveAttribute('aria-pressed', 'true')
  await expect(ben.page.getByRole('button', { name: '👍 1' })).toHaveAttribute('aria-pressed', 'false')
  await shot(ada.page, info, 't11-reactions')
  // One's own messages on the soft brand fill, others' neutral: both themes.
  await ada.page.emulateMedia({ colorScheme: 'dark' })
  await shot(ada.page, info, 't11-reactions-dark')
  await ada.page.emulateMedia({ colorScheme: 'light' })

  // A reaction is no unread message: Ben on his list, Ada reacts again.
  await ben.page.goto('/talk')
  const row = ben.page.getByRole('listitem').filter({ hasText: adaName })
  await expect(row).toContainText('Lunch at one?')
  await reactTo(ada.page, info, 'Lunch at one?', '😂')
  await expect(ada.page.getByRole('button', { name: '😂 1' })).toBeVisible()
  await ben.page.waitForTimeout(500)
  await expect(row.locator('.talk-unread')).toHaveCount(0)
  await expect(row).toContainText('Lunch at one?')

  // The composer's picker: found by name, Enter puts it at the caret.
  const box = ada.page.getByRole('textbox', { name: 'Message' })
  await box.fill('Yes ')
  await ada.page.getByRole('button', { name: 'Emoji', exact: true }).click()
  const picker = ada.page.getByRole('dialog', { name: 'Emoji' })
  await expect(picker.getByRole('button', { name: 'grinning face', exact: true })).toBeVisible()
  await shot(ada.page, info, 't12-emoji-picker-all')
  await picker.getByRole('searchbox', { name: 'Search emoji' }).fill('rocket')
  await expect(picker.getByRole('button', { name: 'rocket' })).toBeVisible()
  await shot(ada.page, info, 't12-emoji-picker-found')
  await picker.getByRole('button', { name: 'rocket' }).click()
  await expect(box).toHaveValue('Yes 🚀')
  await sendText(ada.page, 'Yes 🚀', info)
  await expect(row).toContainText('Yes 🚀')
  // Reload: the reactions come back from the history as they were.
  await ada.page.reload()
  await expect(ada.page.getByRole('button', { name: '👍 1' })).toHaveAttribute('aria-pressed', 'true')
  await expect(ada.page.getByRole('button', { name: '😂 1' })).toBeVisible()
  for (const p of [ada, ben]) await p.ctx.close()
})

// The Copilot in a chat (decisions.md, "The Copilot in a Talk room"):
// off by default, so "@Copilot" in an ordinary chat sends nothing at all
// (not the message, not a request to the Copilot); let in from the
// chat's details, it is marked in the header for both people, the
// switch is a line in the chat, and a question gets the Copilot's answer
// from the asker's device, read live by the other. Needs the stand-in
// model (E2E_COPILOT_STANDIN=1). Screenshots t13-t15.
test('talk: the Copilot answers in a chat it is in and nowhere else', async ({ browser, baseURL }, info) => {
  test.skip(!process.env.E2E_COPILOT_STANDIN, 'needs the stand-in model: E2E_COPILOT_STANDIN=1')
  test.setTimeout(150_000)
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('POST', '/auth/confirm', { password: adminPassword() })
  await admin.call('PUT', '/admin/copilot', { enabled: true, office: false, model: process.env.E2E_COPILOT_MODEL || 'standin' })
  await admin.dispose()
  const a = unique(info, 'ca')
  const b = unique(info, 'cb')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })
  const ada = await person(browser, info, a)
  const ben = await person(browser, info, b)
  const asks: string[] = []
  ada.page.on('request', (r) => r.url().includes('/copilot/ask') && asks.push(r.url()))
  await openTalk(ben.page)
  await openTalk(ada.page)
  await startWith(ada.page, b, benName)
  await sendText(ada.page, 'The report is due Friday', info)
  await expect(ada.page.locator('.talk-msg.mine').filter({ hasText: 'The report is due Friday' })).not.toHaveClass(/pending/)

  // An ordinary chat: refused on the device, nothing sent anywhere.
  const before = await ada.page.locator('.talk-msg').count()
  await sendText(ada.page, '@Copilot summarise', info)
  await expect(ada.page.getByRole('status').filter({ hasText: 'Copilot is off in this chat' })).toBeVisible()
  await expect(ada.page.getByRole('textbox', { name: 'Message' })).toHaveValue('@Copilot summarise')
  expect(await ada.page.locator('.talk-msg').count()).toBe(before)
  expect(asks).toEqual([])
  await expect(ada.page.locator('.talk-copilot-mark')).toHaveCount(0)
  await shot(ada.page, info, 't13-copilot-off')

  // Let in from the details: marked for both, a line in the chat.
  await ada.page.getByRole('button', { name: 'Chat details' }).click()
  await ada.page.getByRole('switch', { name: 'Copilot' }).click()
  await expect(ada.page.locator('.talk-copilot-mark')).toBeVisible()
  if (isPhone(info)) await ada.page.getByRole('button', { name: 'Close sidebar' }).click()
  else await ada.page.getByRole('button', { name: 'Chat details' }).click()
  await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
  await expect(ben.page.locator('.talk-copilot-mark')).toBeVisible()
  await expect(ben.page.getByRole('note').filter({ hasText: `${adaName} turned Copilot on` })).toBeVisible()
  await expect(ada.page.getByRole('note').filter({ hasText: 'You turned Copilot on' })).toBeVisible()

  // Asked: the answer is written into the chat, read live by Ben.
  await sendText(ada.page, '@Copilot summarise', info)
  const answer = ada.page.locator('.talk-msg.bot').filter({ hasText: 'You asked: summarise' })
  await expect(answer).toBeVisible({ timeout: 20_000 })
  await expect(answer).not.toHaveClass(/pending/)
  await expect(answer).toContainText('asked by you')
  // The stand-in says how many messages it was given: the two before it
  // and the question itself.
  await expect(answer).toContainText('Copilot read 2 messages')
  expect(asks.length).toBe(1)
  const benAnswer = ben.page.locator('.talk-msg.bot').filter({ hasText: 'You asked: summarise' })
  await expect(benAnswer).toContainText(`asked by ${adaName}`)
  await shot(ada.page, info, 't14-copilot-answer')
  await shot(ben.page, info, 't15-copilot-answer-other')
  for (const p of [ada, ben]) await p.ctx.close()
})

// A 160x120 checkered PNG: GIPHY's stand-in media, a sticker and a comic
// (a picture one can see in the screenshots).
const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAKAAAAB4CAIAAAD6wG44AAABO0lEQVR42u3csQkAIAxFwUyUfd3EPZzF3hVCihRyYP/hXRuMXKf97s72szuzG0IDFhqw0IABA7YL2C5gu4ABCw1YaMBCA7YL2C5gu4ABCw1YaMBCAwY8CizW37uAAQsNWGjAgAHbBWwXsF3AgIUGLDRgoQHbBWwXsF3AgIUGLDRgoQEDngUWy1Wl0ICFBgwYsF3AdgHbBQxYaMBCAxYasF3AdgHbBQxYaMBCAxYaMGDAdv2TZddVpV3AgIUGLDRgoQHbBWwXsF3AgIUGLDRgoQHbBWwXsF3AgIUGLDRgof2TBclVpV3AdgHbBQxYaMBCAxYasF3AdgHbBQxYaMBCAxYaMGDAdgHbBQxYaP9kieWqUmjAgAHbBWwXsF3AgIUGLDRgoQHbBWwXsF3AgIUGLDRgoQEDBmwXsN3Se3X+qxBTenhmAAAAAElFTkSuQmCC', 'base64')

// standInGiphy answers GIPHY's API and media hosts for a page: the
// browser talks to GIPHY itself (GIPHY's rules), so the test stands in
// for GIPHY there; nothing leaves the machine.
async function standInGiphy(page: Page) {
  const item = (id: string, title: string) => ({
    id, title, url: `https://giphy.com/gifs/${id}`,
    images: {
      fixed_height: { webp: `https://media1.giphy.com/media/${id}/200.webp`, width: '200', height: '150' },
      fixed_height_small: { webp: `https://media1.giphy.com/media/${id}/100.webp`, width: '100', height: '75' },
    },
  })
  await page.route('https://api.giphy.com/**', (r) => {
    const q = new URL(r.request().url()).searchParams.get('q') ?? ''
    return r.fulfill({ json: { data: q ? [item('catdance', `Cat ${q}`)] : [item('wave', 'Wave'), item('nod', 'Nod')] } })
  })
  await page.route('https://*.giphy.com/media/**', (r) => r.fulfill({ body: PNG, contentType: 'image/png' }))
}

// GIFs, stickers and xkcd (decisions.md, "Talk: GIFs, stickers and
// xkcd"): GIPHY searched and loaded by the browser from GIPHY (here a
// stand-in), the message naming GIPHY's address; a pack's sticker and an
// xkcd comic sealed on the device and opened by the other member's.
// xkcd's index is the server's (TestTalkXkcd); here its answers stand in.
// Screenshots t16-t19.
test('talk: GIFs, stickers and xkcd arrive in the chat', async ({ browser, baseURL }, info) => {
  test.setTimeout(150_000)
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('POST', '/auth/confirm', { password: adminPassword() })
  await admin.call('PUT', '/admin/talk/gifs', { on: true })
  const tag = unique(info, 'pk')
  const pack = (await admin.call('POST', '/admin/talk/packs', { name: `Pack ${tag}` })) as { id: number }
  await admin.raw('POST', `/admin/talk/packs/${pack.id}/stickers?name=Wave${tag}&w=160&h=120`, PNG, 'application/octet-stream')
  const a = unique(info, 'ga')
  const b = unique(info, 'gb')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })
  const ada = await person(browser, info, a)
  const ben = await person(browser, info, b)
  for (const p of [ada, ben]) await standInGiphy(p.page)
  await ada.page.route('**/api/v1/talk/xkcd?q=*', (r) => r.fulfill({ json: { comics: [{ num: 927, title: 'Standards', alt: 'Fortunately, the charging one has been solved now.' }] } }))
  await ada.page.route('**/api/v1/talk/xkcd/927/picture', (r) => r.fulfill({ body: PNG, contentType: 'image/png' }))
  await openTalk(ben.page)
  await openTalk(ada.page)
  await startWith(ada.page, b, benName)
  await sendText(ada.page, 'Look', info)
  await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()

  // A GIF: searched on GIPHY, sent, drawn from GIPHY on both sides.
  await ada.page.getByRole('button', { name: 'GIFs and stickers' }).click()
  const picker = ada.page.getByRole('dialog', { name: 'GIFs and stickers' })
  await expect(picker.getByRole('listitem', { name: 'Wave' })).toBeVisible()
  await expect(picker.getByText('Powered by GIPHY')).toBeVisible()
  await picker.getByRole('searchbox', { name: 'Search' }).fill('dance')
  await expect(picker.getByRole('listitem', { name: 'Cat dance' })).toBeVisible()
  await shot(ada.page, info, 't16-gif-picker')
  await picker.getByRole('listitem', { name: 'Cat dance' }).click()
  const gif = ben.page.locator('.talk-gif img')
  await expect(gif).toHaveAttribute('src', 'https://media1.giphy.com/media/catdance/200.webp')
  await expect(ben.page.locator('.talk-gif')).toContainText('via GIPHY')
  // The chat list's line (beside the chat on a computer; its own screen on a phone).
  if (!isPhone(info)) await expect(ben.page.getByRole('listitem').filter({ hasText: adaName })).toContainText('GIF')
  await shot(ben.page, info, 't17-gif')

  // A pack's sticker: sealed on Ada's device, opened on Ben's.
  await ada.page.getByRole('button', { name: 'GIFs and stickers' }).click()
  await picker.getByRole('tab', { name: 'Stickers' }).click()
  await picker.getByRole('region', { name: `Pack ${tag}` }).getByRole('button', { name: `Wave${tag}` }).click()
  await expect(picker).toHaveCount(0)
  const sticker = ben.page.locator('img.talk-pic[alt="Wave' + tag + '"]')
  await expect(sticker).toHaveAttribute('src', /^blob:/)
  expect(await sticker.evaluate((img: HTMLImageElement) => img.complete && img.naturalWidth)).toBe(160)
  await shot(ben.page, info, 't18-sticker')

  // xkcd: "/xkcd" with words opens the comics, one is sent as a card.
  await sendText(ada.page, '/xkcd standards', info)
  const comics = ada.page.getByRole('dialog', { name: 'GIFs and stickers' })
  await expect(comics.getByRole('tab', { name: 'xkcd' })).toHaveAttribute('aria-selected', 'true')
  await comics.getByRole('button', { name: /Standards/ }).click()
  const card = ben.page.locator('.talk-xkcd')
  await expect(card.getByRole('link', { name: 'xkcd 927: Standards' })).toHaveAttribute('href', 'https://xkcd.com/927/')
  await expect(card).toContainText('Fortunately, the charging one has been solved now.')
  await expect(card).toContainText('CC BY-NC 2.5')
  await expect(card.locator('img.talk-pic')).toHaveAttribute('src', /^blob:/)
  await shot(ben.page, info, 't19-xkcd')
  await admin.call('DELETE', `/admin/talk/packs/${pack.id}`)
  await admin.dispose()
  for (const p of [ada, ben]) await p.ctx.close()
})

// A file's own chat (decisions.md, "A file's chat"): opened from the
// file's details in Files, made by the first person, joined by someone
// the file is shared with, who reads the history once a member's device
// gives the keys; listed in Talk under the file's name. Screenshots
// t20-t21. (Office's Chat button opens the same section of the same pane;
// the office engine is not in this run.)
test('talk: a file has its own chat', async ({ browser, baseURL }, info) => {
  test.setTimeout(150_000)
  const a = unique(info, 'fa')
  const b = unique(info, 'fb')
  await makeUser(baseURL!, a, { displayName: `Ada ${a}` })
  const ben = await makeUser(baseURL!, b, { displayName: `Ben ${b}` })
  const name = `Plan ${a}.txt`
  await uploadFile(baseURL!, a, `/${name}`, Buffer.from('the plan'))
  const owner = await api(baseURL!, a, password)
  const share = (await owner.call('POST', '/shares', { path: `/${name}`, type: 'user', withId: ben.id, permissions: 1 })) as { id: number }
  await owner.dispose()
  const recipient = await api(baseURL!, b, password)
  await recipient.call('POST', `/shares/${share.id}/place`)
  await recipient.dispose()

  const ada = await person(browser, info, a)
  const benP = await person(browser, info, b)
  await ada.page.goto('/files')
  const details = await openDetails(ada.page, name)
  const chat = await section(details, 'Chat')
  await chat.getByRole('textbox', { name: 'Message' }).fill('Section 2 needs numbers')
  await chat.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(chat.locator('.talk-msg.mine').filter({ hasText: 'Section 2 needs numbers' })).not.toHaveClass(/pending/)
  await shot(ada.page, info, 't20-file-chat')

  // Ben opens the same file's chat: he joins, Ada's open tab gives him the
  // keys, and the history opens.
  await benP.page.goto('/files')
  const benDetails = await openDetails(benP.page, name)
  const benChat = await section(benDetails, 'Chat')
  await expect(benChat.locator('.talk-msg').filter({ hasText: 'Section 2 needs numbers' })).toBeVisible({ timeout: 20_000 })
  await benChat.getByRole('textbox', { name: 'Message' }).fill('On it')
  await benChat.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(chat.locator('.talk-msg').filter({ hasText: 'On it' })).toBeVisible()
  await shot(benP.page, info, 't21-file-chat-other')
  // Listed in Talk under the file's name.
  await benP.page.goto('/talk')
  await expect(benP.page.getByRole('listitem').filter({ hasText: name })).toContainText('On it')
  for (const p of [ada, benP]) await p.ctx.close()
})

// A file's chat follows the file's access (decisions.md, "A file's chat
// follows the file's access"): opened from the row menu's Chat, and when
// the owner takes the share back, the other person is taken out: their
// open chat says so, the room leaves their list, and the owner's next
// message goes under a new key. Screenshots t22-t23.
test('talk: a file\'s chat follows who can read the file', async ({ browser, baseURL }, info) => {
  test.setTimeout(150_000)
  const a = unique(info, 'ga')
  const b = unique(info, 'gb')
  await makeUser(baseURL!, a, { displayName: `Ada ${a}` })
  const ben = await makeUser(baseURL!, b, { displayName: `Ben ${b}` })
  const name = `Notes ${a}.txt`
  await uploadFile(baseURL!, a, `/${name}`, Buffer.from('notes'))
  const owner = await api(baseURL!, a, password)
  const share = (await owner.call('POST', '/shares', { path: `/${name}`, type: 'user', withId: ben.id, permissions: 1 })) as { id: number }
  const recipient = await api(baseURL!, b, password)
  await recipient.call('POST', `/shares/${share.id}/place`)
  await recipient.dispose()

  const ada = await person(browser, info, a)
  const benP = await person(browser, info, b)
  // The row menu's Chat opens the details at the chat.
  const chatOf = async (page: Page) => {
    await page.goto('/files')
    await page.getByRole('button', { name: `Actions for ${name}` }).click()
    await page.getByRole('menuitem', { name: 'Chat' }).click()
    const details = page.getByRole('complementary', { name: 'Details' })
    await expect(details.getByRole('button', { name: 'Chat' })).toHaveAttribute('aria-expanded', 'true')
    return details.getByRole('region', { name: 'Chat' })
  }
  const chat = await chatOf(ada.page)
  await chat.getByRole('textbox', { name: 'Message' }).fill('Before')
  await chat.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(chat.locator('.talk-msg.mine').filter({ hasText: 'Before' })).not.toHaveClass(/pending/)
  // In the pane's one scroll, as Comments and Tags: no scroller of its
  // own and no height kept empty (it was a fixed 520 px box).
  expect(await chat.locator('.talk-messages').evaluate((e) => getComputedStyle(e).overflowY)).toBe('visible')
  expect((await chat.locator('.talk-file-chat').boundingBox())!.height).toBeLessThan(300)
  await shot(ada.page, info, 't21b-file-chat-in-pane')
  const benChat = await chatOf(benP.page)
  await expect(benChat.locator('.talk-msg').filter({ hasText: 'Before' })).toBeVisible({ timeout: 20_000 })
  await shot(benP.page, info, 't22-file-chat-shared')

  // Taken back: Ben is out of the chat.
  await owner.call('DELETE', `/shares/${share.id}`)
  await owner.dispose()
  await expect(benChat.getByText('No longer shared with you')).toBeVisible({ timeout: 20_000 })
  await shot(benP.page, info, 't23-file-chat-unshared')
  await openTalk(benP.page)
  await expect(benP.page.getByRole('listitem').filter({ hasText: name })).toHaveCount(0)
  // Ada writes on, under a new generation for herself alone.
  await chat.getByRole('textbox', { name: 'Message' }).fill('After')
  await chat.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(chat.locator('.talk-msg.mine').filter({ hasText: 'After' })).not.toHaveClass(/pending/)
  for (const p of [ada, benP]) await p.ctx.close()
})

// Talk's conversations (docs/plans/talk.md, section
// 4a): Note to self; a conversation made with nobody in it, described,
// with a picture, open to everyone; another person finds it in Browse
// and joins, reading what came before from the room's sealed copy with
// no member's device online and nothing asked; a link lets a third join;
// a link taken back stops working. Screenshots tc1-tc7.
test('talk: conversations without people, Note to self, open ones and links', async ({ browser, baseURL }, info) => {
  test.setTimeout(240_000)
  const a = unique(info, 'ca')
  const b = unique(info, 'cb')
  const c = unique(info, 'cc')
  const topic = `Plans ${a}`
  for (const u of [a, b, c]) await makeUser(baseURL!, u, { displayName: `P ${u}` })
  const pictures = existsSync(new URL('../../imageops/bin/hearth-image', import.meta.url))

  const ada = await person(browser, info, a)
  const policy = watchPolicy(ada.page)
  await openTalk(ada.page)
  await newFrom(ada.page, 'Note to self')
  await expect(ada.page.getByRole('heading', { name: 'Note to self', level: 1 })).toBeVisible()
  await sendText(ada.page, 'Buy milk', info)
  await expect(ada.page.locator('.talk-msg.mine').filter({ hasText: 'Buy milk' })).not.toHaveClass(/pending/)
  await shot(ada.page, info, 'tc1-note-to-self')

  await ada.page.goto('/talk')
  await newFrom(ada.page, 'New conversation')
  const dlg = ada.page.getByRole('dialog', { name: 'New conversation' })
  await dlg.getByLabel('Name').fill(topic)
  await dlg.getByLabel('Description').fill('Weekend plans')
  await dlg.getByLabel('Who can find it').selectOption({ label: 'Everyone' })
  // Encrypted: this test follows the sealed copy of the room's keys.
  await dlg.getByRole('tab', { name: 'Encrypted' }).click()
  if (pictures) await dlg.locator('input[type=file]').setInputFiles({ name: 'p.png', mimeType: 'image/png', buffer: PNG })
  await shot(ada.page, info, 'tc2-new-conversation')
  await dlg.getByRole('button', { name: 'Create' }).click()
  await expect(ada.page.getByRole('heading', { name: topic, level: 1 })).toBeVisible()
  await expect(ada.page.locator('.talk-room-sub')).toHaveText('1 member')
  // The message makes generation 1; Ada's worker then keeps the room's
  // sealed copy of it (an open conversation's).
  const copied = ada.page.waitForResponse((r) => r.url().endsWith('/copies') && r.request().method() === 'POST')
  await sendText(ada.page, 'First idea: a picnic', info)
  await expect(ada.page.locator('.talk-msg.mine').filter({ hasText: 'First idea' })).not.toHaveClass(/pending/)
  expect((await copied).status()).toBe(204)
  if (pictures) await expect(ada.page.locator('.talk-room-head img.talk-picture')).toBeVisible()
  await shot(ada.page, info, 'tc3-conversation')
  await ada.ctx.close()

  // Ben finds it and joins with nobody else online.
  const ben = await person(browser, info, b)
  await openTalk(ben.page)
  await newFrom(ben.page, 'Browse conversations')
  const browse = ben.page.getByRole('dialog', { name: 'Browse conversations' })
  await browse.getByLabel('Find conversations').fill(a)
  const item = browse.getByRole('listitem').filter({ hasText: topic })
  await expect(item).toContainText('Weekend plans')
  await shot(ben.page, info, 'tc4-browse')
  const joined = ben.page.waitForResponse((r) => /\/talk\/open\/\d+\/join$/.test(r.url()))
  await item.getByRole('button', { name: `Join ${topic}` }).click()
  expect(((await (await joined).json()) as { keys: unknown[] }).keys, 'the keys from the sealed copy').toHaveLength(1)
  await expect(ben.page.getByRole('heading', { name: topic, level: 1 })).toBeVisible()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'First idea: a picnic' })).toBeVisible({ timeout: 20_000 })
  await nothingAsked(ben.page)
  await sendText(ben.page, 'Count me in', info)
  await expect(ben.page.locator('.talk-msg.mine').filter({ hasText: 'Count me in' })).not.toHaveClass(/pending/)
  await shot(ben.page, info, 'tc5-joined')

  // Ada, on a new device, makes it invite-only with a link.
  const ada2 = await person(browser, info, a)
  await openTalk(ada2.page)
  await ada2.page.getByRole('listitem').filter({ hasText: topic }).click()
  await ada2.page.getByRole('button', { name: 'Chat details' }).click()
  const side = ada2.page.getByRole('complementary')
  await side.getByLabel('Who can find it').selectOption({ label: 'Invited people only' })
  await side.getByRole('button', { name: 'Make a link' }).click()
  const url = (await side.getByLabel('Copy link').textContent())!
  expect(url).toMatch(/\/talk\/join\/[\w-]{22}$/)
  await shot(ada2.page, info, 'tc6-details-link')

  // Cara opens the link: what it leads to, then Join; she reads all.
  const cara = await person(browser, info, c)
  await cara.page.goto(url)
  await expect(cara.page.getByRole('heading', { name: topic, level: 1 })).toBeVisible()
  await expect(cara.page.getByText('Weekend plans')).toBeVisible()
  await shot(cara.page, info, 'tc7-link')
  await cara.page.getByRole('button', { name: 'Join', exact: true }).click()
  await expect(cara.page.locator('.talk-msg').filter({ hasText: 'Count me in' })).toBeVisible({ timeout: 20_000 })
  await expect(cara.page.locator('.talk-msg').filter({ hasText: 'First idea: a picnic' })).toBeVisible()

  // The link taken back no longer works.
  await side.getByRole('button', { name: 'Remove link' }).click()
  await expect(side.getByRole('button', { name: 'Make a link' })).toBeVisible()
  await ben.page.goto(url)
  await expect(ben.page.getByText('This link does not work')).toBeVisible()
  await ben.page.getByRole('button', { name: 'Back to chats' }).click()
  await expect(ben.page).toHaveURL(/\/talk$/)
  await expect(ben.page.getByRole('region', { name: 'Chats' })).toBeVisible()

  expect(policy, 'no policy violations').toEqual([])
  for (const p of [ben, ada2, cara]) await p.ctx.close()
})

test('talk: retry a failed chat list and return to the requested chat', async ({ page, baseURL }, info) => {
  const user = unique(info, 'tretry')
  await makeUser(baseURL!, user)
  await signIn(page, user, password)
  await signedIn(page)
  await openTalk(page)
  await newFrom(page, 'Note to self')
  const heading = page.getByRole('heading', { name: 'Note to self', level: 1 })
  await expect(heading).toBeVisible()
  await sendText(page, 'Keep my place', info)
  const note = page.locator('.talk-msg.mine:not(.pending)').filter({ hasText: 'Keep my place' })
  await expect(note).toBeVisible()
  const address = page.url()

  // On a phone the room normally fills the screen. A failed list request
  // must leave the retry control and the account menu reachable.
  const rooms = /\/api\/v1\/talk\/rooms\?keysAfter=\d+$/
  await page.route(rooms, (route) => route.fulfill({ status: 503, json: { message: 'Unavailable' } }))
  await page.reload()
  const chats = page.getByRole('region', { name: 'Chats' })
  await expect(chats.getByRole('alert')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Account menu' })).toBeVisible()
  await expect(page).toHaveURL(address)
  await page.unroute(rooms)
  await chats.getByRole('button', { name: 'Try again' }).click()
  await expect(heading).toBeVisible()
  await expect(note).toBeVisible()
  await expect(page).toHaveURL(address)
})

test('talk: speed of opening and of a room', async ({ browser, baseURL }, info) => {
  test.skip(info.project.name !== 'desktop', 'measured once, on the desktop project')
  test.setTimeout(180_000)
  const a = unique(info, 'sa')
  const b = unique(info, 'sb')
  const twoName = `Two ${b}`
  await makeUser(baseURL!, a, { displayName: `One ${a}` })
  await makeUser(baseURL!, b, { displayName: twoName })
  const one = await person(browser, info, a)
  const two = await person(browser, info, b)
  await openTalk(two.page)
  await openTalk(one.page)
  await newFrom(one.page, 'New chat')
  const dlg = one.page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Find people').fill(b)
  await dlg.getByRole('option').filter({ hasText: twoName }).getByRole('button').click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  for (let i = 0; i < 60; i++) await sendText(one.page, `Message number ${i} with a few words in it`, info)
  await expect(one.page.locator('.talk-msg').filter({ hasText: 'Message number 59' })).not.toHaveClass(/pending/)

  // Warm: Talk opened before in this tab, from another app by a click.
  await one.page.goto('/files')
  await one.page.getByRole('button', { name: 'Apps', exact: true }).click()
  const tile = one.page.getByRole('navigation', { name: 'All apps' }).getByRole('link', { name: /^Talk/ })
  const requests: string[] = []
  one.page.on('request', (r) => r.url().includes('/api/v1/talk') && requests.push(r.url()))
  const t0 = await one.page.evaluate(() => performance.now())
  await tile.click()
  // Usable: the chats listed and clickable; their last lines follow when
  // the keystore has opened (logged, held to the same budget plus the
  // keystore's opening).
  await expect(one.page.getByRole('listitem').filter({ hasText: twoName })).toBeVisible()
  const listMs = (await one.page.evaluate(() => performance.now())) - t0
  await expect(one.page.getByRole('listitem').filter({ hasText: twoName })).toContainText('Message number 59')
  const linesMs = (await one.page.evaluate(() => performance.now())) - t0
  const listRequests = requests.length
  // Opening the room: click to the last 50 readable.
  requests.length = 0
  const t1 = await one.page.evaluate(() => performance.now())
  await one.page.getByRole('listitem').filter({ hasText: twoName }).click()
  await expect(one.page.locator('.talk-msg').filter({ hasText: 'Message number 10 ' })).toBeVisible()
  const roomMs = (await one.page.evaluate(() => performance.now())) - t1
  const marks = await one.page.evaluate(() => Object.fromEntries(performance.getEntriesByType('mark').filter((m) => m.name.startsWith('talk-')).map((m) => [m.name, Math.round(m.startTime)])))
  console.log(JSON.stringify({ talkListMs: Math.round(listMs), talkLinesMs: Math.round(linesMs), listRequests, talkRoomMs: Math.round(roomMs), roomRequests: requests.length, clickAt: Math.round(t0), marks }))
  expect(listRequests, 'at most one request for the list (none: the stream kept it)').toBeLessThanOrEqual(1)
  expect(requests, 'one request for the room').toHaveLength(1)
  expect(listMs, 'Talk opens in 300 ms (warm)').toBeLessThan(300)
  expect(roomMs, 'a room opens in 200 ms (warm)').toBeLessThan(200)
  for (const p of [one, two]) await p.ctx.close()
})

// A virtual authenticator (Chromium's), with or without the PRF extension.
async function authenticator(page: Page, prf: boolean) {
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('WebAuthn.enable')
  await cdp.send('WebAuthn.addVirtualAuthenticator', {
    options: { protocol: 'ctap2', ctap2Version: 'ctap2_1', transport: 'internal', hasResidentKey: true, hasUserVerification: true,
      isUserVerified: true, automaticPresenceSimulation: true, hasPrf: prf },
  })
}

// Talk's passkey route (step T5): a passkey that gives its PRF secret gets
// its own wrap the first time it signs in, and from then on opens Talk by
// itself: the sealed copy's route is not called. One that gives nothing
// gets no wrap and opens through the sealed copy, never a broken unlock.
for (const prf of [true, false]) {
  test(`talk: a passkey ${prf ? 'with' : 'without'} PRF opens messages`, async ({ page, baseURL, browserName }, info) => {
    test.skip(browserName !== 'chromium' || info.project.name !== 'desktop', 'the virtual authenticator is Chromium only; once is enough')
    test.setTimeout(150_000)
    const a = unique(info, prf ? 'pa' : 'pn')
    const b = unique(info, prf ? 'pb' : 'pm')
    const paulName = `Paul ${b}`
    await makeUser(baseURL!, a, { displayName: `Pia ${a}` })
    await makeUser(baseURL!, b, { displayName: paulName })
    const unlocks: string[] = []
    const identities: string[] = []
    page.on('request', (r) => {
      if (r.url().includes('/api/v1/talk/unlock') && !r.url().includes('unlock-wraps')) unlocks.push(r.url())
      if (r.url().includes('/api/v1/talk/identities')) identities.push(r.url())
    })
    await page.goto('/')
    await authenticator(page, prf)
    await signIn(page, a, password)
    await signedIn(page)
    await openTalk(page)
    await newFrom(page, 'New chat')
    const dlg = page.getByRole('dialog', { name: 'New chat' })
    await dlg.getByLabel('Find people').fill(b)
    await dlg.getByRole('option').filter({ hasText: paulName }).getByRole('button').click()
    await dlg.getByRole('button', { name: 'Start' }).click()
    await sendText(page, 'Sent before the passkey', info)
    await expect(page.locator('.talk-msg.mine').filter({ hasText: 'Sent before the passkey' })).not.toHaveClass(/pending/)
    await page.goto('/settings/security')
    await page.getByRole('button', { name: 'Add passkey' }).click()
    await expect(page.getByText('Passkey added')).toBeVisible()

    const withPasskey = async () => {
      await page.getByRole('button', { name: 'Account menu' }).click()
      await page.getByRole('dialog', { name: 'Account' }).getByRole('button', { name: 'Sign out' }).click()
      await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
      await signedIn(page)
      // In-app, so the page keeps the PRF secret it was given.
      await page.getByRole('button', { name: 'Apps', exact: true }).click()
      const all = page.getByRole('navigation', { name: 'All apps' })
      await all.getByRole('link', { name: /^Talk/ }).click()
      await page.getByRole('listitem').filter({ hasText: paulName }).click()
      await expect(page.locator('.talk-msg').filter({ hasText: 'Sent before the passkey' })).toBeVisible()
      await nothingAsked(page)
    }
    unlocks.length = 0
    await withPasskey()
    // The first passkey sign-in: the sealed copy opens it (once).
    expect(unlocks.length).toBe(1)
    const wraps = await page.evaluate(async () => (await (await fetch('/api/v1/talk/identities')).json()).wraps.length)
    expect(wraps, prf ? 'the passkey got its own wrap' : 'no wrap for a passkey without PRF').toBe(prf ? 1 : 0)
    unlocks.length = 0
    identities.length = 0
    await withPasskey()
    if (prf) {
      expect(unlocks, 'the sealed copy is not asked for').toEqual([])
      expect(identities.length).toBeGreaterThan(0)
    } else {
      expect(unlocks.length, 'without PRF, the sealed copy as before').toBe(1)
    }
    await shot(page, info, prf ? 't9-passkey-prf' : 't9-passkey-no-prf')
  })
}
