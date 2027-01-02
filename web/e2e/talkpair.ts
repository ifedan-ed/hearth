// Two people in a direct chat, for Talk's specs: each in a browser context
// of the test's project (desktop, phone or iPhone), signed in, the chat
// started by the first and opened by the second. Shared by talk-plus,
// talk-actions and talk-delete.
import { expect, type Browser, type BrowserContextOptions, type Locator, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, password, signIn, signedIn, unique, watchPolicy } from './helpers'

export type Person = { ctx: Awaited<ReturnType<Browser['newContext']>>; page: Page }

// person signs a user in, in a context of its own (extra: permissions and
// the like).
export async function person(browser: Browser, info: TestInfo, login: string, extra: BrowserContextOptions = {}): Promise<Person> {
  const ctx = await browser.newContext({ ...info.project.use, ...extra })
  const page = await ctx.newPage()
  page.on('pageerror', (e) => console.log(`[${login}] ${e.message}`))
  watchPolicy(page)
  await signIn(page, login, password)
  await signedIn(page)
  return { ctx, page }
}

export async function openTalk(page: Page) {
  await page.goto('/talk')
  await expect(page.getByRole('list', { name: 'Chats' }).or(page.getByText('No chats yet'))).toBeVisible()
}

export async function startWith(page: Page, login: string, name: string) {
  await page.getByRole('button', { name: 'New', exact: true }).first().click()
  await page.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Find people').fill(login)
  await dlg.getByRole('option').filter({ hasText: name }).getByRole('button').click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible()
}

// plus chooses an entry of the composer's + menu.
export async function plus(page: Page, item: string) {
  // Firefox under test says at once that the file window was cancelled, and
  // takes the files after it: no browser of a person does.
  if (page.context().browser()?.browserType().name() === 'firefox') await page.evaluate(() => addEventListener('cancel', (e) => e.stopImmediatePropagation(), { capture: true }))
  await page.getByRole('button', { name: 'Add', exact: true }).click()
  await page.getByRole('menuitem', { name: item }).click()
}

// say sends a message as the screen does: Enter with a keyboard, the Send
// button on a touch screen.
export async function say(page: Page, info: TestInfo, text: string) {
  const box = page.locator('.talk-room').getByRole('textbox', { name: 'Message' }).first()
  await box.fill(text)
  if (isPhone(info)) await page.locator('.talk-room').getByRole('button', { name: 'Send', exact: true }).first().click()
  else await box.press('Enter')
}

// pair makes Ada and Ben, starts their chat with a "Hi" from Ada and opens
// it on Ben's side.
export async function pair(browser: Browser, baseURL: string, info: TestInfo, tag: string, extra: BrowserContextOptions = {}) {
  const a = unique(info, `${tag}a`)
  const b = unique(info, `${tag}b`)
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  await makeUser(baseURL, a, { displayName: adaName })
  await makeUser(baseURL, b, { displayName: benName })
  const ada = await person(browser, info, a, extra)
  const ben = await person(browser, info, b, extra)
  await openTalk(ben.page)
  await openTalk(ada.page)
  await startWith(ada.page, b, benName)
  await say(ada.page, info, 'Hi')
  await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'Hi' })).toBeVisible()
  return { a, b, ada, ben, adaName, benName }
}

// chromium: the page runs in Chromium (real touches through its protocol).
const chromium = (page: Page) => page.context().browser()?.browserType().name() === 'chromium'

// hold presses and holds a finger on an element: real touches through
// Chromium's protocol, and on WebKit (no way to make touches) the pointer
// events and the click a hold makes there.
// tap: a finger's tap on el. Chromium taps for real; WebKit's tap here
// makes no touch pointer events, so they are dispatched as hold does.
export async function tap(page: Page, el: Locator) {
  if (chromium(page)) return el.tap()
  await el.evaluate((t) => {
    const o = { bubbles: true, cancelable: true, pointerType: 'touch', isPrimary: true }
    t.dispatchEvent(new PointerEvent('pointerdown', o))
    t.dispatchEvent(new PointerEvent('pointerup', o))
    t.dispatchEvent(new MouseEvent('click', o))
  })
}

export async function hold(page: Page, el: Locator) {
  // A message just sent is drawn anew when the server numbers it.
  await expect(async () => el.scrollIntoViewIfNeeded({ timeout: 2_000 })).toPass()
  const b = (await el.boundingBox())!
  const x = b.x + Math.min(b.width / 2, 120), y = b.y + b.height / 2
  if (chromium(page)) {
    const cdp = await page.context().newCDPSession(page)
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x, y }] })
    await page.waitForTimeout(800)
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
    await cdp.detach()
    return
  }
  await page.evaluate(async (at) => {
    const t = document.elementFromPoint(at.x, at.y)!
    const o = { bubbles: true, cancelable: true, pointerType: 'touch', isPrimary: true, clientX: at.x, clientY: at.y }
    t.dispatchEvent(new PointerEvent('pointerdown', o))
    await new Promise((r) => setTimeout(r, 800))
    t.dispatchEvent(new PointerEvent('pointerup', o))
    t.dispatchEvent(new MouseEvent('click', o))
  }, { x, y })
}
