// Talk's chats an admin makes and hands over, and a chat hidden from
// one's list (internal/talk admin.go, rooms.go Hide), on desktop, phone
// and iPhone (WebKit):
// - Administration, Talk, Chats: New chat for an owner with a member (the
//   admin not in it), found by name with its owner; its owner changed to
//   the member; both people's lists show the chat and their roles.
// - Chat details, Hide chat: a direct chat leaves Ben's list (not Ada's)
//   and comes back with Ada's next message; Note to self hides too.
// Screenshots ta1-ta3, th1-th2.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'
import { openTalk, pair, say } from './talkpair'

// pick finds a person in a people field of the dialog and chooses them.
async function pick(page: Page, field: string, login: string, name: string) {
  const dlg = page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel(field, { exact: true }).fill(login)
  await dlg.getByRole('list', { name: `${field}: people found` }).getByRole('button', { name: new RegExp(name) }).click()
}

// roleIn is the person's role in the room, from their own list.
async function roleIn(baseURL: string, login: string, room: number) {
  const a = await api(baseURL, login, password)
  const l = (await a.call('GET', '/talk/rooms')) as { rooms: { id: number; role: string }[] }
  await a.dispose()
  return l.rooms.find((r) => r.id === room)?.role ?? 'not listed'
}

test('talk admin: a chat made for someone, then its owner changed', async ({ page, baseURL }, info) => {
  test.setTimeout(150_000)
  const o = unique(info, 'tao')
  const m = unique(info, 'tam')
  await makeUser(baseURL!, o, { displayName: `Olu ${o}` })
  await makeUser(baseURL!, m, { displayName: `Mia ${m}` })
  const chat = `Server alerts ${o}`
  watchPolicy(page)
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/talk')
  const chats = page.getByRole('region', { name: 'Chats' })
  await chats.getByRole('button', { name: 'New chat' }).click()
  const dlg = page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Name', { exact: true }).fill(chat)
  await pick(page, 'Owner', o, `Olu ${o}`)
  await pick(page, 'Members', m, `Mia ${m}`)
  await expect(dlg.getByText(`Olu ${o}`)).toBeVisible()
  await expect(dlg.getByText(`Mia ${m}`)).toBeVisible()
  await shot(page, info, 'ta1-new-chat')
  await dlg.getByRole('button', { name: 'Make' }).click()
  await expect(dlg).toHaveCount(0)

  await chats.getByLabel('Find chats').fill(o)
  const row = chats.getByRole('group', { name: chat })
  await expect(row).toContainText(`Olu ${o} · 2 members · Standard`)
  await shot(page, info, 'ta2-chats')

  // The owner and the member have it; the admin is not in it.
  const admin = await api(baseURL!, 'admin', adminPassword())
  const found = (await admin.call('GET', `/admin/talk/rooms?q=${encodeURIComponent(o)}`)) as { rooms: { id: number }[] }
  const room = found.rooms[0].id
  expect((await admin.call('GET', '/talk/rooms') as { rooms: { id: number }[] }).rooms.some((r) => r.id === room)).toBe(false)
  await admin.dispose()
  expect(await roleIn(baseURL!, o, room)).toBe('owner')
  expect(await roleIn(baseURL!, m, room)).toBe('member')

  // Given to Mia: Olu stays, as a member.
  await row.getByRole('button', { name: 'Change owner' }).click()
  const own = page.getByRole('dialog', { name: `Owner of ${chat}` })
  await own.getByRole('radio', { name: `Mia ${m}` }).check()
  await shot(page, info, 'ta3-change-owner')
  await own.getByRole('button', { name: 'Save' }).click()
  await expect(own).toHaveCount(0)
  await expect(row).toContainText(`Mia ${m} · 2 members`)
  expect(await roleIn(baseURL!, m, room)).toBe('owner')
  expect(await roleIn(baseURL!, o, room)).toBe('member')
})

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
