// Send to a chat, on files in Files (screens/talk/SendToChat.tsx), on a
// computer, a phone and an iPhone (WebKit): from the row's menu, the
// details' Sharing and the viewer, the chat is chosen and shows the file
// as a card, shared with its members to view; a file has no chat of its
// own any more. Screenshots sf1-sf5.
import { expect, test, type Page } from '@playwright/test'
import * as a11y from './a11y'
import { api, isPhone, openDetails, password, section, shot, uploadFile } from './helpers'
import * as phone from './phone-audit'
import { pair } from './talkpair'

const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=', 'base64')

async function sendTo(page: Page, chat: string) {
  const dlg = page.getByRole('dialog', { name: 'Send to a chat' })
  await dlg.getByRole('button', { name: chat, exact: true }).click()
  await expect(page.getByText(`Sent to ${chat}`).last()).toBeVisible()
  await expect(dlg).toHaveCount(0)
}

test('files: sent to a chat from the menu, Sharing and the viewer', async ({ browser, baseURL }, info) => {
  test.setTimeout(240_000)
  const { ada, ben, a, b, benName } = await pair(browser, baseURL!, info, 'sf')
  const page = ada.page
  await uploadFile(baseURL!, a, '/Plan.txt', Buffer.from('the plan'))
  await uploadFile(baseURL!, a, '/Dot.png', PNG)
  const card = (p: Page, name: string) => p.locator('.talk-msg').filter({ hasText: name })

  // The row's menu.
  await page.goto('/files')
  await page.getByRole('button', { name: 'Actions for Plan.txt' }).click()
  await expect(page.getByRole('menuitem', { name: 'Chat', exact: true })).toHaveCount(0)
  await page.getByRole('menuitem', { name: 'Send to a chat' }).click()
  const dlg = page.getByRole('dialog', { name: 'Send to a chat' })
  await expect(dlg.getByText('Everyone in the chat can view Plan.txt')).toBeVisible()
  await expect(dlg.getByRole('button', { name: benName, exact: true })).toBeEnabled()
  await shot(page, info, 'sf1-choose')
  expect((await a11y.audit(page, info, 'send to a chat', [], 'dialog[open]')).fresh).toEqual([])
  if (isPhone(info)) expect(await phone.audit(page, info, 'send-to-a-chat', { focus: false })).toEqual([])
  await sendTo(page, benName)
  await expect(card(ben.page, 'Plan.txt')).toBeVisible()
  await shot(ben.page, info, 'sf2-card')

  // Ben can read it, and only that.
  const client = await api(baseURL!, b, password)
  const shared = (await client.call('GET', '/shares/with-me')) as { shares: Array<{ name: string; role: string }> }
  await client.dispose()
  expect(shared.shares.find((x) => x.name === 'Plan.txt')?.role).toBe('view')

  // The details: no Chat section; Sharing has the button and then lists
  // Ben.
  const details = await openDetails(page, 'Dot.png')
  await expect(details.getByRole('button', { name: 'Chat', exact: true })).toHaveCount(0)
  const sharing = await section(details, 'Sharing')
  await expect(sharing.getByText(benName)).toHaveCount(0)
  await sharing.getByRole('button', { name: 'Send to a chat' }).click()
  await sendTo(page, benName)
  await expect(sharing.getByText(benName)).toBeVisible()
  await shot(page, info, 'sf3-sharing')
  await details.getByRole('button', { name: 'Close details' }).click()

  // The viewer: Escape closes the dialog, not the picture under it.
  await page.getByRole('link', { name: 'Dot.png' }).click()
  const viewer = page.getByRole('dialog', { name: 'Dot.png' })
  await viewer.getByRole('button', { name: 'Send to a chat' }).click()
  await expect(dlg).toBeVisible()
  await shot(page, info, 'sf4-viewer')
  await page.keyboard.press('Escape')
  await expect(dlg).toHaveCount(0)
  await expect(viewer).toBeVisible()
  await viewer.getByRole('button', { name: 'Send to a chat' }).click()
  await sendTo(page, benName)
  await expect(viewer).toBeVisible()
  await expect(card(ben.page, 'Dot.png')).toHaveCount(2)
  await shot(ben.page, info, 'sf5-cards')
  for (const p of [ada, ben]) await p.ctx.close()
})
