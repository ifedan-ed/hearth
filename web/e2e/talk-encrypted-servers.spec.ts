// Encrypted chats with somebody of another server (internal/talk
// farkeys.go, web/src/screens/talk/farcrypt.ts): asked for from there and
// from here; what is written opens on both sides and is nowhere in the
// clear between the servers; files go as sealed copies and cards are not
// offered; nothing is written before the other accepted; a reload opens
// everything again; a message whose answer was lost is stored once; and a
// chat that has another's number is not written in. The other server is a
// stand-in whose person's device is Hearth's own core (encrypted-server.ts);
// two whole servers are TestEncryptedBetweenServers (internal/httpapi).
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { encryptedServer } from './encrypted-server'
import { api, isPhone, makeUser, password, shot, signedIn, signIn, unique, uploadFile, watchPolicy } from './helpers'
import { makePng } from './png'

const room = (page: Page) => page.locator('.talk-room')
const message = (page: Page, text: string) => room(page).locator('.talk-msg').filter({ hasText: text })
const sent = (page: Page, text: string) => expect(message(page, text).getByRole('img', { name: 'Sent' })).toBeVisible()

async function write(page: Page, info: TestInfo, text: string) {
  const box = room(page).getByRole('textbox', { name: 'Message' })
  await box.fill(text)
  if (isPhone(info)) await room(page).getByRole('button', { name: 'Send', exact: true }).click()
  else await box.press('Enter')
}

test('an Encrypted chat asked for from another server', async ({ page, baseURL }, info) => {
  const ben = unique(info, 'teb')
  await makeUser(baseURL!, ben, { displayName: 'Ben Okafor' })
  await uploadFile(baseURL!, ben, '/Packing list.txt', Buffer.from('boots, a map'))
  const there = await encryptedServer(baseURL!)
  try {
    const bad = watchPolicy(page)
    await signIn(page, ben, password)
    await signedIn(page)
    await there.ask(ben)
    await page.goto('/talk')
    const asking = page.getByRole('list', { name: 'Wants to chat' }).getByRole('listitem')
    await expect(asking).toContainText('wants an Encrypted chat')
    await shot(page, info, 'enc1-asking')
    await asking.getByRole('button', { name: 'Accept' }).click()
    await expect(room(page).getByRole('heading', { name: 'Ana Sousa', level: 1 })).toBeVisible()
    await expect(room(page).getByRole('img', { name: 'Standard' })).toHaveCount(0)

    // Both ways, and only sealed between the servers.
    await there.say('Are you coming on Thursday?')
    await expect(message(page, 'Are you coming on Thursday?')).toBeVisible()
    await write(page, info, 'Yes, by train')
    await sent(page, 'Yes, by train')
    await expect.poll(() => there.read().map((p) => p.text)).toEqual(['Are you coming on Thursday?', 'Yes, by train'])
    for (const g of there.got) for (const words of ['by train', Buffer.from('by train').toString('base64').slice(0, 9)]) expect(g.body).not.toContain(words)

    // A file of Files goes as a copy sealed into the chat; cards are not offered.
    await room(page).getByRole('button', { name: 'Add', exact: true }).click()
    await expect(page.getByRole('menuitem', { name: 'Create a thread' })).toBeVisible()
    for (const name of [/^New /, 'Smart picker']) await expect(page.getByRole('menuitem', { name })).toHaveCount(0)
    await shot(page, info, 'enc2-plus')
    await page.getByRole('menuitem', { name: 'Share from Files' }).click()
    const pick = page.getByRole('dialog', { name: 'Share from Files' })
    await pick.getByRole('option', { name: /Packing list/ }).click()
    await pick.getByRole('button', { name: 'Share' }).click()
    await expect.poll(() => there.read().length).toBe(3)
    const copy = there.read()[2] as { file?: { id: number; name: string }; card?: unknown }
    expect(copy.card).toBeUndefined()
    expect(copy.file).toMatchObject({ id: 1, name: 'Packing list.txt' })
    expect(there.got.filter((g) => g.path === '/ocm/shares')).toEqual([])
    const chooser = page.waitForEvent('filechooser')
    await room(page).getByRole('button', { name: 'Add', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Upload from device' }).click()
    await (await chooser).setFiles([{ name: 'station.png', mimeType: 'image/png', buffer: makePng(320, 200) }])
    const drawn = () => expect.poll(() => room(page).locator('.talk-msg img').evaluateAll((all) => (all as HTMLImageElement[]).filter((i) => i.naturalWidth === 320).length), { timeout: 30_000 }).toBe(1)
    await drawn()
    await shot(page, info, 'enc3-chat')

    // The answer of her server lost: not sent, and with Retry stored once.
    const says = () => there.got.filter((g) => g.path === '/ocm/talk/say' && g.body.includes('"message"'))
    const before = says().length
    there.state.away = true
    await write(page, info, 'Which platform?')
    await expect.poll(() => says().length).toBeGreaterThan(before)
    there.closeCalls()
    await expect(message(page, 'Which platform?').getByText('Not sent')).toBeVisible({ timeout: 30_000 })
    const kept = JSON.parse(says().at(-1)!.body) as { message: { client: string } }
    there.state.away = false
    await message(page, 'Which platform?').getByRole('button', { name: 'Retry' }).click()
    await sent(page, 'Which platform?')
    expect(there.state.messages.at(-1)!.client).toBe(kept.message.client)

    // Opened again from what the browser keeps.
    await page.reload()
    for (const text of ['Are you coming on Thursday?', 'Yes, by train', 'Which platform?']) await expect(message(page, text)).toBeVisible()
    await drawn()
    await write(page, info, 'Still here')
    await sent(page, 'Still here')
    expect(there.read().at(-1)!.text).toBe('Still here')

    // Another chat with this one's number: nothing is written in either.
    const me = await api(baseURL!, ben, password)
    const twin = (await me.call('POST', '/talk/rooms', { kind: 'group', name: 'Harbour', members: [], standard: false })).id as number
    await me.dispose()
    await page.route(/\/api\/v1\/talk\/rooms\?/, async (route) => {
      const res = await route.fetch()
      const list = await res.json() as { rooms: Array<{ id: number; sealing?: object }> }
      const one = list.rooms.find((r) => r.sealing)
      for (const r of list.rooms) if (r.id === twin) r.sealing = one?.sealing
      await route.fulfill({ response: res, json: list })
    })
    await page.reload()
    await expect(message(page, 'Still here')).toBeVisible()
    await write(page, info, 'Not here')
    await expect(message(page, 'Not here').getByText('Not sent')).toBeVisible()
    await expect(page.getByText('Another chat on this device has the same number, so nothing can be written in this one')).toBeVisible()
    expect(there.read().at(-1)!.text).toBe('Still here')
    expect(bad).toEqual([])
  } finally {
    there.close()
  }
})

test('an Encrypted chat started by address', async ({ page, baseURL }, info) => {
  const cy = unique(info, 'tec')
  await makeUser(baseURL!, cy, { displayName: 'Cy Okafor' })
  const there = await encryptedServer(baseURL!)
  try {
    const bad = watchPolicy(page)
    await signIn(page, cy, password)
    await signedIn(page)
    await page.goto('/talk')
    await page.getByRole('button', { name: 'New', exact: true }).first().click()
    await page.getByRole('menuitem', { name: 'New chat' }).click()
    const dialog = page.getByRole('dialog', { name: 'New chat' })
    await dialog.getByLabel('Find people').fill(there.ana)
    await dialog.getByRole('option').getByRole('button').click()
    await expect(dialog.getByRole('tab', { name: 'Standard' })).toHaveAttribute('aria-selected', 'true')
    await dialog.getByRole('tab', { name: 'Encrypted' }).click()
    await shot(page, info, 'enc4-new')
    await dialog.getByRole('button', { name: 'Start' }).click()

    // Nothing is written before she accepts.
    await expect(room(page).locator('.talk-room-sub')).toHaveText(`Not accepted yet · ${there.ana}`)
    await expect(room(page).getByRole('textbox', { name: 'Message' })).toHaveCount(0)
    await shot(page, info, 'enc5-asked')
    const at = Number(/\/talk\/r\/(\d+)/.exec(page.url())![1])
    const me = await api(baseURL!, cy, password)
    const peer = ((await me.call('GET', `/talk/rooms/${at}`)).members as Array<{ user: number; username: string }>).find((m) => m.username.startsWith('@'))!
    await me.dispose()
    await there.joins(cy, at, peer.user)
    await expect(room(page).locator('.talk-room-sub')).toHaveText(there.ana)
    await write(page, info, 'Hello Ana, this is Cy')
    await sent(page, 'Hello Ana')
    await expect.poll(() => there.read().map((p) => p.text)).toEqual(['Hello Ana, this is Cy'])
    await there.written('Hello Cy')
    await expect(message(page, 'Hello Cy')).toBeVisible()
    await shot(page, info, 'enc6-chat')
    expect(bad).toEqual([])
  } finally {
    there.close()
  }
})
