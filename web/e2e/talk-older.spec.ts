// A chat's pinned bar goes to a message older than the page that was
// loaded; the message box is as high as words that come all at once.
import { expect, test } from '@playwright/test'
import { api, isPhone, makeUser, password, unique } from './helpers'
import { openTalk, pair, person, say, tap } from './talkpair'

test('talk: the pinned bar goes to a message that is not loaded yet', async ({ browser, baseURL }, info) => {
  test.skip(isPhone(info), 'the same road on every width')
  test.setTimeout(180_000)
  const { ada, ben } = await pair(browser, baseURL!, info, 'far')
  await say(ada.page, info, 'The first of them')
  const first = (p: typeof ada.page) => p.locator('.talk-messages .talk-msg').filter({ hasText: 'The first of them' })
  const last = (p: typeof ada.page) => p.locator('.talk-messages .talk-msg').filter({ hasText: 'Line 60' })
  await expect(first(ada.page)).not.toHaveClass(/pending/)
  await first(ada.page).locator('.talk-bubble').hover()
  await first(ada.page).getByRole('toolbar', { name: 'Message actions' }).getByRole('button', { name: 'Pin' }).click()
  await expect(ada.page.locator('.talk-pinned-bar')).toBeVisible()
  const field = ada.page.getByRole('textbox', { name: 'Message', exact: true })
  for (let i = 1; i <= 60; i++) {
    await field.fill(`Line ${i}`)
    await field.press('Enter')
  }
  await expect(last(ben.page)).toBeVisible({ timeout: 30_000 })
  await ben.page.reload()
  await expect(last(ben.page)).toBeVisible()
  await expect(first(ben.page)).toHaveCount(0)
  await ben.page.locator('.talk-pinned-bar').click()
  await expect(first(ben.page)).toBeInViewport()
})

test('talk: words pasted on a phone are seen whole', async ({ browser, baseURL }, info) => {
  test.skip(!isPhone(info), 'a computer has the room')
  const { ada } = await pair(browser, baseURL!, info, 'box')
  const field = ada.page.getByRole('textbox', { name: 'Message', exact: true })
  const hidden = () => field.evaluate((el) => el.scrollHeight - el.clientHeight)
  for (const width of [390, 320]) {
    await ada.page.setViewportSize({ width, height: 700 })
    await field.fill('')
    await field.fill('writing when it goes, and a word more')
    expect(await hidden()).toBeLessThanOrEqual(1)
  }
  expect((await field.boundingBox())!.width).toBeGreaterThan(120)
})

test("talk: on a narrow phone the actions of another's message in a group are all on the screen", async ({ browser, baseURL }, info) => {
  test.skip(!isPhone(info), 'a computer has the room')
  const a = unique(info, 'acta')
  const b = unique(info, 'actb')
  await makeUser(baseURL!, a)
  const { id } = await makeUser(baseURL!, b)
  const as = await api(baseURL!, a, password)
  const name = `Harbour ${a}`
  await as.call('POST', '/talk/rooms', { kind: 'group', name, description: '', members: [id], standard: true })
  await as.dispose()
  const ada = await person(browser, info, a)
  const ben = await person(browser, info, b)
  for (const p of [ada.page, ben.page]) {
    await openTalk(p)
    await p.getByRole('listitem').filter({ hasText: name }).click()
  }
  await say(ada.page, info, 'One')
  await say(ada.page, info, 'Two')
  const msg = ben.page.locator('.talk-messages .talk-msg').filter({ hasText: 'Two' })
  await expect(msg).toBeVisible()
  for (const width of [390, 360, 320]) {
    await ben.page.setViewportSize({ width, height: 700 })
    const bar = msg.getByRole('toolbar', { name: 'Message actions' })
    if (!(await bar.isVisible())) await tap(ben.page, msg.locator('.talk-bubble'))
    for (const label of ['React', 'Forward', 'Delete']) {
      await expect(bar.getByRole('button', { name: label, exact: true })).toBeInViewport({ ratio: 1 })
    }
  }
  await msg.getByRole('button', { name: 'Delete', exact: true }).click()
  await expect(ben.page.getByRole('dialog').or(ben.page.getByRole('alertdialog'))).toBeVisible()
})
