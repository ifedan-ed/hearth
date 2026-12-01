// Talk's look: every Talk screen with a lived-in conversation, light and
// dark, at the project's size (desktop, phone, iPhone in WebKit), for the
// eye (screenshots tl-*). The checks are only that each screen is there;
// the pictures are what is judged. Run before and after a visual change.
import { deflateSync } from 'node:zlib'
import { expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

// A small picture with a gradient, made here (a real PNG the browser
// draws and measures).
function makePng(w = 96, h = 64): Buffer {
  const crcTable = Array.from({ length: 256 }, (_, n) => {
    let c = n
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1
    return c >>> 0
  })
  const crc = (b: Buffer) => {
    let c = 0xffffffff
    for (const x of b) c = crcTable[(c ^ x) & 0xff] ^ (c >>> 8)
    return (c ^ 0xffffffff) >>> 0
  }
  const chunk = (type: string, data: Buffer) => {
    const len = Buffer.alloc(4)
    len.writeUInt32BE(data.length)
    const td = Buffer.concat([Buffer.from(type), data])
    const c = Buffer.alloc(4)
    c.writeUInt32BE(crc(td))
    return Buffer.concat([len, td, c])
  }
  const rows: number[] = []
  for (let y = 0; y < h; y++) {
    rows.push(0)
    for (let x = 0; x < w; x++) rows.push(30 + x * 2, 110 + y, 180)
  }
  const ihdr = Buffer.alloc(13)
  ihdr.writeUInt32BE(w, 0)
  ihdr.writeUInt32BE(h, 4)
  ihdr.set([8, 2, 0, 0, 0], 8)
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk('IHDR', ihdr), chunk('IDAT', deflateSync(Buffer.from(rows))), chunk('IEND', Buffer.alloc(0))])
}
const PNG = makePng()

async function person(browser: Browser, info: TestInfo, login: string) {
  const ctx = await browser.newContext({ ...info.project.use })
  const page = await ctx.newPage()
  await signIn(page, login, password)
  await signedIn(page)
  return { ctx, page }
}

async function openTalk(page: Page) {
  await page.goto('/talk')
  await expect(page.getByRole('list', { name: 'Chats' }).or(page.getByText('No chats yet'))).toBeVisible()
}

async function say(page: Page, info: TestInfo, text: string) {
  const box = page.locator('.talk-room').getByRole('textbox', { name: 'Message' })
  await box.fill(text)
  if (isPhone(info)) await page.locator('.talk-room').getByRole('button', { name: 'Send', exact: true }).click()
  else await box.press('Enter')
  await expect(page.locator('.talk-msg').filter({ hasText: text.replace(/\*/g, '').slice(0, 20) }).last()).not.toHaveClass(/pending/)
}

// both shoots a screen light and dark.
async function both(page: Page, info: TestInfo, name: string) {
  await page.emulateMedia({ colorScheme: 'light' })
  await shot(page, info, `${name}-light`)
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, `${name}-dark`)
  await page.emulateMedia({ colorScheme: 'light' })
}

async function openRoom(page: Page, info: TestInfo, name: string) {
  if (isPhone(info) && !(await page.getByRole('list', { name: 'Chats' }).isVisible())) await page.goto('/talk')
  await page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: name }).click()
  await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible()
}

test('talk: every screen, light and dark', async ({ browser, baseURL }, info) => {
  test.setTimeout(300_000)
  const [a, b, c] = ['la', 'lb', 'lc'].map((x) => unique(info, x))
  await makeUser(baseURL!, a, { displayName: 'Ada Lovelace' })
  await makeUser(baseURL!, b, { displayName: 'Ben Okafor' })
  await makeUser(baseURL!, c, { displayName: 'Cleo Nwosu' })
  const ada = await person(browser, info, a)
  // The empty list: nothing yet.
  await openTalk(ada.page)
  await both(ada.page, info, 'tl0-empty')
  const ben = await person(browser, info, b)
  const cleo = await person(browser, info, c)
  await openTalk(ben.page)
  await openTalk(cleo.page)

  // A group with the three of them.
  await ada.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.page.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = ada.page.getByRole('dialog', { name: 'New chat' })
  for (const [login, name] of [[b, 'Ben Okafor'], [c, 'Cleo Nwosu']]) {
    await dlg.getByLabel('Find people').fill(login)
    await dlg.getByRole('option').filter({ hasText: name }).getByRole('button').click()
  }
  await dlg.getByLabel('Group name').fill('Design review')
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(ada.page.getByRole('heading', { level: 1 })).toBeVisible()
  const group = (await ada.page.getByRole('heading', { level: 1 }).textContent()) ?? ''
  await say(ada.page, info, 'Morning all. The new screens are ready to look at.')
  await say(ada.page, info, 'I put the drafts in the shared folder.')
  await openRoom(ben.page, info, group)
  await say(ben.page, info, 'Great, I will go through them before lunch.')
  await say(ben.page, info, 'Do we keep the dark header, or go lighter?')
  await openRoom(cleo.page, info, group)
  await say(cleo.page, info, 'Lighter, I think. **Calmer** and easier to read on a phone.')
  // A reaction, and a reply in a thread.
  const msg = cleo.page.locator('.talk-messages .talk-msg').filter({ hasText: 'Morning all' })
  if (isPhone(info)) await msg.locator('.talk-bubble').click()
  else await msg.locator('.talk-bubble').hover()
  await msg.getByRole('button', { name: 'React' }).click()
  await cleo.page.getByRole('dialog', { name: 'React' }).getByRole('group', { name: 'Quick reactions' }).getByRole('button').first().click()
  if (isPhone(info)) await msg.locator('.talk-bubble').click()
  else await msg.locator('.talk-bubble').hover()
  await msg.getByRole('button', { name: 'Reply in thread' }).click()
  const panel = cleo.page.getByRole('complementary', { name: 'Thread' })
  await panel.getByRole('textbox', { name: 'Message' }).fill('Which folder? I only see last week\'s.')
  if (isPhone(info)) await panel.getByRole('button', { name: 'Send', exact: true }).click()
  else await panel.getByRole('textbox', { name: 'Message' }).press('Enter')
  await expect(panel.locator('.talk-msg').filter({ hasText: 'Which folder' })).toBeVisible()
  await panel.getByRole('button', { name: 'Close sidebar' }).click()
  // A picture and a file, where the + menu has them.
  await ada.page.getByRole('button', { name: 'Add', exact: true }).click()
  const upload = ada.page.getByRole('menuitem', { name: 'Upload from device' })
  if (await upload.waitFor({ timeout: 5_000 }).then(() => true, () => false)) {
    const chooser = ada.page.waitForEvent('filechooser')
    await upload.click()
    await (await chooser).setFiles([{ name: 'draft.png', mimeType: 'image/png', buffer: PNG }, { name: 'Notes.pdf', mimeType: 'application/pdf', buffer: Buffer.from('%PDF-1.4\n') }])
    await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Notes.pdf' })).not.toHaveClass(/pending/)
    await expect(ada.page.locator('.talk-msg.pending')).toHaveCount(0)
  } else await ada.page.locator('.menu-scrim').click({ position: { x: 4, y: 4 } })
  await say(ada.page, info, 'Thanks both. Let us decide on Thursday.')

  // A direct chat too, so the list has a few rows.
  if (isPhone(info)) await openTalk(ben.page)
  await ben.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await ben.page.getByRole('menuitem', { name: 'New chat' }).click()
  const d2 = ben.page.getByRole('dialog', { name: 'New chat' })
  await d2.getByLabel('Find people').fill(a)
  await d2.getByRole('option').filter({ hasText: 'Ada Lovelace' }).getByRole('button').click()
  await d2.getByRole('button', { name: 'Start' }).click()
  await expect(ben.page.getByRole('heading', { name: 'Ada Lovelace', level: 1 })).toBeVisible()
  await say(ben.page, info, 'Are you free for a call at three?')

  // Ada's screens.
  await ada.page.goto('/talk')
  await expect(ada.page.getByRole('list', { name: 'Chats' }).getByRole('listitem')).toHaveCount(2)
  await both(ada.page, info, 'tl1-list')
  await openRoom(ada.page, info, group)
  await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Calmer' })).toBeVisible()
  await expect(ada.page.locator('.talk-msg img.talk-pic').or(ada.page.getByText('No media'))).toBeVisible().catch(() => {})
  await both(ada.page, info, 'tl2-room')
  await ada.page.getByRole('button', { name: 'Chat details' }).click()
  await expect(ada.page.getByRole('complementary', { name: 'Chat details' })).toBeVisible()
  await both(ada.page, info, 'tl3-details')
  await ada.page.getByRole('complementary', { name: 'Chat details' }).getByRole('button', { name: 'Close sidebar' }).click()
  await ada.page.locator('.talk-thread-chip').first().click()
  await expect(ada.page.getByRole('complementary', { name: 'Thread' })).toBeVisible()
  await both(ada.page, info, 'tl4-thread')
  await ada.page.getByRole('complementary', { name: 'Thread' }).getByRole('button', { name: 'Close sidebar' }).click()
  await ada.page.getByRole('button', { name: 'Add', exact: true }).click()
  await both(ada.page, info, 'tl5-plus')
  await ada.page.locator('.menu-scrim').click({ position: { x: 4, y: 4 } })
  const box = ada.page.locator('.talk-room').getByRole('textbox', { name: 'Message' })
  await box.fill('Reminder: decide on the header')
  await ada.page.getByRole('button', { name: 'Send later' }).click()
  await both(ada.page, info, 'tl6-send-later')
  await ada.page.getByRole('menuitem', { name: /^Tomorrow, / }).click()
  await ada.page.getByRole('button', { name: '1 scheduled message' }).click()
  await both(ada.page, info, 'tl7-scheduled')
  await ada.page.getByRole('complementary', { name: 'Scheduled messages' }).getByRole('button', { name: 'Close sidebar' }).click()
  await openRoom(ada.page, info, 'Ben Okafor')
  await both(ada.page, info, 'tl8-direct')
  await ada.page.goto('/talk/threads')
  await expect(ada.page.getByRole('heading', { name: 'Threads' })).toBeVisible()
  await both(ada.page, info, 'tl9-threads')
  for (const p of [ada, ben, cleo]) await p.ctx.close()
})
