// Delete for me in Talk, in an Encrypted and a Standard direct chat, on
// desktop, phone and iPhone (WebKit): anyone's message goes for the person
// alone, at once and in their other tab, also in one that missed it; it
// stays gone after a reload, leaves the chat's line in the list, and the
// other person keeps it. The first message of a thread takes the thread
// with it. Screenshots tm1-tm4.
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, shot, unique } from './helpers'
import { hold, openTalk, person, say } from './talkpair'

const message = (page: Page, text: string) => page.locator('.talk-messages .talk-msg').filter({ hasText: text })

// removeForMe presses Delete in a message's actions, then Delete for me.
async function removeForMe(page: Page, info: TestInfo, msg: Locator, name = '') {
  await expect(msg).not.toHaveClass(/pending/)
  if (isPhone(info)) await hold(page, msg.locator('.talk-bubble'))
  else await msg.locator('.talk-bubble').hover()
  await msg.getByRole('toolbar', { name: 'Message actions' }).getByRole('button', { name: 'Delete' }).click()
  const asked = page.getByRole('dialog', { name: 'Delete message' })
  await expect(asked).toBeVisible()
  if (name) await shot(page, info, name)
  await asked.getByRole('button', { name: 'Delete for me' }).click()
  await expect(asked).toHaveCount(0)
}

for (const kind of ['Encrypted', 'Standard'] as const) {
  test(`talk: a message is deleted for oneself alone (${kind})`, async ({ browser, baseURL }, info) => {
    test.setTimeout(180_000)
    const a = unique(info, `dfm${kind[0].toLowerCase()}a`)
    const b = unique(info, `dfm${kind[0].toLowerCase()}b`)
    const adaName = `Ada ${a}`
    const benName = `Ben ${b}`
    await makeUser(baseURL!, a, { displayName: adaName })
    await makeUser(baseURL!, b, { displayName: benName })
    const ada = await person(browser, info, a)
    const ben = await person(browser, info, b)
    await openTalk(ben.page)
    await openTalk(ada.page)
    await ada.page.getByRole('button', { name: 'New', exact: true }).first().click()
    await ada.page.getByRole('menuitem', { name: 'New chat' }).click()
    const dlg = ada.page.getByRole('dialog', { name: 'New chat' })
    await dlg.getByLabel('Find people').fill(b)
    await dlg.getByRole('option').filter({ hasText: benName }).getByRole('button').click()
    await dlg.getByRole('tab', { name: kind }).click()
    await dlg.getByRole('button', { name: 'Start' }).click()
    await expect(ada.page.getByRole('heading', { name: benName, level: 1 })).toBeVisible()
    await say(ada.page, info, 'Kept by both')
    await expect(message(ada.page, 'Kept by both')).not.toHaveClass(/pending/)
    await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
    await say(ben.page, info, 'Meet at the gate')
    await expect(message(ada.page, 'Meet at the gate')).toBeVisible()
    await say(ada.page, info, 'My own words')
    await expect(message(ben.page, 'My own words')).toBeVisible()
    await say(ben.page, info, 'The last of all')
    await expect(message(ada.page, 'The last of all')).toBeVisible()
    const tab = await ada.ctx.newPage()
    await tab.goto(ada.page.url())
    await expect(message(tab, 'The last of all')).toBeVisible()

    // Ben's message and Ada's own, one after the other.
    await removeForMe(ada.page, info, message(ada.page, 'The last of all'), `tm1-anothers-${kind}`)
    await removeForMe(ada.page, info, message(ada.page, 'My own words'), `tm2-ones-own-${kind}`)
    for (const p of [ada.page, tab]) {
      await expect(message(p, 'The last of all')).toHaveCount(0)
      await expect(message(p, 'My own words')).toHaveCount(0)
      await expect(message(p, 'Meet at the gate')).toBeVisible()
    }
    await shot(ada.page, info, `tm3-gone-${kind}`)
    if (!isPhone(info)) {
      const row = ada.page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: benName })
      await expect(row).toContainText('Meet at the gate')
    }

    // A tab the live stream does not reach catches up when the network is
    // back: removed meanwhile on another device.
    const deaf = await ada.ctx.newPage()
    await deaf.route('**/api/v1/events*', (r) => r.abort())
    await deaf.goto(ada.page.url())
    await expect(message(deaf, 'Meet at the gate')).toBeVisible()
    const device = await person(browser, info, a)
    await device.page.goto(ada.page.url())
    await removeForMe(device.page, info, message(device.page, 'Meet at the gate'))
    for (const p of [device.page, ada.page, tab]) await expect(message(p, 'Meet at the gate')).toHaveCount(0)
    await expect(message(deaf, 'Meet at the gate')).toBeVisible()
    await deaf.evaluate(() => dispatchEvent(new Event('online')))
    await expect(message(deaf, 'Meet at the gate')).toHaveCount(0)

    // Gone after a reload too; Ben has them all.
    await ada.page.reload()
    await expect(message(ada.page, 'Kept by both')).toBeVisible()
    for (const text of ['Meet at the gate', 'My own words', 'The last of all']) {
      await expect(message(ada.page, text)).toHaveCount(0)
      await expect(message(ben.page, text)).toBeVisible()
    }
    await ben.page.reload()
    await expect(message(ben.page, 'The last of all')).toBeVisible()
    for (const p of [ada, ben, device]) await p.ctx.close()
  })
}

test('talk: a thread goes with its first message deleted for oneself', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const a = unique(info, 'dfmta')
  await makeUser(baseURL!, a, { displayName: `Ada ${a}` })
  const ada = await person(browser, info, a)
  await openTalk(ada.page)
  await ada.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.page.getByRole('menuitem', { name: 'Note to self' }).click()
  await say(ada.page, info, 'Plan the trip')
  const root = message(ada.page, 'Plan the trip')
  await expect(root).not.toHaveClass(/pending/)
  if (isPhone(info)) await hold(ada.page, root.locator('.talk-bubble'))
  else await root.locator('.talk-bubble').hover()
  await root.getByRole('button', { name: 'Reply in thread' }).click()
  const panel = ada.page.getByRole('complementary', { name: 'Thread' })
  const reply = (text: string) => panel.locator('.talk-msg').filter({ hasText: text })
  for (const text of ['Saturday works', 'Bring the maps']) {
    const box = panel.getByRole('textbox', { name: 'Message' })
    await box.fill(text)
    if (isPhone(info)) await panel.getByRole('button', { name: 'Send', exact: true }).click()
    else await box.press('Enter')
    await expect(reply(text)).not.toHaveClass(/pending/)
  }
  // A reply: the thread counts without it, in the panel and the chat.
  await removeForMe(ada.page, info, reply('Saturday works'))
  await expect(reply('Saturday works')).toHaveCount(0)
  await expect(panel.locator('.talk-thread-count')).toHaveText('1 reply')
  await expect(ada.page.locator('.talk-messages .talk-thread-chip')).toContainText('1 reply')
  // Its first message, from the panel.
  await removeForMe(ada.page, info, panel.locator('.talk-msg').filter({ hasText: 'Plan the trip' }))
  await expect(panel).toContainText('This message was deleted')
  await expect(panel.getByRole('textbox', { name: 'Message' })).toHaveCount(0)
  await shot(ada.page, info, 'tm4-thread-gone')
  await panel.getByRole('button', { name: 'Close sidebar' }).click()
  await expect(root).toHaveCount(0)
  await ada.ctx.close()
})
