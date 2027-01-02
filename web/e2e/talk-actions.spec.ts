// What Maintainer found using Talk on his iPhone (2026-12-02), each between two
// browsers on desktop, phone and iPhone (WebKit; E2E_WEBKIT=1 with
// --project=iphone-webkit):
// - a message's actions (React, Reply, Copy) on anyone's message, by
//   hover, a right click or a hold, not only on one's own;
// - a document made in a chat: in the maker's Talk/<chat> folder, shared
//   for the members to edit, opened over the chat and closed back to it;
// - a whiteboard opened again from its card: over the whole window while
//   a finger draws on it (it was drawn inside the message, which a finger
//   pulled aside as a swipe to reply), Done back in the chat;
// - an AI picture made with the picker minimised, a chip to open it again.
// Screenshots ta1-ta9.
import { expect, test, type Page } from '@playwright/test'
import { isPhone, shot } from './helpers'
import { hold, pair, plus, say } from './talkpair'

// A 1 x 1 PNG, the stand-in model's picture.
const PNG = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII='

const chromium = (page: Page) => page.context().browser()?.browserType().name() === 'chromium'

// fingerDrag pulls a finger to the right across the middle of the window
// and calls during() while it is down. Chromium: real touches; WebKit
// cannot make Touch objects, so the touch events carry plain points (what
// a page's touch handlers read).
async function fingerDrag(page: Page, during: () => Promise<void>) {
  const v = page.viewportSize()!
  const x0 = v.width * 0.3, y = v.height * 0.55
  if (chromium(page)) {
    const cdp = await page.context().newCDPSession(page)
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: x0, y, id: 1 }] })
    for (let i = 1; i <= 10; i++) await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: x0 + i * 15, y, id: 1 }] })
    await during()
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
    await cdp.detach()
    return
  }
  const fire = (type: string, x: number) => page.evaluate(({ type, x, y }) => {
    const t = document.elementFromPoint(x, y)!
    const e = new Event(type, { bubbles: true, cancelable: true })
    const pts = type === 'touchend' ? [] : [{ identifier: 1, target: t, clientX: x, clientY: y, pageX: x, pageY: y, screenX: x, screenY: y }]
    Object.defineProperty(e, 'touches', { value: pts })
    Object.defineProperty(e, 'changedTouches', { value: [{ identifier: 1, target: t, clientX: x, clientY: y }] })
    t.dispatchEvent(e)
  }, { type, x, y })
  await fire('touchstart', x0)
  for (let i = 1; i <= 10; i++) await fire('touchmove', x0 + i * 15)
  await during()
  await fire('touchend', x0 + 150)
}

// coversWindow: the sketch editor fills the window, above the header.
async function coversWindow(page: Page) {
  const r = await page.evaluate(() => {
    const o = document.querySelector('.sketch-overlay')!.getBoundingClientRect()
    const top = document.elementFromPoint(innerWidth / 2, 8)
    return { x: o.x, y: o.y, w: o.width, h: o.height, vw: innerWidth, vh: innerHeight, over: !!top?.closest('.sketch-overlay') }
  })
  expect(r).toEqual({ x: 0, y: 0, w: r.vw, h: r.vh, vw: r.vw, vh: r.vh, over: true })
}

test('talk: anyone\'s message has React, Reply and Copy on hover, a right click or a hold', async ({ browser, baseURL }, info) => {
  test.setTimeout(150_000)
  const clip = browser.browserType().name() === 'chromium' ? { permissions: ['clipboard-read', 'clipboard-write'] } : {}
  const { ada, ben } = await pair(browser, baseURL!, info, 'ma', clip)
  await say(ada.page, info, 'Agenda: budget, then hiring')
  await say(ben.page, info, 'Noted')
  for (const text of ['Agenda: budget', 'Noted']) {
    const msg = ben.page.locator('.talk-messages .talk-msg').filter({ hasText: text })
    await expect(msg).not.toHaveClass(/pending/)
    const bar = msg.getByRole('toolbar', { name: 'Message actions' })
    if (isPhone(info)) await hold(ben.page, msg.locator('.talk-bubble'))
    else {
      await msg.locator('.talk-bubble').hover()
      await expect(bar).toBeVisible()
      await msg.locator('.talk-bubble').click({ button: 'right' })
      await ben.page.mouse.move(2, 2)
    }
    // Shown, and kept after the finger lifts or the mouse leaves.
    for (const name of ['React', 'Reply', 'Copy']) await expect(bar.getByRole('button', { name, exact: true })).toBeVisible()
    await shot(ben.page, info, text === 'Noted' ? 'ta2-actions-own' : 'ta1-actions-others')
    await bar.getByRole('button', { name: 'Copy' }).click()
    await expect(ben.page.locator('.toast').filter({ hasText: 'Copied' }).last()).toBeVisible()
    if (clip.permissions) expect(await ben.page.evaluate(() => navigator.clipboard.readText())).toBe(text === 'Noted' ? 'Noted' : 'Agenda: budget, then hiring')
  }
  for (const p of [ada, ben]) await p.ctx.close()
})

test('talk: each picture of a grid has its own actions', async ({ browser, baseURL }, info) => {
  test.setTimeout(150_000)
  const { ada, ben } = await pair(browser, baseURL!, info, 'mg')
  await say(ada.page, info, 'The pictures')
  const chooser = ada.page.waitForEvent('filechooser')
  await plus(ada.page, 'Upload from device')
  await (await chooser).setFiles([1, 2, 3, 4].map((n) => ({ name: `p${n}.png`, mimeType: 'image/png', buffer: Buffer.from(PNG, 'base64') })))
  const cells = ben.page.locator('.talk-messages .talk-grid-cell')
  await expect(cells).toHaveCount(4)
  const last = cells.nth(3)
  const seq = await last.getAttribute('data-seq')
  if (isPhone(info)) await hold(ben.page, last)
  else await last.hover()
  const bar = ben.page.getByRole('toolbar', { name: 'Message actions' })
  await expect(bar).toHaveCount(1)
  const box = (await bar.boundingBox())!
  expect(box.x).toBeGreaterThanOrEqual(0)
  expect(box.x + box.width).toBeLessThanOrEqual(ben.page.viewportSize()!.width)
  await shot(ben.page, info, 'ta2-actions-grid')
  await bar.getByRole('button', { name: 'Delete' }).click()
  await ben.page.getByRole('dialog', { name: 'Delete message' }).getByRole('button', { name: 'Delete for me' }).click()
  await expect(cells).toHaveCount(3)
  await expect(ben.page.locator(`.talk-messages [data-seq="${seq}"]`)).toHaveCount(0)
  for (const p of [ada, ben]) await p.ctx.close()
})

test('talk: a document made in a chat is in the Talk folder, the members can edit it, it opens over the chat and closes back to it', async ({ browser, baseURL }, info) => {
  test.setTimeout(150_000)
  const { ada, ben, benName } = await pair(browser, baseURL!, info, 'md')
  const room = ada.page.url()
  await plus(ada.page, 'New text document')
  const nd = ada.page.getByRole('dialog', { name: 'New Markdown file' })
  await nd.getByLabel('Name').fill('Plan')
  await nd.getByRole('button', { name: 'Create' }).click()
  const doc = ada.page.getByRole('dialog', { name: 'Plan.md' })
  await expect(doc).toBeVisible()
  expect(ada.page.url()).toBe(room)
  await shot(ada.page, info, 'ta3-document-over-chat')
  await doc.getByRole('button', { name: 'Close' }).click()
  await expect(doc).toBeHidden()
  expect(ada.page.url()).toBe(room)
  await expect(ada.page.locator('.talk-card').filter({ hasText: 'Plan.md' })).toBeVisible()

  // In Ada's Talk folder for this chat (named after Ben here), shared
  // with Ben to edit.
  const list = await (await ada.page.request.get(`/api/v1/files/list?path=${encodeURIComponent(`/Talk/${benName}`)}`)).json()
  const made = list.children.find((c: { name: string }) => c.name === 'Plan.md')
  expect(made).toBeTruthy()
  const forBen = await (await ben.page.request.get(`/api/v1/files/by-id/${made.id}`)).json()
  expect(forBen.permissions & 2).toBe(2)

  // Ben opens it from the card, over the chat, and closes back to it.
  const benRoom = ben.page.url()
  await ben.page.locator('.talk-card').filter({ hasText: 'Plan.md' }).click()
  const benDoc = ben.page.getByRole('dialog', { name: 'Plan.md' })
  await expect(benDoc).toBeVisible()
  expect(ben.page.url()).toBe(benRoom)
  await benDoc.getByRole('button', { name: 'Close' }).click()
  await expect(benDoc).toBeHidden()
  expect(ben.page.url()).toBe(benRoom)

  // No chat of its own: the two have only their direct chat.
  for (const p of [ada, ben]) {
    const { rooms } = await (await p.page.request.get('/api/v1/talk/rooms')).json() as { rooms: { kind: string }[] }
    expect(rooms.map((r) => r.kind)).toEqual(['direct'])
  }
  for (const p of [ada, ben]) await p.ctx.close()
})

test('talk: a whiteboard opened again from its card covers the window while drawn on, and Done is back in the chat', async ({ browser, baseURL }, info) => {
  test.setTimeout(200_000)
  const { ada, ben } = await pair(browser, baseURL!, info, 'wb')
  const room = ada.page.url()
  await plus(ada.page, 'New whiteboard')
  const sketch = ada.page.getByRole('dialog', { name: 'Sketch' })
  await expect(sketch.locator('canvas').first()).toBeVisible({ timeout: 30_000 })
  await sketch.getByTitle(/^Rectangle/).click()
  const area = (await sketch.locator('.sketch-canvas').boundingBox())!
  await ada.page.mouse.move(area.x + area.width / 2 - 60, area.y + area.height / 2 - 40)
  await ada.page.mouse.down()
  await ada.page.mouse.move(area.x + area.width / 2 + 60, area.y + area.height / 2 + 40, { steps: 8 })
  await ada.page.mouse.up()
  await sketch.getByRole('button', { name: 'Done' }).click()
  await expect(sketch).toBeHidden({ timeout: 15_000 })
  expect(ada.page.url()).toBe(room)

  // The maker and the other member each open it again from its card.
  for (const p of [ada, ben]) {
    const card = p.page.locator('.talk-card').filter({ hasText: 'Whiteboard' })
    await expect(card).toBeVisible()
    const at = p.page.url()
    await card.click()
    const sk = p.page.getByRole('dialog', { name: 'Sketch' })
    await expect(sk.locator('canvas').first()).toBeVisible({ timeout: 30_000 })
    await expect(sk.getByRole('button', { name: 'Done' })).toBeInViewport()
    await coversWindow(p.page)
    if (isPhone(info)) {
      await sk.getByTitle(/^Draw/).click()
      await fingerDrag(p.page, async () => {
        await coversWindow(p.page)
        if (p === ben) await shot(p.page, info, 'ta4-whiteboard-drawn-with-a-finger')
      })
      await expect(p.page.locator('.talk-quote-bar')).toHaveCount(0)
    }
    await coversWindow(p.page)
    await expect(sk.getByRole('button', { name: 'Done' })).toBeInViewport()
    await sk.getByRole('button', { name: 'Done' }).click()
    await expect(sk).toBeHidden({ timeout: 15_000 })
    expect(p.page.url()).toBe(at)
    await expect(p.page.locator('.talk-room')).toBeVisible()
  }
  await shot(ben.page, info, 'ta5-back-in-chat')
  for (const p of [ada, ben]) await p.ctx.close()
})

test('talk: an AI picture goes on being made with the picker minimised, and its chip opens it again', async ({ browser, baseURL }, info) => {
  test.skip(!process.env.E2E_COPILOT_STANDIN && !process.env.E2E_LITELLM_KEY_FILE, 'AI image needs the Copilot (the stand-in model or LiteLLM)')
  test.setTimeout(150_000)
  const { ada, ben } = await pair(browser, baseURL!, info, 'ai')
  // The model's answer waits until the test lets it go.
  let release!: () => void
  const answer = new Promise<void>((r) => (release = r))
  await ada.page.route('**/api/v1/talk/rooms/*/make-picture', async (route) => {
    await answer
    await route.fulfill({ json: { data: PNG, mime: 'image/png', width: 1, height: 1 } })
  })
  const box = ada.page.locator('.talk-room').getByRole('textbox', { name: 'Message' })
  await box.fill('/')
  const picker = ada.page.getByRole('dialog', { name: 'Smart picker' })
  await picker.getByRole('button', { name: 'AI image' }).click()
  const dlg = ada.page.getByRole('dialog', { name: 'AI image' })
  await dlg.getByRole('textbox', { name: 'Describe the picture' }).fill('A lighthouse at dusk')
  await dlg.getByRole('button', { name: 'Make', exact: true }).click()
  await expect(dlg.getByRole('button', { name: 'Cancel' })).toBeVisible()
  await shot(ada.page, info, 'ta6-picture-making')
  await dlg.getByRole('button', { name: 'Minimise' }).click()
  await expect(dlg).toBeHidden()
  const chip = ada.page.getByRole('button', { name: 'Making picture' })
  await expect(chip).toBeVisible()
  await shot(ada.page, info, 'ta7-picture-chip')
  // The chat goes on meanwhile.
  await say(ada.page, info, 'While it draws')
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'While it draws' })).toBeVisible()
  release()
  const ready = ada.page.getByRole('button', { name: 'Picture ready' })
  await expect(ready).toBeVisible()
  await ready.click()
  await expect(dlg.getByRole('img', { name: 'A lighthouse at dusk' })).toBeVisible()
  await shot(ada.page, info, 'ta8-picture-ready')
  await dlg.getByRole('button', { name: 'Send' }).click()
  await expect(dlg).toBeHidden()
  await expect(ready).toBeHidden()
  await expect(ben.page.locator('.talk-msg img.talk-pic')).toBeVisible()
  await shot(ben.page, info, 'ta9-picture-sent')
  for (const p of [ada, ben]) await p.ctx.close()
})
