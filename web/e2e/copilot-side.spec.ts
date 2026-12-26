// The Copilot's chat history (screens/copilot/History.tsx): the chats by
// time under small headings, folders that open in place (on a phone with
// the drawer still open), the row's menu button, a page at a time; then
// each action against the real test server: pin, folders (made, renamed,
// deleted), moving, sharing, the archive, delete, search, the keyboard;
// and the same list in the panel beside an app. At both widths and on the
// iPhone (WebKit), with pictures in light and dark.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, nav, openApp, openCopilot, password, sendChat, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'
import { madeUpChats, openChat } from './copilot-chats'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the history needs the Copilot on (E2E_COPILOT_STANDIN=1)')
test.use({ timezoneId: 'UTC' })

async function start(page: Page, baseURL: string, info: TestInfo, prefix: string) {
  const name = unique(info, prefix)
  await makeUser(baseURL, name, { displayName: 'Robin Vale' })
  await signIn(page, name, password)
  await signedIn(page)
}

const side = (page: Page) => page.getByRole('navigation', { name: 'Chats', exact: true })
const panelOf = (page: Page) => page.getByRole('complementary', { name: 'Copilot' })
const headings = (page: Page) => page.locator('.cp-history h3')

test('copilot side: chats by time, folders in place', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await start(page, baseURL!, info, 'cs')
  await madeUpChats(page, { size: 4 })
  await page.goto(`/copilot/c/${openChat}`)
  const n = await nav(page, 'Chats')
  // Four chats a page: the last is reached by Next.
  const last = n.getByRole('link', { name: 'Fixing a dripping kitchen tap' })
  const next = n.getByRole('button', { name: 'Next', exact: true })
  await expect(async () => {
    if (!(await last.isVisible())) await next.click({ timeout: 500 })
    await expect(last).toBeVisible({ timeout: 500 })
  }).toPass()
  await expect(next).toBeDisabled()
  // From here all of them on one page.
  await madeUpChats(page)
  await page.reload()
  await nav(page, 'Chats')
  await expect(headings(page)).toHaveText(['Pinned', 'Folders', 'Today', 'Yesterday', 'This week', 'October', 'September'])
  // No icons on the chats' rows but the mark of a shared one.
  await expect(n.locator('a.nav-item .icon')).toHaveCount(1)
  await expect(n.getByRole('link', { name: 'Kidney physiology flash cards' }).getByRole('img', { name: 'Shared by link' })).toBeVisible()

  // The menu's button: under the mouse, always on a touch screen.
  const row = n.locator('.nav-row').filter({ hasText: 'Questions to ask' })
  if (isPhone(info)) await expect(row.locator('.nav-actions')).toHaveCSS('opacity', '1')
  else {
    await expect(row.locator('.nav-actions')).toHaveCSS('opacity', '0')
    await row.hover()
    await expect(row.locator('.nav-actions')).toHaveCSS('opacity', '1')
    await page.mouse.move(900, 500)
  }
  await shotThemes(page, info, 'cs1-side')

  // A folder opens in place, and the drawer stays open.
  const folder = n.getByRole('button', { name: 'Cardiology', exact: true })
  await expect(folder).toHaveAttribute('aria-expanded', 'false')
  await folder.click()
  await expect(folder).toHaveAttribute('aria-expanded', 'true')
  await expect(n.getByRole('group', { name: 'Cardiology' }).getByRole('link')).toHaveText(['ECG leads and the areas they show', 'Heart failure drugs compared'])
  if (isPhone(info)) await expect(page.locator('.app-frame')).toHaveClass(/nav-open/)
  await shotThemes(page, info, 'cs2-folder')
  await folder.click()
  await expect(n.getByRole('group', { name: 'Cardiology' })).toHaveCount(0)
  // Nothing in the side is wider than the side.
  expect(await n.evaluate((el) => [...el.querySelectorAll('*')].filter((e) => e.getBoundingClientRect().right > el.getBoundingClientRect().right + 1).length)).toBe(0)

  // The same list in the panel beside an app.
  await page.goto('/files/all')
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  await panelOf(page).getByRole('button', { name: 'Chats', exact: true }).click()
  await expect(headings(page).first()).toHaveText('Pinned')
  await panelOf(page).getByRole('button', { name: 'Cardiology', exact: true }).click()
  await expect(panelOf(page).getByRole('button', { name: 'ECG leads and the areas they show', exact: true })).toBeVisible()
  await shotThemes(page, info, 'cs3-panel')
  expect(policy).toEqual([])
})

test('copilot side: the days are those of the person’s time zone', async ({ page, baseURL }, info) => {
  await start(page, baseURL!, info, 'cz')
  // On an island 14 hours ahead it is Friday already.
  await madeUpChats(page, { timeZone: 'Pacific/Kiritimati' })
  await page.goto('/copilot')
  const n = await nav(page, 'Chats')
  const under = (name: string) => n.locator(`h3:text-is("${name}") + div`)
  await expect(under('Today')).toContainText('Heart murmurs')
  await expect(under('Yesterday')).toContainText('Train or bus')
})

test('copilot side: come back to, it is there at once', async ({ page, baseURL }, info) => {
  await start(page, baseURL!, info, 'cm')
  await madeUpChats(page, { timeZone: 'Pacific/Kiritimati' })
  await openApp(page, 'Copilot')
  const n = await nav(page, 'Chats')
  await n.getByRole('button', { name: 'Cardiology', exact: true }).click()
  await expect(n.getByRole('link', { name: 'ECG leads' })).toBeVisible()
  if (isPhone(info)) await page.keyboard.press('Escape')
  await openApp(page, 'Dashboard')
  // The server's answers are held back: what shows is what was there.
  let go = () => {}
  const wait = new Promise<void>((done) => { go = done })
  await page.route(/\/api\/v1\/(copilot|me\/timezone)/, async (r) => { await wait; await r.fallback() })
  await openApp(page, 'Copilot')
  await nav(page, 'Chats')
  await expect(headings(page)).toHaveText(['Pinned', 'Folders', 'Today', 'Yesterday', 'This week', 'October', 'September'], { timeout: 2000 })
  await expect(n.locator('h3:text-is("Yesterday") + div')).toContainText('Train or bus')
  await n.getByRole('button', { name: 'Cardiology', exact: true }).click()
  await expect(n.getByRole('link', { name: 'ECG leads' })).toBeVisible({ timeout: 2000 })
  go()
})

test('copilot side: every action', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  await start(page, baseURL!, info, 'ca')
  await openCopilot(page)
  await expect((await nav(page, 'Chats')).getByText('No chats yet')).toBeVisible()
  await expect(headings(page)).toHaveCount(0)
  await shotThemes(page, info, 'cs4-empty')
  await page.goto('/copilot')
  await page.getByRole('textbox', { name: 'Ask the Copilot' }).fill('Hello there')
  await sendChat(page)
  await expect(page.locator('.cp-turn').last().locator('.cp-answer-tools')).toBeVisible({ timeout: 30_000 })
  // Named by hand, so that no later name replaces it.
  const pick = async (what: string, action: string) => {
    await (await nav(page, 'Chats')).getByRole('button', { name: `Actions for ${what}`, exact: true }).click()
    await page.getByRole('menuitem', { name: action, exact: true }).click()
  }
  const chat = side(page).getByRole('link', { name: 'Greeting' })
  await pick('Hello there', 'Rename')
  await page.getByRole('dialog', { name: 'Rename chat' }).getByLabel('Title').fill('Greeting')
  await page.keyboard.press('Enter')
  await nav(page, 'Chats')
  await expect(chat).toBeVisible()
  await expect(headings(page)).toHaveText(['Today'])

  await pick('Greeting', 'Pin')
  await nav(page, 'Chats')
  await expect(headings(page)).toHaveText(['Pinned'])
  await pick('Greeting', 'Unpin')
  await nav(page, 'Chats')
  await expect(headings(page)).toHaveText(['Today'])

  // A folder made (the drawer waits behind the dialog), a chat moved in.
  await side(page).getByRole('button', { name: 'New folder' }).click()
  await page.getByRole('dialog', { name: 'New folder' }).getByLabel('Name').fill('Planning')
  await page.keyboard.press('Enter')
  await expect(side(page).getByRole('button', { name: 'Planning', exact: true })).toBeVisible()
  await expect(headings(page)).toHaveText(['Folders', 'Today'])
  await pick('Greeting', 'Move to folder')
  await page.getByRole('dialog', { name: 'Move to folder' }).getByRole('button', { name: 'Planning' }).click()
  await nav(page, 'Chats')
  await expect(headings(page)).toHaveText(['Folders'])
  await side(page).getByRole('button', { name: 'Planning', exact: true }).click()
  await expect(side(page).getByRole('group', { name: 'Planning' }).getByRole('link', { name: 'Greeting' })).toBeVisible()
  await pick('Planning', 'Rename')
  await page.getByRole('dialog', { name: 'Rename folder' }).getByLabel('Name').fill('Plans')
  await page.keyboard.press('Enter')
  await nav(page, 'Chats')
  await expect(side(page).getByRole('button', { name: 'Plans', exact: true })).toHaveAttribute('aria-expanded', 'true')

  if (!isPhone(info)) {
    // The keyboard: the folder closes and opens, its menu button is next.
    await side(page).getByRole('button', { name: 'Plans', exact: true }).focus()
    await page.keyboard.press('Enter')
    await expect(chat).toHaveCount(0)
    await page.keyboard.press('Enter')
    await expect(chat).toBeVisible()
    await page.keyboard.press('Tab')
    await expect(side(page).getByRole('button', { name: 'Actions for Plans' })).toBeFocused()
    await page.keyboard.press('Enter')
    await expect(page.getByRole('menuitem', { name: 'New chat' })).toBeFocused()
    await page.keyboard.press('Escape')
    await expect(page.getByRole('menu')).toHaveCount(0)
    // A right click opens a chat's menu too.
    await chat.click({ button: 'right' })
    await expect(page.getByRole('menuitem', { name: 'Move to folder' })).toBeVisible()
    await page.keyboard.press('Escape')
  }

  await pick('Plans', 'Delete folder')
  await page.getByRole('dialog').getByRole('button', { name: 'Delete folder' }).click()
  await nav(page, 'Chats')
  await expect(headings(page)).toHaveText(['Today'])

  await pick('Greeting', 'Share link')
  await nav(page, 'Chats')
  await expect(chat.getByRole('img', { name: 'Shared by link' })).toBeVisible()
  await pick('Greeting', 'Stop sharing')
  await nav(page, 'Chats')
  await expect(chat.getByRole('img')).toHaveCount(0)

  // Search: a chat found, and none.
  const search = side(page).getByRole('searchbox', { name: 'Search chats' })
  await search.fill('Greeting')
  await expect(headings(page)).toHaveText(['Found'])
  await expect(chat).toBeVisible()
  await search.fill('zebra')
  await expect(side(page).getByText('No chats match')).toBeVisible()
  await search.fill('')

  // The archive and back, with the drawer open all the while.
  await expect(chat).toBeVisible()
  await pick('Greeting', 'Archive')
  await nav(page, 'Chats')
  await expect(side(page).getByText('No chats yet')).toBeVisible()
  await side(page).getByRole('button', { name: 'Archive', exact: true }).click()
  await expect(chat).toBeVisible()
  await shotThemes(page, info, 'cs5-archive')
  await pick('Greeting', 'Unarchive')
  await nav(page, 'Chats')
  await expect(side(page).getByText('Nothing archived')).toBeVisible()
  await side(page).getByRole('button', { name: 'Back to chats' }).click()
  await expect(chat).toBeVisible()

  // The panel's list does the same: pin there, then delete with Undo.
  await page.goto('/files/all')
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  const panel = panelOf(page)
  await panel.getByRole('button', { name: 'Chats', exact: true }).click()
  const act = async (action: string) => {
    await panel.getByRole('button', { name: 'Actions for Greeting' }).click()
    await page.getByRole('menuitem', { name: action, exact: true }).click()
  }
  await act('Pin')
  await expect(headings(page)).toHaveText(['Pinned'])
  await act('Delete')
  await expect(panel.getByText('No chats yet')).toBeVisible()
  await page.getByRole('button', { name: 'Undo' }).click()
  await panel.getByRole('button', { name: 'Greeting', exact: true }).click()
  await expect(panel.locator('.cp-turn')).toHaveCount(1)
  expect(policy).toEqual([])
})
