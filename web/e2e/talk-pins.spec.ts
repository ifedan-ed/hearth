// Pinned messages in Talk (internal/talk pins.go; web pins.ts), on
// desktop, phone and iPhone (WebKit): a message's actions (hover, or a
// hold on a touch screen) have Pin; the chat's pinned bar shows it at once
// for the one who pinned and live for the other person; a second pin
// makes the bar "Pinned 1 of 2" and a click goes on to the next; Unpin
// takes it away for both; a pinned message deleted for everyone loses its
// pin. Screenshots tp1-tp4.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { isPhone, shot } from './helpers'
import { hold, pair, say } from './talkpair'

const message = (page: Page, text: string) => page.locator('.talk-messages .talk-msg').filter({ hasText: text })
const bar = (page: Page) => page.locator('.talk-pinned-bar')

// actions shows a message's actions as a person would.
async function actions(page: Page, info: TestInfo, text: string) {
  const msg = message(page, text)
  await expect(msg).not.toHaveClass(/pending/)
  if (isPhone(info)) await hold(page, msg.locator('.talk-bubble'))
  else await msg.locator('.talk-bubble').hover()
  const tools = msg.getByRole('toolbar', { name: 'Message actions' })
  await expect(tools).toBeVisible()
  return tools
}

test('talk: a pinned message shows in the chat\'s bar for everyone, live', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const { ada, ben } = await pair(browser, baseURL!, info, 'pin')
  await say(ada.page, info, 'Meet at the north gate')
  await say(ada.page, info, 'Bring the tickets')
  await expect(message(ben.page, 'Bring the tickets')).toBeVisible()

  // Pinned from the message's actions: the bar at once, live for Ben.
  await (await actions(ada.page, info, 'Meet at the north gate')).getByRole('button', { name: 'Pin' }).click()
  await expect(bar(ada.page)).toContainText('Meet at the north gate')
  await expect(bar(ben.page)).toContainText('Meet at the north gate')
  await expect(bar(ben.page)).toContainText('Pinned')
  await shot(ada.page, info, 'tp1-pinned')
  if (!isPhone(info)) await ada.page.mouse.move(2, 2)

  // A second pin, by Ben: "1 of 2", the newest first; a click goes on.
  await (await actions(ben.page, info, 'Bring the tickets')).getByRole('button', { name: 'Pin' }).click()
  await expect(bar(ada.page)).toContainText('Pinned 1 of 2')
  await expect(bar(ada.page)).toContainText('Bring the tickets')
  await bar(ada.page).click()
  await expect(bar(ada.page)).toContainText('Pinned 2 of 2')
  await expect(bar(ada.page)).toContainText('Meet at the north gate')
  await shot(ada.page, info, 'tp2-two-pins')
  if (!isPhone(info)) await ben.page.mouse.move(2, 2)

  // Unpin from the pinned message's actions: gone for both.
  await (await actions(ben.page, info, 'Bring the tickets')).getByRole('button', { name: 'Unpin' }).click()
  await expect(bar(ada.page)).not.toContainText('Bring the tickets')
  await expect(bar(ben.page)).toContainText('Meet at the north gate')
  await shot(ben.page, info, 'tp3-unpinned')
  // Opened afresh: the list says the chat has pins, and the bar is read.
  // (A chat with none asks for no pins as it opens: talk.spec's speed.)
  await ben.page.reload()
  await expect(bar(ben.page)).toContainText('Meet at the north gate')
  if (!isPhone(info)) await ben.page.mouse.move(2, 2)

  // Deleted for everyone: its pin goes too, and the bar with it.
  await (await actions(ada.page, info, 'Meet at the north gate')).getByRole('button', { name: 'Delete' }).click()
  await ada.page.getByRole('dialog', { name: 'Delete message' }).getByRole('button', { name: 'Delete for everyone' }).click()
  await expect(bar(ada.page)).toHaveCount(0)
  await expect(bar(ben.page)).toHaveCount(0)
  await shot(ben.page, info, 'tp4-deleted-unpinned')
})
