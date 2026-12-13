// Forward on the web (as the apps forward, docs/talk-format.md,
// "Forwarded"): Ada forwards Ben's message into the same chat; both see
// it marked "Forwarded from" with Ben's name. Screenshot tf1.
import { expect, test } from '@playwright/test'
import { isPhone, shot } from './helpers'
import { hold, pair, say } from './talkpair'

test('talk: a message forwarded is marked with whose it was', async ({ browser, baseURL }, info) => {
  test.setTimeout(150_000)
  const { ada, ben, benName } = await pair(browser, baseURL!, info, 'fw')
  await say(ben.page, info, 'Edale car park fills by 9:30')
  const msg = ada.page.locator('.talk-messages .talk-msg').filter({ hasText: 'Edale car park' }).first()
  await expect(msg).not.toHaveClass(/pending/)
  if (isPhone(info)) await hold(ada.page, msg.locator('.talk-bubble'))
  else await msg.locator('.talk-bubble').hover()
  await msg.getByRole('button', { name: 'Forward' }).click()
  const dialog = ada.page.getByRole('dialog', { name: 'Forward to' })
  await expect(dialog).toBeVisible()
  await dialog.getByRole('button').filter({ hasText: benName }).first().click()
  for (const page of [ada.page, ben.page]) {
    await expect(page.locator('.talk-fwd').filter({ hasText: benName })).toBeVisible({ timeout: 20_000 })
  }
  await shot(ada.page, info, 'tf1-forwarded')
})
