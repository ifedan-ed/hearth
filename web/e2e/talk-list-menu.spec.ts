// The chat list's menu and deleting a chat (docs/decisions.md, "Deleting
// a chat"), on a computer, a phone and an iPhone (WebKit): the menu by a
// right click, the … button and Shift+F10, on phones by a press and hold;
// marking unread and read; a chat deleted for oneself leaves every tab
// and comes back with the next message alone, while the other person
// keeps everything; Note to self emptied; a group deleted for everyone by
// its owner after a question. Screenshots lm1-lm6.
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import * as a11y from './a11y'
import { api, isPhone, password, shot } from './helpers'
import * as phone from './phone-audit'
import { hold, openTalk, pair, person, say } from './talkpair'

const row = (page: Page, name: string) => page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: name })

// menuOf opens a chat's menu as the screen's people do.
async function menuOf(page: Page, info: TestInfo, r: Locator) {
  if (isPhone(info)) await hold(page, r)
  else await r.click({ button: 'right' })
  const menu = page.getByRole('menu')
  await expect(menu).toBeVisible()
  return menu
}

async function choose(page: Page, info: TestInfo, r: Locator, item: string) {
  await (await menuOf(page, info, r)).getByRole('menuitem', { name: item, exact: true }).click()
}

// answer presses the question's own button.
async function answer(page: Page, action: string) {
  await page.getByRole('dialog', { name: action }).getByRole('button', { name: action, exact: true }).click()
}

test('talk: the list\'s menu, and a chat deleted for oneself', async ({ browser, baseURL }, info) => {
  test.setTimeout(240_000)
  const { ada, ben, b, adaName, benName } = await pair(browser, baseURL!, info, 'lm')
  const page = ben.page
  // Ada's "Hi" is read before the list is looked at.
  const client = await api(baseURL!, b, password)
  await expect.poll(async () => ((await client.call('GET', '/talk/rooms')) as { rooms: Array<{ unread: number }> }).rooms[0].unread).toBe(0)
  await client.dispose()
  await openTalk(page)
  const chat = row(page, adaName)

  // What it offers, and that it closes with the focus back on the chat.
  let menu = await menuOf(page, info, chat)
  for (const item of ['Open', 'Mark as unread', 'Add to favourites', 'Mute', 'Chat details', 'Hide chat', 'Delete chat']) {
    await expect(menu.getByRole('menuitem', { name: item, exact: true })).toBeVisible()
  }
  await expect(menu.getByRole('menuitem', { name: 'Leave' })).toHaveCount(0)
  await expect(menu.getByRole('menuitem', { name: 'Delete for everyone' })).toHaveCount(0)
  await shot(page, info, 'lm1-menu')
  expect((await a11y.audit(page, info, 'talk list menu', [], '.rowmenu')).fresh).toEqual([])
  if (isPhone(info)) expect(await phone.audit(page, info, 'talk-list-menu', { focus: false })).toEqual([])
  await page.keyboard.press('Escape')
  await expect(menu).toHaveCount(0)
  await expect(chat.getByRole('link')).toBeFocused()
  // Holding or right clicking did not open the chat.
  await expect(page).toHaveURL(/\/talk$/)
  if (!isPhone(info)) {
    await page.keyboard.press('Shift+F10')
    await expect(page.getByRole('menu')).toBeVisible()
    await page.keyboard.press('Escape')
    await chat.hover()
    await chat.getByRole('button', { name: `Actions for ${adaName}` }).click()
    await expect(page.getByRole('menu')).toBeVisible()
    await page.keyboard.press('Escape')
  }

  // Unread to come back to, in every tab, and read again.
  const tab = await ben.ctx.newPage()
  await openTalk(tab)
  await choose(page, info, chat, 'Mark as unread')
  await expect(chat.locator('.talk-unread')).toHaveText('1')
  await expect(row(tab, adaName).locator('.talk-unread')).toHaveText('1')
  await choose(page, info, chat, 'Mark as read')
  await expect(chat.locator('.talk-unread')).toHaveCount(0)
  await expect(row(tab, adaName).locator('.talk-unread')).toHaveCount(0)
  // Read by opening it, too.
  await choose(page, info, chat, 'Mark as unread')
  await expect(chat.locator('.talk-unread')).toBeVisible()
  await chat.click()
  await expect(page.locator('.talk-msg').filter({ hasText: 'Hi' })).toBeVisible()
  await expect(row(tab, adaName).locator('.talk-unread')).toHaveCount(0)

  // Chat details from the menu.
  await openTalk(page)
  await choose(page, info, chat, 'Chat details')
  await expect(page.getByRole('complementary', { name: 'Chat details' })).toBeVisible()
  await expect(page).toHaveURL(/\/talk\/r\/\d+$/)

  // Deleted: asked first; gone here and in the other tab, which had the
  // chat open and loaded.
  await tab.bringToFront()
  await row(tab, adaName).click()
  await expect(tab.locator('.talk-msg').filter({ hasText: 'Hi' })).toBeVisible()
  const off = await person(browser, info, b)
  await openTalk(off.page)
  await expect(row(off.page, adaName)).toBeVisible()
  await off.ctx.setOffline(true)
  await openTalk(page)
  await choose(page, info, chat, 'Delete chat')
  await expect(page.getByRole('dialog')).toContainText(`${adaName} keeps them`)
  await shot(page, info, 'lm2-question')
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click()
  await expect(chat).toBeVisible()
  await choose(page, info, chat, 'Delete chat')
  await answer(page, 'Delete chat')
  await expect(chat).toHaveCount(0)
  await expect(tab.getByText("This chat doesn't exist, or you're not in it")).toBeVisible()

  // A tab whose network was gone meanwhile follows once it is back, with
  // no reload.
  await expect(row(off.page, adaName)).toBeVisible()
  await off.ctx.setOffline(false)
  await expect(row(off.page, adaName)).toHaveCount(0)
  await off.ctx.close()

  // Ada has it all, and writes: Ben's chat is back with that alone.
  await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Hi' })).toBeVisible()
  await say(ada.page, info, 'Are you there?')
  await expect(chat).toContainText('Are you there?')
  for (const p of [page, tab]) {
    await openTalk(p)
    await row(p, adaName).click()
    await expect(p.locator('.talk-msg').filter({ hasText: 'Are you there?' })).toBeVisible()
    await expect(p.locator('.talk-msg')).toHaveCount(1)
  }
  await shot(page, info, 'lm3-back')
  await say(page, info, 'Yes')
  await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Yes' })).toBeVisible()
  await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Hi' })).toBeVisible()
  await openTalk(ada.page)
  await expect(row(ada.page, benName)).toBeVisible()
  for (const p of [ada, ben]) await p.ctx.close()
})

test('talk: Note to self emptied, a group left by one and deleted for everyone by its owner', async ({ browser, baseURL }, info) => {
  test.setTimeout(240_000)
  const { ada, ben, a, benName } = await pair(browser, baseURL!, info, 'lg')
  const page = ada.page
  await openTalk(page)
  await page.getByRole('button', { name: 'New', exact: true }).first().click()
  await page.getByRole('menuitem', { name: 'Note to self' }).click()
  await say(page, info, 'Milk')
  await expect(page.locator('.talk-msg').filter({ hasText: 'Milk' })).not.toHaveClass(/pending/)
  await openTalk(page)
  const menu = await menuOf(page, info, row(page, 'Note to self'))
  await expect(menu.getByRole('menuitem', { name: 'Mute', exact: true })).toHaveCount(0)
  await menu.getByRole('menuitem', { name: 'Delete chat' }).click()
  await expect(page.getByRole('dialog')).toContainText('They cannot be brought back')
  await answer(page, 'Delete chat')
  await expect(row(page, 'Note to self')).toHaveCount(0)
  await page.getByRole('button', { name: 'New', exact: true }).first().click()
  await page.getByRole('menuitem', { name: 'Note to self' }).click()
  await expect(page.getByRole('heading', { name: 'Note to self', level: 1 })).toBeVisible()
  await expect(page.locator('.talk-msg')).toHaveCount(0)

  // Two groups of Ada's with Ben in them.
  const client = await api(baseURL!, a, password)
  const { rooms } = (await client.call('GET', '/talk/rooms')) as { rooms: Array<{ peer?: { user: number } }> }
  const benId = rooms.find((r) => r.peer)!.peer!.user
  for (const name of ['Garden', 'Picnic']) await client.call('POST', '/talk/rooms', { kind: 'group', name, members: [benId], standard: true })
  await client.dispose()
  await openTalk(page)
  await openTalk(ben.page)
  // Ben is no owner: he can leave.
  const bens = await menuOf(ben.page, info, row(ben.page, 'Garden'))
  await expect(bens.getByRole('menuitem', { name: 'Delete for everyone' })).toHaveCount(0)
  await expect(bens.getByRole('menuitem', { name: 'Hide chat' })).toHaveCount(0)
  await bens.getByRole('menuitem', { name: 'Leave', exact: true }).click()
  await answer(ben.page, 'Leave')
  await expect(row(ben.page, 'Garden')).toHaveCount(0)
  await expect(row(ben.page, 'Picnic')).toBeVisible()

  await menuOf(page, info, row(page, 'Picnic'))
  await shot(page, info, 'lm4-group-menu')
  await page.getByRole('menuitem', { name: 'Delete for everyone' }).click()
  await expect(page.getByRole('dialog')).toContainText('for all 2 members')
  await shot(page, info, 'lm5-everyone')
  await answer(page, 'Delete for everyone')
  await expect(row(page, 'Picnic')).toHaveCount(0)
  await expect(row(ben.page, 'Picnic')).toHaveCount(0)
  await expect(row(page, benName)).toBeVisible()
  await shot(page, info, 'lm6-list')
  for (const p of [ada, ben]) await p.ctx.close()
})
