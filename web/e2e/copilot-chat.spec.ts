// The Copilot's chat (docs/copilot-v2.md, S3b), every control against the
// real test server with the stand-in model: a rich answer (code with its
// copy button, a table, maths), a stream stopped midway, an edit making a
// second version and the arrows between versions, answering again and
// with another model, a branch from an earlier answer, a picture pasted
// and one attached by the button with the model picker, the history
// (search, pin, folders, archive, rename, delete with Undo), the
// keyboard shortcuts, offline, and the panel; one chat on two devices
// (each shows the other's turns as they come; a device that was behind
// asks after the newest answer, never beside it; an answer goes on when
// the device that asked closes the chat). Screenshots of each state,
// light and dark, at both widths and on the iPhone (WebKit).
import { readFileSync } from 'node:fs'
import { expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { allowLarge, hasPictures, isPhone, makeUser, nav, openCopilot, password, sendChat, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the chat runs with the stand-in model (E2E_COPILOT_STANDIN=1)')

const png = readFileSync(new URL('fixtures/photo.png', import.meta.url)).toString('base64')
// Safari's engine (the iphone project, and E2E_WEBKIT's two): no clipboard
// permissions to grant there.
const webkit = (info: TestInfo) => info.project.use.browserName === 'webkit' || info.project.use.defaultBrowserType === 'webkit'

// both takes the state's screenshot in light and in dark.
async function both(page: Page, info: TestInfo, name: string) {
  await shot(page, info, `${name}-light`)
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, `${name}-dark`)
  await page.emulateMedia({ colorScheme: 'light' })
}

// start allows the stand-in's second model (answering with another model
// and the picker need it), makes an account and signs in.
async function start(page: Page, baseURL: string, info: TestInfo, prefix: string) {
  await allowLarge(baseURL)
  const name = unique(info, prefix)
  await makeUser(baseURL, name, { displayName: 'Cleo Chat' })
  await signIn(page, name, password)
  await signedIn(page)
  return name
}

// ask sends a question from the composer and waits for its answer to end.
async function ask(page: Page, info: TestInfo, text: string) {
  const box = page.getByRole('textbox', { name: 'Ask the Copilot' })
  await box.fill(text)
  await sendChat(page)
  await expect(page.getByRole('button', { name: 'Send' })).toBeVisible({ timeout: 30_000 })
  await expect(page.locator('.cp-turn').last().locator('.cp-answer-tools')).toBeVisible()
}

const turn = (page: Page, n: number) => page.locator('.cp-turn').nth(n)

test('copilot chat: rich answers, stop, versions, answers again, branch', async ({ page, baseURL, context }, info) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  if (!webkit(info)) await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await start(page, baseURL!, info, 'cx')
  await openCopilot(page)
  await expect(page.getByRole('heading', { name: 'How can I help?' })).toBeVisible()
  // 16 px or more in every field (no zoom on focus on an iPhone).
  for (const f of await page.locator('.cp-main textarea, .cp-main input:not([type=file])').all()) {
    expect(Number.parseFloat(await f.evaluate((e) => getComputedStyle(e).fontSize))).toBeGreaterThanOrEqual(16)
  }
  await both(page, info, 'c01-new')

  // A rich answer: a table that scrolls in its own box, code with its
  // language and a copy button, maths drawn as MathML.
  await ask(page, info, 'Give me a rich answer')
  const rich = turn(page, 0)
  await expect(rich.locator('.cp-md table')).toBeVisible()
  await expect(rich.locator('.cp-code figcaption')).toContainText('go')
  await expect(rich.locator('math').first()).toBeVisible()
  await expect(rich.locator('.cp-math-block math')).toHaveCount(1)
  if (!webkit(info)) {
    await rich.getByRole('button', { name: 'Copy code' }).click()
    await expect(rich.getByRole('button', { name: 'Copied' })).toBeVisible()
    expect(await page.evaluate(() => navigator.clipboard.readText())).toContain('fmt.Println("hello")')
  }
  // Nothing wider than the window (tables and code scroll inside).
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await both(page, info, 'c02-rich')

  // A long answer stopped midway: what was written stays, marked.
  const box = page.getByRole('textbox', { name: 'Ask the Copilot' })
  await box.fill('Tell me at length')
  await sendChat(page)
  await expect(turn(page, 1).locator('.cp-md')).toContainText('keeps writing')
  await shot(page, info, 'c03-writing')
  await page.getByRole('button', { name: 'Stop' }).click()
  await expect(turn(page, 1).getByText('Stopped', { exact: true })).toBeVisible({ timeout: 15_000 })
  const written = (await turn(page, 1).locator('.cp-md').textContent()) ?? ''
  expect(written.split(' ').length).toBeLessThan(400)
  await both(page, info, 'c04-stopped')

  // Edit the stopped question: a second version; the arrows go back to
  // the first (and its stopped answer) and forward again.
  await turn(page, 1).getByRole('button', { name: 'Edit' }).click()
  const edit = page.getByRole('textbox', { name: 'Edit question' })
  await expect(edit).toHaveValue('Tell me at length')
  await edit.fill('Hello there')
  await shot(page, info, 'c05-editing')
  await sendChat(page, page.locator('.cp-edit'))
  await expect(turn(page, 1).getByRole('group', { name: 'Version 2 of 2' })).toBeVisible({ timeout: 30_000 })
  await expect(turn(page, 1).locator('.cp-md')).toContainText('I am the stand-in model')
  await turn(page, 1).getByRole('button', { name: 'Previous version' }).click()
  await expect(turn(page, 1).getByRole('group', { name: 'Version 1 of 2' })).toBeVisible()
  await expect(turn(page, 1).locator('.cp-bubble')).toHaveText('Tell me at length')
  await expect(turn(page, 1).getByText('Stopped', { exact: true })).toBeVisible()
  await both(page, info, 'c06-versions')
  await turn(page, 1).getByRole('button', { name: 'Next version' }).click()
  await expect(turn(page, 1).locator('.cp-bubble')).toHaveText('Hello there')

  // Answer again: a second answer beside the first, with arrows; then
  // with another model, picked from the server's list.
  await turn(page, 1).getByRole('button', { name: 'Answer again' }).click()
  await expect(turn(page, 1).getByRole('group', { name: 'Answer 2 of 2' })).toBeVisible({ timeout: 30_000 })
  await turn(page, 1).getByRole('button', { name: 'Answer with another model' }).click()
  const menu = page.getByRole('dialog', { name: 'Choose a model' })
  await expect(menu.getByRole('option')).toHaveCount(2)
  await both(page, info, 'c07-model-menu')
  await menu.getByRole('option', { name: /standin-large/ }).click()
  await expect(turn(page, 1).getByRole('group', { name: 'Answer 3 of 3' })).toBeVisible({ timeout: 30_000 })
  await expect(turn(page, 1).locator('.cp-model')).toHaveText('standin-large')
  await turn(page, 1).getByRole('button', { name: 'Previous answer' }).click()
  await expect(turn(page, 1).getByRole('group', { name: 'Answer 2 of 3' })).toBeVisible()
  await expect(turn(page, 1).locator('.cp-model')).toHaveText('standin')

  // Branch from the first answer: the next question follows it, as a
  // third version of the second question.
  await turn(page, 0).getByRole('button', { name: 'Branch from here' }).click()
  await expect(page.locator('.cp-branch-chip')).toBeVisible()
  await both(page, info, 'c08-branching')
  await ask(page, info, "Find my 'report'")
  await expect(page.locator('.cp-turn')).toHaveCount(2)
  await expect(turn(page, 1).getByRole('group', { name: 'Version 3 of 3' })).toBeVisible()
  await expect(turn(page, 1).locator('.cp-bubble')).toHaveText("Find my 'report'")
  await expect(page.locator('.cp-branch-chip')).toHaveCount(0)

  // A reload opens the branch shown last.
  await page.reload()
  await expect(turn(page, 1).locator('.cp-bubble')).toHaveText("Find my 'report'")
  await expect(turn(page, 1).getByRole('group', { name: 'Version 3 of 3' })).toBeVisible()
  expect(policy).toEqual([])
})

test('copilot chat: pictures pasted and attached, the model picker, offline', async ({ page, baseURL, context }, info) => {
  test.skip(!(await hasPictures(baseURL!)), 'needs the picture engine (scripts/build-image-engine.sh)')
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  await start(page, baseURL!, info, 'cy')
  await openCopilot(page)
  const box = page.getByRole('textbox', { name: 'Ask the Copilot' })
  // Paste a picture: a chip with the picture engine's preview.
  await box.focus()
  await box.evaluate((el, b64) => {
    const bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0))
    const dt = new DataTransfer()
    dt.items.add(new File([bytes], 'pasted.png', { type: 'image/png' }))
    el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }))
  }, png)
  const drafts = page.getByRole('list', { name: 'Files to send' })
  const chip = drafts.locator('.cp-draft').first()
  await expect(chip.locator('img')).toBeVisible()
  // Uploaded: the preview comes from the server (the picture engine).
  await expect(chip.locator('img')).toHaveAttribute('src', /\/api\/v1\/copilot\/attachments\/\d+\/preview/, { timeout: 20_000 })
  await expect.poll(() => chip.locator('img').evaluate((i: HTMLImageElement) => i.naturalWidth)).toBeGreaterThan(0)
  // The default model does not see pictures: said, and Send waits.
  await box.fill('What is in it?')
  await expect(page.getByText('standin does not see pictures')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Send' })).toBeDisabled()
  await both(page, info, 'c09-picture-blind')
  // A second picture by the button.
  await page.locator('.cp-composer input[type=file]').setInputFiles({ name: 'second.png', mimeType: 'image/png', buffer: Buffer.from(png, 'base64') })
  await expect(drafts.locator('.cp-draft')).toHaveCount(2)
  // The model picker: the server's list, searchable.
  await page.getByRole('button', { name: /^Model: / }).click()
  const menu = page.getByRole('dialog', { name: 'Choose a model' })
  await menu.getByRole('searchbox', { name: 'Search models' }).fill('large')
  await expect(menu.getByRole('option')).toHaveCount(1)
  await menu.getByRole('option', { name: /standin-large/ }).click()
  await expect(page.getByRole('button', { name: 'Model: standin-large' })).toBeVisible()
  await expect(page.getByText('does not see pictures')).toHaveCount(0)
  await expect.poll(() => drafts.locator('img[src*="/preview"]').count(), { timeout: 20_000 }).toBe(2)
  await page.getByRole('button', { name: 'Send' }).click()
  const sent = turn(page, 0).getByRole('list', { name: 'Attachments' })
  await expect(sent.locator('img')).toHaveCount(2)
  await expect.poll(() => sent.locator('img').first().evaluate((i: HTMLImageElement) => i.naturalWidth)).toBeGreaterThan(0)
  await expect(page.getByRole('button', { name: 'Send' })).toBeVisible({ timeout: 30_000 })
  await expect(turn(page, 0).locator('.cp-model')).toHaveText('standin-large')
  await both(page, info, 'c10-pictures-sent')
  // A removed draft goes from the chip row.
  await page.locator('.cp-composer input[type=file]').setInputFiles({ name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('Some notes.') })
  await expect(drafts.getByText('notes.txt')).toBeVisible()
  await drafts.getByRole('button', { name: 'Remove notes.txt' }).click()
  await expect(drafts).toHaveCount(0)

  // Offline: said in the composer, Send waits; online again, it goes.
  await context.setOffline(true)
  await box.fill('Hello there')
  await expect(page.locator('.cp-offline')).toHaveText('Offline')
  await expect(page.getByRole('button', { name: 'Send' })).toBeDisabled()
  await both(page, info, 'c11-offline')
  await context.setOffline(false)
  await expect(page.locator('.cp-offline')).toHaveCount(0)
  await sendChat(page)
  await expect(turn(page, 1).locator('.cp-md')).toContainText('stand-in model')
  // The composer stays inside the window, above the safe area.
  const c = await page.locator('.cp-composer').boundingBox()
  expect(c!.y + c!.height).toBeLessThanOrEqual(page.viewportSize()!.height)
  expect(policy).toEqual([])
})

test('copilot chat: the history, the keys, the panel', async ({ page, baseURL }, info) => {
  test.setTimeout(150_000)
  const policy = watchPolicy(page)
  await start(page, baseURL!, info, 'cz')
  await openCopilot(page)
  // Three chats.
  for (const q of ['Find my budget files', 'What is on my calendar?', 'Hello there']) {
    await page.goto('/copilot')
    await ask(page, info, q)
    await expect(page).toHaveURL(/\/copilot\/c\/\d+$/)
  }
  const chats = await nav(page, 'Chats')
  await expect(chats.getByRole('link', { name: 'Hello there' })).toBeVisible()
  // Search finds words of an answer, marked.
  await chats.getByRole('searchbox', { name: 'Search chats' }).fill('calendar')
  await expect(chats.getByRole('heading', { name: 'Found' })).toBeVisible()
  await expect(chats.getByRole('link', { name: 'What is on my calendar?' })).toBeVisible()
  await expect(chats.getByRole('link', { name: 'Hello there' })).toHaveCount(0)
  await expect(chats.locator('.cp-snippet mark').first()).toBeVisible()
  await both(page, info, 'c12-history-search')
  await chats.getByRole('searchbox', { name: 'Search chats' }).fill('')

  const menuOf = async (title: string) => {
    const n = await nav(page, 'Chats')
    await n.getByRole('button', { name: `Actions for ${title}` }).click()
  }
  // Pin: the chat goes up under Pinned.
  await menuOf('Find my budget files')
  await page.getByRole('menuitem', { name: 'Pin' }).click()
  await expect((await nav(page, 'Chats')).getByRole('heading', { name: 'Pinned' })).toBeVisible()
  // A folder, and a chat moved into it.
  await (await nav(page, 'Chats')).getByRole('button', { name: 'New folder' }).click()
  const named = page.getByRole('dialog', { name: 'New folder' })
  await named.getByLabel('Name').fill('Planning')
  await named.getByRole('button', { name: 'Make folder' }).click()
  await menuOf('What is on my calendar?')
  await page.getByRole('menuitem', { name: 'Move to folder' }).click()
  await page.getByRole('dialog', { name: 'Move to folder' }).getByRole('button', { name: 'Planning' }).click()
  let n = await nav(page, 'Chats')
  await n.getByRole('button', { name: 'Planning', exact: true }).click()
  n = await nav(page, 'Chats')
  await expect(n.getByRole('group', { name: 'Planning' }).getByRole('link', { name: 'What is on my calendar?' })).toBeVisible()
  await both(page, info, 'c13-history')
  // Rename.
  await menuOf('Hello there')
  await page.getByRole('menuitem', { name: 'Rename' }).click()
  const rename = page.getByRole('dialog', { name: 'Rename chat' })
  await rename.getByLabel('Title').fill('Greeting')
  await rename.getByRole('button', { name: 'Rename' }).click()
  await expect((await nav(page, 'Chats')).getByRole('link', { name: 'Greeting' })).toBeVisible()
  // Archive, and back from the archive.
  await menuOf('Greeting')
  await page.getByRole('menuitem', { name: 'Archive' }).click()
  n = await nav(page, 'Chats')
  await expect(n.getByRole('link', { name: 'Greeting' })).toHaveCount(0)
  await n.getByRole('button', { name: 'Archive', exact: true }).click()
  n = await nav(page, 'Chats')
  await expect(n.getByRole('link', { name: 'Greeting' })).toBeVisible()
  await n.getByRole('button', { name: 'Actions for Greeting' }).click()
  await page.getByRole('menuitem', { name: 'Unarchive' }).click()
  n = await nav(page, 'Chats')
  await n.getByRole('button', { name: 'Back to chats' }).click()
  // Delete, with Undo: the row goes at once and comes back.
  await menuOf('Greeting')
  await page.getByRole('menuitem', { name: 'Delete' }).click()
  await expect(page.getByText('Chat deleted')).toBeVisible()
  await expect((await nav(page, 'Chats')).getByRole('link', { name: 'Greeting' })).toHaveCount(0)
  await shot(page, info, 'c14-deleted-undo')
  await page.getByRole('button', { name: 'Undo' }).click()
  await expect((await nav(page, 'Chats')).getByRole('link', { name: 'Greeting' })).toBeVisible()

  // The keys (wide screens): the shortcuts list, and a new chat.
  if (!isPhone(info)) {
    await page.getByRole('heading', { level: 1 }).click()
    await page.keyboard.press('?')
    const keys = page.getByRole('dialog', { name: 'Keyboard shortcuts' })
    await expect(keys.getByText('Answer again')).toBeVisible()
    await both(page, info, 'c15-shortcuts')
    await page.keyboard.press('Escape')
    await expect(keys).toHaveCount(0)
    await page.keyboard.press('Alt+KeyN')
    await expect(page).toHaveURL(/\/copilot$/)
    await page.keyboard.press('Shift+Escape')
    await expect(page.getByRole('textbox', { name: 'Ask the Copilot' })).toBeFocused()
  }

  // The panel: the same chat, its own short history.
  await page.goto('/files/all')
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  const panel = page.getByRole('complementary', { name: 'Copilot' })
  await panel.getByRole('button', { name: 'Chats' }).click()
  await panel.getByRole('button', { name: 'Find my budget files', exact: true }).click()
  await expect(panel.locator('.cp-turn')).toHaveCount(1)
  await expect(panel.getByRole('heading', { name: 'Find my budget files' })).toBeVisible()
  await both(page, info, 'c16-panel')
  expect(policy).toEqual([])
})

// A dialog that opens on a field has the focus there, not on Close
// (2026-12-10: the Rename dialog opened with the focus on Close, so the
// new title typed went nowhere). Rename opens on Title with the title
// selected: typing replaces it. New folder opens on its empty Name. Run
// at both widths and on the iPhone, where the dialog is a sheet.
test('copilot chat: Rename and New folder open on their field', async ({ page, baseURL }, info) => {
  await start(page, baseURL!, info, 'cf')
  await openCopilot(page)
  await ask(page, info, 'Hello there')
  await expect(page).toHaveURL(/\/copilot\/c\/\d+$/)
  await (await nav(page, 'Chats')).getByRole('button', { name: 'Actions for Hello there' }).click()
  await page.getByRole('menuitem', { name: 'Rename' }).click()
  const rename = page.getByRole('dialog', { name: 'Rename chat' })
  const title = rename.getByLabel('Title')
  await expect(title).toBeFocused()
  expect(await title.evaluate((el: HTMLInputElement) => el.value.slice(el.selectionStart ?? 0, el.selectionEnd ?? 0))).toBe('Hello there')
  await shot(page, info, 'c13-rename-focus')
  // Typed with the keys alone, never clicking into the field.
  await page.keyboard.type('Greeting')
  await expect(title).toHaveValue('Greeting')
  await page.keyboard.press('Enter')
  await expect(rename).toHaveCount(0)
  const chats = await nav(page, 'Chats')
  await expect(chats.getByRole('link', { name: 'Greeting' })).toBeVisible()
  await chats.getByRole('button', { name: 'New folder' }).click()
  const named = page.getByRole('dialog', { name: 'New folder' })
  await expect(named.getByLabel('Name')).toBeFocused()
  await page.keyboard.type('Planning')
  await expect(named.getByLabel('Name')).toHaveValue('Planning')
})

// device opens a second device (a browser of its own, the same kind as
// the project's) signed in as name, on the chat at path; blind: its live
// event stream is refused, so it learns of nothing done elsewhere (a
// phone asleep in a pocket).
async function device(browser: Browser, info: TestInfo, baseURL: string, name: string, path: string, blind = false) {
  const { viewport, userAgent, deviceScaleFactor, isMobile, hasTouch } = info.project.use
  const ctx = await browser.newContext({ baseURL, viewport, userAgent, deviceScaleFactor, isMobile, hasTouch })
  const page = await ctx.newPage()
  if (blind) await page.route('**/api/v1/events', (r) => r.abort())
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(path)
  return page
}

const questions = (page: Page) => page.locator('.cp-turn .cp-bubble')

test('copilot chat: one chat on two devices', async ({ page, baseURL, browser }, info) => {
  test.setTimeout(150_000)
  const name = await start(page, baseURL!, info, 'cd')
  await openCopilot(page)
  await ask(page, info, 'Hello from the first device')
  await expect(page).toHaveURL(/\/copilot\/c\/\d+$/)
  const path = new URL(page.url()).pathname
  const other = await device(browser, info, baseURL!, name, path)
  await expect(questions(other)).toHaveText(['Hello from the first device'])

  // A question on the first device shows on the second as it is asked
  // and answered, with no reload.
  await ask(page, info, 'Hello again from the first device')
  await expect(questions(other)).toHaveText(['Hello from the first device', 'Hello again from the first device'])
  await expect(other.locator('.cp-turn').nth(1).locator('.cp-answer-tools')).toBeVisible()
  await shot(other, info, 'c20-other-device')

  // A device that heard nothing (opened before the last question, its
  // live stream refused) asks: the question goes after the newest
  // answer, not beside the one it showed; no versions anywhere.
  const blind = await device(browser, info, baseURL!, name, path, true)
  await expect(questions(blind)).toHaveCount(2)
  await ask(page, info, 'A third from the first device')
  await expect(questions(blind)).toHaveCount(2)
  await ask(blind, info, 'Hello from the device that was behind')
  const all = ['Hello from the first device', 'Hello again from the first device', 'A third from the first device', 'Hello from the device that was behind']
  await expect(questions(blind)).toHaveText(all)
  await expect(questions(page)).toHaveText(all)
  await expect(questions(other)).toHaveText(all)
  for (const p of [page, blind]) await expect(p.locator('.cp-arrows')).toHaveCount(0)
  await shot(blind, info, 'c21-behind-asked-after')

  // The first device asks for a long answer and closes the chat once it
  // has begun: the answer is written to its end and shows whole on the
  // other device, with no Continue.
  await page.getByRole('textbox', { name: 'Ask the Copilot' }).fill('Tell me at length')
  await sendChat(page)
  await expect(page.locator('.cp-turn').last().locator('.cp-md')).toContainText('keeps writing')
  await page.close()
  await expect(questions(other)).toHaveCount(5)
  const last = other.locator('.cp-turn').last()
  await expect(last.locator('.cp-answer-tools')).toBeVisible({ timeout: 30_000 })
  expect(((await last.locator('.cp-md').textContent()) ?? '').match(/keeps writing/g)?.length).toBe(40)
  await expect(other.getByRole('button', { name: 'Continue' })).toHaveCount(0)
  await shot(other, info, 'c22-finished-after-close')
  await other.context().close()
  await blind.context().close()
})
