// Muting a chat in Talk (internal/talk rooms.go SetMuted), on desktop,
// phone and iPhone (WebKit): Mute in the chat's details marks the chat
// muted in the list, its unread count in
// grey; Hearth keeps it, so another tab of the same person shows it muted
// too, and after a reload; the other person's list is unchanged; turning
// Mute off takes it back. Screenshots tm1-tm3.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { isPhone, shot } from './helpers'
import { pair, say } from './talkpair'

// mute switches the open chat's mute as a person would there.
async function mute(page: Page, info: TestInfo, on: boolean) {
  await page.getByRole('button', { name: 'Chat details' }).click()
  const sw = page.getByRole('switch', { name: 'Mute' })
  await expect(sw).toHaveAttribute('aria-checked', on ? 'false' : 'true')
  await sw.click()
  await expect(sw).toHaveAttribute('aria-checked', on ? 'true' : 'false')
  // The side panel on a wide screen, a sheet on a phone: either closes.
  if (isPhone(info)) await page.getByRole('button', { name: 'Close' }).first().click()
  else await page.getByRole('button', { name: 'Chat details' }).click()
}

const row = (page: Page, name: string) => page.getByRole('listitem').filter({ hasText: name })

test('talk: a muted chat is muted on every device of the person, not for others', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const { ada, ben, adaName, benName } = await pair(browser, baseURL!, info, 'mute')
  await mute(ada.page, info, true)
  if (isPhone(info)) await ada.page.goto('/talk')
  await expect(row(ada.page, benName).getByLabel('Muted')).toBeVisible()
  await shot(ada.page, info, 'tm1-muted')

  // Another tab of Ada's, and a reload: still muted (Hearth keeps it).
  const tab = await ada.ctx.newPage()
  await tab.goto('/talk')
  await expect(row(tab, benName).getByLabel('Muted')).toBeVisible()
  await tab.reload()
  await expect(row(tab, benName).getByLabel('Muted')).toBeVisible()

  // A new message: counted, in grey (no tab of Ada's has the chat open,
  // which would read it); Ben's list has no mute mark.
  await ada.page.goto('/talk')
  await say(ben.page, info, 'Anyone there?')
  await expect(row(tab, benName).locator('.talk-unread.muted')).toBeVisible()
  await shot(tab, info, 'tm2-muted-unread')
  await ben.page.goto('/talk')
  await expect(row(ben.page, adaName)).toBeVisible()
  await expect(row(ben.page, adaName).getByLabel('Muted')).toHaveCount(0)

  // Unmuted from the chat: the mark goes in the other tab too.
  await row(ada.page, benName).click()
  await mute(ada.page, info, false)
  await expect(row(tab, benName).getByLabel('Muted')).toHaveCount(0)
  await shot(tab, info, 'tm3-unmuted')
})
