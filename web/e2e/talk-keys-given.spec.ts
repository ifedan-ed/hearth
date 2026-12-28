// Someone put in an Encrypted group before they ever opened Talk has no
// keys for it. Once they open Talk, a member's open Talk hands them over
// (generation.ts, answerRequests), and they read what was written before.
import { expect, test } from '@playwright/test'
import { openTalk, person, say } from './talkpair'
import { api, makeUser, password, unique } from './helpers'

test('a member who first opens Talk later is given the keys and reads what was written', async ({ browser, baseURL }, info) => {
  const a = unique(info, 'ka')
  const b = unique(info, 'kb')
  await makeUser(baseURL!, a, { displayName: `Ada ${a}` })
  const ub = await makeUser(baseURL!, b, { displayName: `Ben ${b}` })
  const row = (page: typeof ada.page) => page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: 'Late comers' }).getByRole('link')

  const ada = await person(browser, info, a)
  await openTalk(ada.page)
  const by = await api(baseURL!, a, password)
  await by.call('POST', '/talk/rooms', { kind: 'group', name: 'Late comers', description: '', members: [ub.id], standard: false })
  await by.dispose()
  await row(ada.page).click()
  await say(ada.page, info, 'Written before Ben came')
  await expect(ada.page.locator('.talk-msg').filter({ hasText: 'Written before Ben came' })).not.toHaveClass(/pending/)

  // Ada's Talk stays open and gives the keys by itself.
  const ben = await person(browser, info, b)
  const given = ada.page.waitForResponse((r) => r.request().method() === 'POST' && r.url().endsWith(`/keys/${ub.id}`))
  await openTalk(ben.page)
  expect((await given).ok()).toBe(true)
  await row(ben.page).click()
  await expect(ben.page.locator('.talk-messages')).toContainText('Written before Ben came')
  await ben.ctx.close()
  await ada.ctx.close()
})
