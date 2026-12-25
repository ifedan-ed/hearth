// Deleting one's own message in Talk, in an Encrypted and a Standard
// direct chat, on desktop, phone, desktop Safari and iPhone (WebKit): the
// message's actions (hover, or a hold on a touch screen) have Delete, which
// asks once whom it goes for: everyone, for one's own message only, or
// oneself (talk-delete-for-me.spec.ts). For everyone it leaves the chat
// at once for the sender, live for the other person and for the sender's
// second tab, stays gone after a reload, and is no longer the chat's line
// in the list. A reply deleted in a thread leaves its root's count in
// the chat, live for the other person too, and the count goes with the
// last reply. Screenshots td1-td6.
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, shot, unique } from './helpers'
import { hold, openTalk, person, say } from './talkpair'

// start opens a direct chat of the kind chosen with the person named.
async function start(page: Page, login: string, name: string, kind: 'Encrypted' | 'Standard') {
  await page.getByRole('button', { name: 'New', exact: true }).first().click()
  await page.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Find people').fill(login)
  await dlg.getByRole('option').filter({ hasText: name }).getByRole('button').click()
  await dlg.getByRole('tab', { name: kind }).click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible()
}

const message = (page: Page, text: string) => page.locator('.talk-messages .talk-msg').filter({ hasText: text })

// actions shows a message's actions as a person would: a hold on a touch
// screen, the mouse over it on a desktop. msg: the message (the chat's
// with this text unless given, as a thread panel's).
async function actions(page: Page, info: TestInfo, text: string, msg: Locator = message(page, text)) {
  await expect(msg).not.toHaveClass(/pending/)
  if (isPhone(info)) await hold(page, msg.locator('.talk-bubble'))
  else await msg.locator('.talk-bubble').hover()
  const bar = msg.getByRole('toolbar', { name: 'Message actions' })
  await expect(bar).toBeVisible()
  return bar
}

for (const kind of ['Encrypted', 'Standard'] as const) {
  test(`talk: one's own message is deleted for everyone (${kind})`, async ({ browser, baseURL }, info) => {
    test.setTimeout(180_000)
    const a = unique(info, `del${kind[0].toLowerCase()}a`)
    const b = unique(info, `del${kind[0].toLowerCase()}b`)
    const adaName = `Ada ${a}`
    const benName = `Ben ${b}`
    await makeUser(baseURL!, a, { displayName: adaName })
    await makeUser(baseURL!, b, { displayName: benName })
    const ada = await person(browser, info, a)
    const ben = await person(browser, info, b)
    await openTalk(ben.page)
    await openTalk(ada.page)
    await start(ada.page, b, benName, kind)
    await say(ada.page, info, 'Kept for the record')
    await say(ada.page, info, `Sent by mistake ${kind}`)
    await expect(message(ada.page, 'Sent by mistake')).not.toHaveClass(/pending/)
    await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
    await expect(message(ben.page, 'Sent by mistake')).toBeVisible()
    await say(ben.page, info, 'Ben was here')
    await expect(message(ada.page, 'Ben was here')).toBeVisible()
    // Ada's second tab, with the chat open.
    const tab = await ada.ctx.newPage()
    await tab.goto(ada.page.url())
    await expect(message(tab, 'Sent by mistake')).toBeVisible()

    // Another's message can go for oneself only.
    const others = await actions(ada.page, info, 'Ben was here')
    await expect(others.getByRole('button', { name: 'Copy' })).toBeVisible()
    await others.getByRole('button', { name: 'Delete' }).click()
    const asked = ada.page.getByRole('dialog', { name: 'Delete message' })
    await expect(asked.getByRole('button', { name: 'Delete for me' })).toBeVisible()
    await expect(asked.getByRole('button', { name: 'Delete for everyone' })).toHaveCount(0)
    await asked.getByRole('button', { name: 'Close' }).click()
    await expect(asked).toBeHidden()
    // The press on Close left the pointer over the messages (also on the
    // phone projects, whose clicks are a mouse's): moved off.
    await ada.page.mouse.move(2, 2)

    // One's own has; asked once, Close keeps it.
    let bar = await actions(ada.page, info, 'Sent by mistake')
    await shot(ada.page, info, `td1-delete-in-actions-${kind}`)
    await bar.getByRole('button', { name: 'Delete' }).click()
    await expect(asked.getByRole('button', { name: 'Delete for everyone' })).toBeVisible()
    await expect(asked.getByRole('button', { name: 'Delete for me' })).toBeVisible()
    await shot(ada.page, info, `td2-asked-${kind}`)
    await asked.getByRole('button', { name: 'Close' }).click()
    await expect(asked).toBeHidden()
    await expect(message(ada.page, 'Sent by mistake')).toBeVisible()

    bar = await actions(ada.page, info, 'Sent by mistake')
    await bar.getByRole('button', { name: 'Delete' }).click()
    await asked.getByRole('button', { name: 'Delete for everyone' }).click()
    // Gone at once for Ada, live for Ben and Ada's other tab; the rest stays.
    for (const p of [ada.page, ben.page, tab]) {
      await expect(message(p, 'Sent by mistake')).toHaveCount(0)
      await expect(message(p, 'Kept for the record')).toBeVisible()
      await expect(message(p, 'Ben was here')).toBeVisible()
    }
    await shot(ada.page, info, `td3-gone-for-the-sender-${kind}`)
    await shot(ben.page, info, `td4-gone-for-the-other-${kind}`)

    // Ben deletes his own, and Ada sees it go.
    const his = await actions(ben.page, info, 'Ben was here')
    await his.getByRole('button', { name: 'Delete' }).click()
    await ben.page.getByRole('dialog', { name: 'Delete message' }).getByRole('button', { name: 'Delete for everyone' }).click()
    for (const p of [ada.page, ben.page]) await expect(message(p, 'Ben was here')).toHaveCount(0)

    // Still gone when the chat loads again from the server.
    await ben.page.reload()
    await expect(message(ben.page, 'Kept for the record')).toBeVisible()
    await expect(message(ben.page, 'Sent by mistake')).toHaveCount(0)
    await expect(message(ben.page, 'Ben was here')).toHaveCount(0)
    // The list's line is no longer the deleted words (the list is beside
    // the chat on a desktop).
    if (!isPhone(info)) {
      const row = ada.page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: benName })
      await expect(row).toContainText('Kept for the record')
      await expect(row).not.toContainText('Sent by mistake')
    }
    await tab.close()
    for (const p of [ada, ben]) await p.ctx.close()
  })
}

test('talk: a deleted reply leaves its root\'s count in the chat', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const a = unique(info, 'delta')
  const b = unique(info, 'deltb')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })
  const ada = await person(browser, info, a)
  const ben = await person(browser, info, b)
  await openTalk(ben.page)
  await openTalk(ada.page)
  await start(ada.page, b, benName, 'Encrypted')
  await say(ada.page, info, 'Plan the trip')
  await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()

  // Ben replies twice in a thread from Ada's message.
  const bar = await actions(ben.page, info, 'Plan the trip')
  await bar.getByRole('button', { name: 'Reply in thread' }).click()
  const panel = ben.page.getByRole('complementary', { name: 'Thread' })
  const reply = (text: string) => panel.locator('.talk-msg').filter({ hasText: text })
  for (const text of ['Saturday works', 'Bring the maps']) {
    const box = panel.getByRole('textbox', { name: 'Message' })
    await box.fill(text)
    if (isPhone(info)) await panel.getByRole('button', { name: 'Send', exact: true }).click()
    else await box.press('Enter')
    await expect(reply(text)).not.toHaveClass(/pending/)
  }
  const chip = ada.page.locator('.talk-thread-chip')
  await expect(chip).toContainText('2 replies')

  // One reply deleted in the panel: Ada's count drops live.
  await (await actions(ben.page, info, 'Saturday works', reply('Saturday works'))).getByRole('button', { name: 'Delete' }).click()
  await ben.page.getByRole('dialog', { name: 'Delete message' }).getByRole('button', { name: 'Delete for everyone' }).click()
  await expect(reply('Saturday works')).toHaveCount(0)
  await expect(panel.locator('.talk-thread-count')).toHaveText('1 reply')
  await expect(chip).toContainText('1 reply')
  // Never more unread than replies left.
  await expect(chip.locator('.talk-unread')).toHaveText('1')
  await shot(ada.page, info, 'td5-reply-count-after-delete')
  // Ben's own chat, behind the panel, counts the same.
  await panel.getByRole('button', { name: 'Close sidebar' }).click()
  await expect(ben.page.locator('.talk-thread-chip')).toContainText('1 reply')
  // Loaded again from the server: still one.
  await ada.page.reload()
  await expect(chip).toContainText('1 reply')
  await expect(chip.locator('.talk-unread')).toHaveText('1')

  // The last reply deleted: no count left on either side.
  await ben.page.locator('.talk-thread-chip').click()
  await (await actions(ben.page, info, 'Bring the maps', reply('Bring the maps'))).getByRole('button', { name: 'Delete' }).click()
  await ben.page.getByRole('dialog', { name: 'Delete message' }).getByRole('button', { name: 'Delete for everyone' }).click()
  await expect(reply('Bring the maps')).toHaveCount(0)
  await expect(chip).toHaveCount(0)
  await shot(ada.page, info, 'td6-no-replies-left')
  await panel.getByRole('button', { name: 'Close sidebar' }).click()
  await expect(ben.page.locator('.talk-thread-chip')).toHaveCount(0)
  for (const p of [ada, ben]) await p.ctx.close()
})
