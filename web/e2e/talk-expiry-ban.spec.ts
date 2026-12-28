// Messages that expire, in an Encrypted and a Standard direct chat, and
// removing and banning a member of a conversation, with two people on
// desktop and phone. The database's clock is moved on for the messages;
// the server's own job takes them away. Screenshots te1-te6.
import { execFileSync } from 'node:child_process'
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, shot, unique } from './helpers'
import { hold, openTalk, person, say } from './talkpair'

const message = (page: Page, text: string) => page.locator('.talk-messages .talk-msg').filter({ hasText: text })
const notice = (page: Page, text: string) => page.locator('.talk-notice').filter({ hasText: text })
const details = (page: Page) => page.getByRole('complementary', { name: 'Chat details' })

// act presses one of a message's actions.
async function act(page: Page, info: TestInfo, text: string, name: string) {
  const msg = message(page, text)
  await expect(msg).not.toHaveClass(/pending/)
  if (isPhone(info)) await hold(page, msg.locator('.talk-bubble'))
  else await msg.locator('.talk-bubble').hover()
  await msg.getByRole('toolbar', { name: 'Message actions' }).getByRole('button', { name, exact: true }).click()
}

// timeUp makes the room's messages that expire due now.
function timeUp(room: string) {
  const url = new URL(process.env.TEST_DATABASE_URL!)
  const pg = execFileSync('docker', ['ps', '--filter', `publish=${url.port}`, '--format', '{{.Names}}'], { encoding: 'utf8' }).trim().split('\n')[0]
  execFileSync('docker', ['exec', pg, 'psql', '-U', url.username, '-d', url.pathname.slice(1), '-v', 'ON_ERROR_STOP=1', '-c',
    `UPDATE talk_messages SET expires_at = now() WHERE room_id = ${Number(room)} AND expires_at IS NOT NULL`])
}

for (const kind of ['Encrypted', 'Standard'] as const) {
  test(`talk: messages expire for both people (${kind})`, async ({ browser, baseURL }, info) => {
    test.setTimeout(240_000)
    const a = unique(info, `exp${kind[0].toLowerCase()}a`)
    const b = unique(info, `exp${kind[0].toLowerCase()}b`)
    const [adaName, benName] = [`Ada ${a}`, `Ben ${b}`]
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

    // Set before anything was written: the line about it is the first.
    await ada.page.getByRole('button', { name: 'Chat details' }).click()
    const pick = details(ada.page).getByRole('combobox', { name: 'Messages expire' })
    await expect(pick).toHaveValue('0')
    await pick.selectOption({ label: '1 day' })
    await expect(pick).toHaveValue('86400')
    await expect(pick).toBeEnabled()
    await shot(ada.page, info, `te1-setting-${kind}`)
    await ada.page.keyboard.press('Escape')
    await expect(notice(ada.page, 'You set messages to expire after 1 day')).toBeVisible()
    await say(ada.page, info, 'Gone tomorrow')
    await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
    await expect(notice(ben.page, `${adaName} set messages to expire after 1 day`)).toBeVisible()
    await expect(message(ben.page, 'Gone tomorrow')).toBeVisible()
    // Ben, the other person, turns it off.
    await ben.page.getByRole('button', { name: 'Chat details' }).click()
    await details(ben.page).getByRole('combobox', { name: 'Messages expire' }).selectOption({ label: 'Never' })
    await ben.page.keyboard.press('Escape')
    await expect(notice(ada.page, `${benName} set messages to never expire`)).toBeVisible()
    await say(ben.page, info, 'Stays for good')
    await expect(message(ada.page, 'Stays for good')).toBeVisible()
    // Two replies of Ben's that stay: they quote a message that will
    // expire and one Ada takes back.
    await say(ada.page, info, 'Taken back')
    await act(ben.page, info, 'Gone tomorrow', 'Reply')
    await say(ben.page, info, 'First answer')
    await act(ben.page, info, 'Taken back', 'Reply')
    await say(ben.page, info, 'Second answer')
    const quotes = (p: Page) => p.locator('.talk-messages .talk-quote')
    await expect(quotes(ada.page)).toContainText(['Gone tomorrow', 'Taken back'])
    await shot(ada.page, info, `te2-lines-${kind}`)
    const mine = ada.page.locator('.talk-msg.mine').filter({ hasText: 'Taken back' })
    if (isPhone(info)) await hold(ada.page, mine.locator('.talk-bubble'))
    else await mine.locator('.talk-bubble').hover()
    await mine.getByRole('toolbar', { name: 'Message actions' }).getByRole('button', { name: 'Delete' }).click()
    await ada.page.getByRole('button', { name: 'Delete for everyone' }).click()
    for (const p of [ada.page, ben.page]) await expect(quotes(p)).toHaveText([/Gone tomorrow/])

    // A tab the live stream does not reach.
    const deaf = await ada.ctx.newPage()
    await deaf.route('**/api/v1/events*', (r) => r.abort())
    await deaf.goto(ada.page.url())
    await expect(message(deaf, 'Gone tomorrow')).toHaveCount(2)

    timeUp(ada.page.url().match(/\/r\/(\d+)/)![1])
    for (const p of [ada.page, ben.page]) {
      await expect(message(p, 'Gone tomorrow')).toHaveCount(0, { timeout: 90_000 })
      await expect(message(p, 'Stays for good')).toBeVisible()
    }
    await expect(message(deaf, 'Gone tomorrow')).toHaveCount(2)
    await deaf.evaluate(() => dispatchEvent(new Event('online')))
    await expect(message(deaf, 'Gone tomorrow')).toHaveCount(0)
    await shot(ben.page, info, `te3-gone-${kind}`)
    await ada.page.reload()
    await expect(message(ada.page, 'Stays for good')).toBeVisible()
    // A page opened since, which never held them, shows no quote either.
    await expect(message(ada.page, 'First answer')).toBeVisible()
    await expect(message(ada.page, 'Second answer')).toBeVisible()
    await expect(quotes(ada.page)).toHaveCount(0)
    await expect(message(ada.page, 'Gone tomorrow')).toHaveCount(0)
    for (const p of [ada, ben]) await p.ctx.close()
  })
}

test('talk: a member is removed and banned, and unbanned', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const a = unique(info, 'bana')
  const b = unique(info, 'banb')
  const benName = `Ben ${b}`
  const title = `Picnic ${a}`
  await makeUser(baseURL!, a, { displayName: `Ada ${a}` })
  await makeUser(baseURL!, b, { displayName: benName })
  const ada = await person(browser, info, a)
  const ben = await person(browser, info, b)
  await openTalk(ada.page)
  await ada.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.page.getByRole('menuitem', { name: 'New conversation' }).click()
  const conv = ada.page.getByRole('dialog', { name: 'New conversation' })
  await conv.getByLabel('Name').fill(title)
  await conv.getByRole('button', { name: 'Create' }).click()
  await expect(ada.page.getByRole('heading', { name: title, level: 1 })).toBeVisible()
  await ada.page.getByRole('button', { name: 'Chat details' }).click()
  await ada.page.getByRole('button', { name: 'Make a link' }).click()
  await expect(ada.page.getByRole('button', { name: 'Remove link' })).toBeVisible()
  const { rooms } = await (await ada.page.request.get('/api/v1/talk/rooms')).json() as { rooms: { name: string; link?: string }[] }
  const link = `/talk/join/${rooms.find((r) => r.name === title)!.link!}`

  await ben.page.goto(link)
  await ben.page.getByRole('button', { name: 'Join', exact: true }).click()
  await expect(ben.page.getByRole('heading', { name: title, level: 1 })).toBeVisible()
  // A member who is not the owner sees no way to remove anybody.
  await ben.page.getByRole('button', { name: 'Chat details' }).click()
  await expect(details(ben.page).getByRole('combobox', { name: 'Messages expire' })).toBeDisabled()
  await expect(details(ben.page).getByRole('button', { name: /^Remove / })).toHaveCount(0)
  await expect(details(ben.page).getByRole('button', { name: 'Banned' })).toHaveCount(0)
  await ben.page.keyboard.press('Escape')
  await say(ben.page, info, 'I bring the plates')

  await details(ada.page).getByRole('button', { name: `Remove ${benName}` }).click()
  const out = ada.page.getByRole('dialog', { name: `Remove ${benName}` })
  await out.getByRole('switch', { name: 'Ban from this conversation' }).click()
  await shot(ada.page, info, 'te4-remove')
  await out.getByRole('button', { name: 'Remove', exact: true }).click()
  await expect(out).toHaveCount(0)
  await expect(details(ada.page).getByRole('button', { name: `Remove ${benName}` })).toHaveCount(0)
  await ben.page.goto(link)
  await expect(ben.page.getByText('You were removed from this conversation')).toBeVisible()
  await expect(ben.page.getByRole('button', { name: 'Join', exact: true })).toHaveCount(0)
  await shot(ben.page, info, 'te5-banned')

  await details(ada.page).getByRole('button', { name: 'Banned' }).click()
  const banned = details(ada.page).getByRole('list', { name: 'Banned' })
  await expect(banned.getByRole('listitem')).toHaveText([new RegExp(benName)])
  await banned.scrollIntoViewIfNeeded()
  await shot(ada.page, info, 'te6-banned-list')
  if (isPhone(info)) expect(await banned.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await banned.getByRole('button', { name: `Unban ${benName}` }).click()
  await expect(details(ada.page).getByText('Nobody is banned')).toBeVisible()
  // What Ben wrote keeps his name, as he is gone.
  await ada.page.reload()
  const wrote = message(ada.page, 'I bring the plates')
  await expect(wrote).toContainText(benName)
  await expect(wrote).not.toContainText('?')
  await shot(ada.page, info, 'te7-name-kept')
  await ben.page.goto(link)
  await ben.page.getByRole('button', { name: 'Join', exact: true }).click()
  await expect(ben.page.getByRole('heading', { name: title, level: 1 })).toBeVisible()
  for (const p of [ada, ben]) await p.ctx.close()
})
