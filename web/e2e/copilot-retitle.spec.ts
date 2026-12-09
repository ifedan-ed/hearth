// A chat named again as its conversation moves on (internal/copilot
// retitle.go): after an answer the title model checks the title in the
// background; a new title comes on the live event stream (copilot_title)
// and the chat's header and the history show it without a reload. The
// stand-in's check answers KEEP unless the question starts with "New
// topic: ", and its first title is empty (a chat keeps its first words),
// so choosing it as the title model changes no other spec's titles.
import { expect, test } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, nav, openCopilot, password, sendChat, shot, signIn, signedIn, unique } from './helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the chat runs with the stand-in model (E2E_COPILOT_STANDIN=1)')

test('copilot: a chat that moves on is named again, live', async ({ page, baseURL }, info) => {
  test.setTimeout(90_000)
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('PUT', '/admin/copilot/title-model', { model: 'standin' })
  await admin.dispose()
  const name = unique(info, 'rt')
  await makeUser(baseURL!, name, { displayName: 'Rita Title' })
  await signIn(page, name, password)
  await signedIn(page)
  await openCopilot(page)

  const ask = async (text: string) => {
    await page.getByRole('textbox', { name: 'Ask the Copilot' }).fill(text)
    await sendChat(page)
    await expect(page.getByRole('button', { name: 'Send' })).toBeVisible({ timeout: 30_000 })
    await expect(page.locator('.cp-turn').last().locator('.cp-answer-tools')).toBeVisible()
  }
  const heading = page.locator('.cp-head h1')
  await ask('what changed in the stock levels')
  await expect(page).toHaveURL(/\/copilot\/c\/\d+$/)
  await expect(heading).toHaveText('what changed in the stock levels')
  if (!isPhone(info)) await expect((await nav(page, 'Chats')).getByRole('link', { name: 'what changed in the stock levels' })).toBeVisible()
  await shot(page, info, 'retitle-01-first-words')

  // The page is never loaded again: a mark on it stays.
  await page.evaluate(() => { (window as unknown as { stayed: boolean }).stayed = true })
  await ask('New topic: Garden ideas')
  await expect(heading).toHaveText('Garden ideas', { timeout: 15_000 })
  await expect(page).toHaveTitle(/^Garden ideas - /)
  const chats = await nav(page, 'Chats')
  await expect(chats.getByRole('link', { name: 'Garden ideas' })).toBeVisible()
  await expect(chats.getByRole('link', { name: 'what changed in the stock levels' })).toHaveCount(0)
  expect(await page.evaluate(() => (window as unknown as { stayed?: boolean }).stayed)).toBe(true)
  await shot(page, info, 'retitle-02-named-again')
})
