// A direct chat or Note to self hidden from one's list (internal/talk
// rooms.go Hide), on desktop, phone and iPhone (WebKit): Chat details,
// Hide chat takes a direct chat out of Ben's list (not Ada's) and it
// comes back with Ada's next message; Note to self hides too and comes
// back from New. Screenshots th1-th2.
import { expect, test, type Page } from '@playwright/test'
import { isPhone, shot } from './helpers'
import { openTalk, pair, say } from './talkpair'

test('talk: a direct chat or Note to self hidden until a new message', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const { ada, ben, adaName } = await pair(browser, baseURL!, info, 'hide')
  const row = (p: Page, name: string) => p.getByRole('listitem').filter({ hasText: name })

  // Ben hides the chat from its details.
  await ben.page.getByRole('button', { name: 'Chat details' }).click()
  await ben.page.getByRole('button', { name: 'Hide chat' }).click()
  await expect(ben.page).toHaveURL(/\/talk$/)
  await expect(row(ben.page, adaName)).toHaveCount(0)
  await shot(ben.page, info, 'th1-hidden')

  // Ada's next message brings it back, unread.
  await say(ada.page, info, 'Still there?')
  await expect(row(ben.page, adaName)).toBeVisible()
  await expect(row(ben.page, adaName).locator('.talk-unread')).toBeVisible()
  await shot(ben.page, info, 'th2-back')

  // Note to self: hidden, then opened again from New.
  const nts = (p: Page) => row(p, 'Note to self')
  await openTalk(ada.page)
  await ada.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.page.getByRole('menuitem', { name: 'Note to self' }).click()
  await expect(ada.page).toHaveURL(/\/talk\/r\/\d+/)
  await say(ada.page, info, 'Milk')
  await ada.page.getByRole('button', { name: 'Chat details' }).click()
  await ada.page.getByRole('button', { name: 'Hide chat' }).click()
  await expect(ada.page).toHaveURL(/\/talk$/)
  await expect(nts(ada.page)).toHaveCount(0)
  await ada.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.page.getByRole('menuitem', { name: 'Note to self' }).click()
  await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Milk' })).toBeVisible()
  if (isPhone(info)) await openTalk(ada.page)
  await expect(nts(ada.page)).toBeVisible()
})
