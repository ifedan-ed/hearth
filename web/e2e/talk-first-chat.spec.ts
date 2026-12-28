// A chat pressed while Talk still opens (the device's keys, the list): its
// messages are fetched meanwhile, not after, and one that comes in between
// is there too.
import { expect, test } from '@playwright/test'
import { person } from './talkpair'
import { api, makeUser, password, unique } from './helpers'

// plain is a Standard room's message (docs/talk-format.md), in base64.
function plain(room: number, sender: number, text: string, n: number): string {
  const head = Buffer.alloc(54)
  head.write('HRTC', 0, 'latin1')
  head[4] = 1
  head[5] = 1
  head.writeBigInt64BE(BigInt(room), 6)
  head.writeBigInt64BE(BigInt(sender), 18)
  head.writeUInt32BE(n + 1, 38)
  head.writeUInt32BE(room, 42)
  return Buffer.concat([head, Buffer.from(JSON.stringify({ v: 1, text }))]).toString('base64')
}

test('a chat pressed while Talk opens is fetched meanwhile and misses nothing', async ({ browser, baseURL }, info) => {
  const a = unique(info, 'fa')
  const b = unique(info, 'fb')
  const ua = await makeUser(baseURL!, a, { displayName: `Ada ${a}` })
  const ub = await makeUser(baseURL!, b, { displayName: `Ben ${b}` })
  const by = await api(baseURL!, b, password)
  const room = (await by.call('POST', '/talk/rooms', { kind: 'group', name: 'Early birds', description: '', members: [ua.id], standard: true })).id as number
  const say = (text: string, n: number) => by.call('POST', `/talk/rooms/${room}/messages`, { body: plain(room, ub.id, text, n) })
  await say('Said before', 1)

  const { ctx, page } = await person(browser, info, a)
  // The number of keys this browser thinks it holds is wrong, so Talk asks
  // for the list a second time before it is open: that answer is held.
  await page.addInitScript((k) => localStorage.setItem(k, '99999'), `hearth-talk-keys-to:${ua.id}`)
  let release = () => {}
  const held = new Promise<void>((done) => { release = done })
  let waiting = false
  await page.route((u) => u.pathname === '/api/v1/talk/rooms' && u.searchParams.get('keysAfter') !== '99999', async (route) => {
    waiting = true
    await held
    await route.continue()
  })
  await page.goto('/talk')
  const row = page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: 'Early birds' }).getByRole('link')
  await expect(row).toBeVisible()
  await expect.poll(() => waiting).toBe(true)
  const asked = page.waitForResponse((r) => r.url().includes(`/talk/rooms/${room}/messages`))
  await row.click()
  await asked
  // Talk is still opening: what the stream says now is taken by nobody.
  await say('Said meanwhile', 2)
  await page.waitForTimeout(1000)
  release()
  const messages = page.locator('.talk-messages')
  await expect(messages).toContainText('Said before')
  await expect(messages).toContainText('Said meanwhile')
  await expect(messages.locator('.talk-msg')).toHaveCount(2)
  await by.dispose()
  await ctx.close()
})

test('a chat pressed while Talk opens whose messages fail then is asked for again', async ({ browser, baseURL }, info) => {
  const a = unique(info, 'ga')
  const b = unique(info, 'gb')
  const ua = await makeUser(baseURL!, a, { displayName: `Ada ${a}` })
  const ub = await makeUser(baseURL!, b, { displayName: `Ben ${b}` })
  const by = await api(baseURL!, b, password)
  const room = (await by.call('POST', '/talk/rooms', { kind: 'group', name: 'Second try', description: '', members: [ua.id], standard: true })).id as number
  const say = (text: string, n: number) => by.call('POST', `/talk/rooms/${room}/messages`, { body: plain(room, ub.id, text, n) })
  await say('Said before', 1)

  const { ctx, page } = await person(browser, info, a)
  // The number of keys this browser thinks it holds is wrong, so Talk asks
  // for the list a second time before it is open: that answer is held.
  await page.addInitScript((k) => localStorage.setItem(k, '99999'), `hearth-talk-keys-to:${ua.id}`)
  let release = () => {}
  const held = new Promise<void>((done) => { release = done })
  let waiting = false
  await page.route((u) => u.pathname === '/api/v1/talk/rooms' && u.searchParams.get('keysAfter') !== '99999', async (route) => {
    waiting = true
    await held
    await route.continue()
  })
  let failed = 0
  await page.route((u) => u.pathname === `/api/v1/talk/rooms/${room}/messages`, (route) => (failed++ ? route.continue() : route.abort()))
  await page.goto('/talk')
  const row = page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: 'Second try' }).getByRole('link')
  await expect(row).toBeVisible()
  await expect.poll(() => waiting).toBe(true)
  await row.click()
  await expect.poll(() => failed).toBe(1)
  await page.waitForTimeout(500)
  release()
  const messages = page.locator('.talk-messages')
  await expect(messages).toContainText('Said before')
  await expect(messages.locator('.talk-msg')).toHaveCount(1)
  await by.dispose()
  await ctx.close()
})
