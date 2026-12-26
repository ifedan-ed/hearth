// Chats with people of other servers (internal/talk far.go, servers.go), on
// the web: who asks to chat stands over the chats with Accept and Decline,
// reached from its notification; accepted, the chat opens with what was
// written and goes on as any Standard chat, the other person's address
// under their name. While its server is away a message is Not sent, and
// Retry sends it once. A chat is started from here by an address, says so
// until it is accepted, and takes nothing more once declined. The other
// server is a small stand-in that signs (other-server.ts); two whole
// servers are TestTalkBetweenServers and TestTalkFarAnswers
// (internal/httpapi). Runs at desktop and phone width and on the iPhone.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, password, shot, signedIn, signIn, unique, watchPolicy } from './helpers'
import { talkServer } from './other-server'

const room = (page: Page) => page.locator('.talk-room')

async function write(page: Page, info: TestInfo, text: string) {
  const box = room(page).getByRole('textbox', { name: 'Message' })
  await box.fill(text)
  if (isPhone(info)) await room(page).getByRole('button', { name: 'Send', exact: true }).click()
  else await box.press('Enter')
}

const message = (page: Page, text: string) => room(page).locator('.talk-msg').filter({ hasText: text })

test('a chat asked for from another server', async ({ page, baseURL }, info) => {
  const ben = unique(info, 'tsb')
  await makeUser(baseURL!, ben, { displayName: 'Ben Okafor' })
  const there = await talkServer(baseURL!)
  try {
    there.state.messages.push({ seq: 1, num: 1, at: new Date().toISOString(), from: there.ana, kind: 1, client: Buffer.alloc(16, 7).toString('base64'),
      payload: Buffer.from(JSON.stringify({ v: 1, text: 'Are you coming on Thursday?' })).toString('base64') })
    await there.ask(ben)
    await there.ask(ben, 'A very long name of somebody nobody here has ever heard of', `press.office.of.the.summer.fair@${there.address}`)

    const bad = watchPolicy(page)
    await signIn(page, ben, password)
    await signedIn(page)
    await page.getByRole('button', { name: /^Notifications/ }).click()
    await page.getByRole('dialog', { name: 'Notifications' }).getByText(`Ana Sousa (${there.ana}) wants to chat`).click()
    await expect(page).toHaveURL(/\/talk$/)
    const asking = page.getByRole('list', { name: 'Wants to chat' }).getByRole('listitem')
    await expect(asking).toHaveCount(2)
    await expect(asking.filter({ hasText: 'Ana Sousa' })).toContainText(there.ana)
    await shot(page, info, 'far1-asking')
    await asking.filter({ hasText: 'A very long name' }).getByRole('button', { name: 'Decline' }).click()
    await expect(asking).toHaveCount(1)

    // Accepted: it opens, with what was written.
    await asking.getByRole('button', { name: 'Accept' }).click()
    await expect(room(page).getByRole('heading', { name: 'Ana Sousa', level: 1 })).toBeVisible()
    await expect(room(page).locator('.talk-room-sub')).toHaveText(there.ana)
    await expect(room(page).getByRole('img', { name: 'Standard' })).toBeVisible()
    await expect(message(page, 'Are you coming on Thursday?')).toBeVisible()
    await write(page, info, 'Yes, by train')
    await expect(message(page, 'Yes, by train').getByRole('img', { name: 'Sent' })).toBeVisible()
    await there.say('See you at the station')
    await expect(message(page, 'See you at the station')).toBeVisible()

    // What works on one server only is not offered.
    for (const name of ['Call', 'Video call', 'GIFs and stickers', 'Record voice message']) await expect(room(page).getByRole('button', { name, exact: true })).toHaveCount(0)
    await room(page).getByRole('button', { name: 'Add', exact: true }).click()
    await expect(page.getByRole('menuitem')).toHaveText(['Create a thread'])
    await page.keyboard.press('Escape')

    // Its server away: not sent, and sent once with Retry.
    there.state.away = true
    await write(page, info, 'Which platform?')
    there.closeCalls()
    await expect(message(page, 'Which platform?').getByText('Not sent')).toBeVisible({ timeout: 30_000 })
    await shot(page, info, 'far2-chat')
    there.state.away = false
    await message(page, 'Which platform?').getByRole('button', { name: 'Retry' }).click()
    await expect(message(page, 'Which platform?').getByRole('img', { name: 'Sent' })).toBeVisible()
    expect(there.state.messages.map((m) => (JSON.parse(Buffer.from(m.payload, 'base64').toString()) as { text: string }).text))
      .toEqual(['Are you coming on Thursday?', 'Yes, by train', 'See you at the station', 'Which platform?'])
    const said = there.got.filter((g) => g.path === '/ocm/notifications').map((g) => (JSON.parse(g.body) as { notificationType: string }).notificationType)
    expect(said.sort()).toEqual(['SHARE_ACCEPTED', 'SHARE_DECLINED'])
    expect(bad).toEqual([])
  } finally {
    there.close()
  }
})

test('a chat started by address', async ({ page, baseURL }, info) => {
  const cy = unique(info, 'tsc')
  await makeUser(baseURL!, cy, { displayName: 'Cy Okafor' })
  const there = await talkServer(baseURL!)
  try {
    const bad = watchPolicy(page)
    await signIn(page, cy, password)
    await signedIn(page)
    await page.goto('/talk')
    await page.getByRole('button', { name: 'New', exact: true }).first().click()
    await page.getByRole('menuitem', { name: 'New chat' }).click()
    const dialog = page.getByRole('dialog', { name: 'New chat' })
    await dialog.getByLabel('Find people').fill(there.ana)
    await expect(dialog.getByRole('option')).toContainText('Other server')
    await shot(page, info, 'far3-find')
    await dialog.getByRole('option').getByRole('button').click()
    await dialog.getByRole('button', { name: 'Start' }).click()

    // Asked for: written in at once, delivered once she accepts.
    await expect(room(page).locator('.talk-room-sub')).toHaveText(`Not accepted yet · ${there.ana}`)
    await write(page, info, 'Hello Ana, this is Cy')
    await expect(message(page, 'Hello Ana').getByRole('img', { name: 'Sent' })).toBeVisible()
    await shot(page, info, 'far4-asked')
    expect(there.got.filter((g) => g.path === '/ocm/talk/update')).toEqual([])
    const offer = JSON.parse(there.got.find((g) => g.path === '/ocm/shares')!.body) as { providerId: string; ownerDisplayName: string }
    expect(offer.ownerDisplayName).toBe('Cy Okafor')
    const number = Number(offer.providerId)
    await there.answer(number, 'SHARE_ACCEPTED')
    await expect(room(page).getByRole('heading', { name: 'Ana Sousa', level: 1 })).toBeVisible()
    await expect(room(page).locator('.talk-room-sub')).toHaveText(there.ana)
    await there.written(number, 'Hello Cy')
    await expect(message(page, 'Hello Cy')).toBeVisible()
    await expect.poll(() => there.got.some((g) => g.path === '/ocm/talk/update' && g.body.includes(Buffer.from('{"v":1,"text":"Hello Ana').toString('base64').slice(0, 24)))).toBe(true)

    // Somebody who declines takes nothing.
    const other = await talkServer(baseURL!)
    try {
      await page.goto('/talk')
      await page.getByRole('button', { name: 'New', exact: true }).first().click()
      await page.getByRole('menuitem', { name: 'New chat' }).click()
      await dialog.getByLabel('Find people').fill(other.ana)
      await dialog.getByRole('option').getByRole('button').click()
      await dialog.getByRole('button', { name: 'Start' }).click()
      await expect(room(page).locator('.talk-room-sub')).toHaveText(`Not accepted yet · ${other.ana}`)
      await other.answer(Number((JSON.parse(other.got.find((g) => g.path === '/ocm/shares')!.body) as { providerId: string }).providerId), 'SHARE_DECLINED')
      await expect(room(page).locator('.talk-room-sub')).toHaveText(`Does not take messages · ${other.ana}`)
      await expect(room(page).getByRole('textbox', { name: 'Message' })).toHaveCount(0)
      await shot(page, info, 'far5-declined')
    } finally {
      other.close()
    }
    expect(bad).toEqual([])
  } finally {
    there.close()
  }
})
