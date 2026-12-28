// Chats with people of other servers (internal/talk far.go, servers.go), on
// the web: who asks to chat stands over the chats with Accept and Decline,
// reached from its notification; accepted, the chat opens with what was
// written and goes on as any Standard chat, the other person's address
// under their name. While its server is away a message is Not sent, and
// Retry sends it once. A chat is started from here by an address, says so
// until it is accepted, and takes nothing more once declined. Files go both
// ways; a group is made with somebody elsewhere, and one of the other
// server is shown with nothing of it to change. The other
// server is a small stand-in that signs (other-server.ts); two whole
// servers are TestTalkBetweenServers and TestTalkFarAnswers
// (internal/httpapi). Runs at desktop and phone width and on the iPhone.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signedIn, signIn, unique, uploadFile, watchPolicy } from './helpers'
import { talkServer } from './other-server'
import { makePng } from './png'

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
  await uploadFile(baseURL!, ben, '/Packing list.txt', Buffer.from('boots, a map'))
  // What Ana shares: a file of somebody else here, by its link.
  const owner = unique(info, 'tso')
  await makeUser(baseURL!, owner)
  await uploadFile(baseURL!, owner, '/Tides.txt', Buffer.from('high at six'))
  const o = await api(baseURL!, owner, password)
  const link = (await o.call('POST', '/shares', { path: '/Tides.txt', type: 'link', permissions: 1 })).token as string
  await o.dispose()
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
    for (const name of ['Call', 'Video call']) await expect(room(page).getByRole('button', { name, exact: true })).toHaveCount(0)
    await room(page).getByRole('button', { name: 'Add', exact: true }).click()
    await expect(page.getByRole('menuitem', { name: 'Create a thread' })).toBeVisible()
    await expect(page.getByRole('menuitem', { name: 'Smart picker' })).toHaveCount(0)

    // A picture sent, which her server keeps; one of hers, fetched from it.
    const chooser = page.waitForEvent('filechooser')
    await page.getByRole('menuitem', { name: 'Upload from device' }).click()
    await (await chooser).setFiles([{ name: 'station.png', mimeType: 'image/png', buffer: makePng(320, 200) }])
    const drawn = (n: number) => expect.poll(() => room(page).locator('.talk-msg img').evaluateAll((all) =>
      (all as HTMLImageElement[]).filter((i) => i.naturalWidth === 320).length), { timeout: 30_000 }).toBe(n)
    await drawn(1)
    await expect.poll(() => there.state.messages.length).toBe(4)
    const sent = JSON.parse(Buffer.from(there.state.messages[3].payload, 'base64').toString()) as Record<string, { id: number }>
    const kind = Object.keys(sent).find((k) => sent[k]?.id === 1)!
    const again = there.state.files.push(there.state.files[0])
    await there.say({ ...sent, [kind]: { ...sent[kind], id: again } })
    await drawn(2)
    expect(there.got.some((g) => g.path === '/ocm/talk/file' && g.body.includes(`"file":${again}`))).toBe(true)

    // A file of Files: shared with her, and one she shares opens here.
    await room(page).getByRole('button', { name: 'Add', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Share from Files' }).click()
    const pick = page.getByRole('dialog', { name: 'Share from Files' })
    await pick.getByRole('option', { name: /Packing list/ }).click()
    await pick.getByRole('button', { name: 'Share' }).click()
    await expect.poll(() => there.state.messages.length).toBe(6)
    const card = (JSON.parse(Buffer.from(there.state.messages[5].payload, 'base64').toString()) as { card: { title: string; shares: Record<string, string>; home: { by: string } } }).card
    const offer = there.got.filter((g) => g.path === '/ocm/shares').map((g) => JSON.parse(g.body) as { name: string; providerId: string }).at(-1)!
    expect(offer.name).toBe('Packing list.txt')
    expect(card).toMatchObject({ title: 'Packing list.txt', shares: { [there.ana]: offer.providerId }, home: { by: `${ben}@${baseURL}` } })
    const number = unique(info, 'tides')
    await there.share(ben, number, 'Tides.txt', link)
    await there.say({ card: { kind: 'file', title: 'Tides.txt', mime: 'text/plain', url: '/files/shared', shares: { [`${ben}@${baseURL}`]: number }, home: { by: there.ana, file: 9 } } })
    await room(page).locator('.talk-card').filter({ hasText: 'Tides.txt' }).click()
    const tides = page.getByRole('dialog', { name: 'Tides.txt' })
    await expect(tides.getByText('high at six')).toBeVisible()
    await tides.getByRole('button', { name: 'Close' }).click()

    // A group of her server: seen whole, changed there, and left from here.
    await there.group(ben, 'Summer fair', 'Every Thursday')
    await page.goto('/talk')
    await page.getByRole('list', { name: 'Chats' }).getByText('Summer fair').click()
    await expect(message(page, 'Welcome')).toBeVisible()
    await room(page).getByRole('button', { name: 'Chat details' }).click()
    const details = page.getByRole('complementary').filter({ hasText: 'Bo Lindqvist' })
    await expect(details.getByText(`bo@${there.address}`)).toBeVisible()
    await expect(details.getByText('Every Thursday')).toBeVisible()
    await expect(message(page, 'Yes, by train')).toHaveCount(0)
    for (const name of ['Add people', 'Add picture']) await expect(details.getByRole('button', { name })).toHaveCount(0)
    await expect(details.getByRole('button', { name: /^Leave/ })).toBeVisible()
    await shot(page, info, 'far6-group-elsewhere')
    await page.goto('/talk')
    await page.getByRole('list', { name: 'Chats' }).getByText('Ana Sousa').first().click()

    // Its server away: not sent, and sent once with Retry.
    there.state.away = true
    await write(page, info, 'Which platform?')
    there.closeCalls()
    await expect(message(page, 'Which platform?').getByText('Not sent')).toBeVisible({ timeout: 30_000 })
    await shot(page, info, 'far2-chat')
    there.state.away = false
    await message(page, 'Which platform?').getByRole('button', { name: 'Retry' }).click()
    await expect(message(page, 'Which platform?').getByRole('img', { name: 'Sent' })).toBeVisible()
    expect(there.state.messages.map((m) => (JSON.parse(Buffer.from(m.payload, 'base64').toString()) as { text?: string }).text).filter(Boolean))
      .toEqual(['Are you coming on Thursday?', 'Yes, by train', 'See you at the station', 'Which platform?'])
    const said = there.got.filter((g) => g.path === '/ocm/notifications').map((g) => (JSON.parse(g.body) as { notificationType: string }).notificationType)
    expect(said.sort()).toEqual(['SHARE_ACCEPTED', 'SHARE_ACCEPTED', 'SHARE_DECLINED'])
    expect(bad).toEqual([])
  } finally {
    there.close()
  }
})

test('a chat started by address', async ({ page, baseURL }, info) => {
  const cy = unique(info, 'tsc')
  const dee = unique(info, 'tsd')
  await makeUser(baseURL!, cy, { displayName: 'Cy Okafor' })
  await makeUser(baseURL!, dee, { displayName: 'Dee Marsh' })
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

    // A group with her and somebody here.
    await page.goto('/talk')
    await page.getByRole('button', { name: 'New', exact: true }).first().click()
    await page.getByRole('menuitem', { name: 'New chat' }).click()
    for (const who of [dee, there.ana]) {
      await dialog.getByLabel('Find people').fill(who)
      await dialog.getByRole('option').getByRole('button').first().click()
    }
    await dialog.getByLabel('Group name').fill('Garden club')
    await expect(dialog.getByRole('tab', { name: 'Standard' })).toHaveAttribute('aria-selected', 'true')
    await shot(page, info, 'far7-new-group')
    await dialog.getByRole('button', { name: 'Start' }).click()
    await expect(room(page).getByRole('heading', { name: 'Garden club', level: 1 })).toBeVisible()
    await write(page, info, 'Seeds are here')
    await expect(message(page, 'Seeds are here').getByRole('img', { name: 'Sent' })).toBeVisible()
    await expect.poll(() => there.got.some((g) => g.path === '/ocm/talk/update' && g.body.includes('"name":"Garden club"') && g.body.includes(dee))).toBe(true)
    await room(page).getByRole('button', { name: 'Chat details' }).click()
    await expect(page.getByRole('complementary').getByText(there.ana)).toBeVisible()
    await shot(page, info, 'far8-group')
    // Her server is an older Hearth, which would keep what expires.
    const expire = page.getByRole('complementary').getByRole('combobox', { name: 'Messages expire' })
    await expire.selectOption('86400')
    await expect(page.getByRole('complementary').getByText('The other server cannot take away messages that expire yet')).toBeVisible()
    await expect(expire).toHaveValue('0')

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
