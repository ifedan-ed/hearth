// The card of a link written in Talk on the web (screens/talk/previews.tsx,
// internal/talk preview.go): shown over the field in a Standard chat, sent
// with the message, drawn for the other person without a request to the
// site; closed, it does not go; a message sent before it came goes without
// it; in an Encrypted chat Hearth is never asked; the switch in Settings.
// The site is a server of the test's own: the message names an https
// address, which the request to Hearth is given that server's for.
import { readFileSync } from 'node:fs'
import http from 'node:http'
import type { AddressInfo } from 'node:net'
import { expect, test, type Browser, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, shot, unique, watchPolicy } from './helpers'
import { audit } from './phone-audit'
import { openTalk, person, say } from './talkpair'

const picture = readFileSync(new URL('./fixtures/sunset.png', import.meta.url))
const HIKE = 'https://hills.example/hike'

async function site() {
  const asked: string[] = []
  const s = http.createServer((q, r) => {
    asked.push(q.url!)
    if (q.url === '/hike.png') return r.writeHead(200, { 'Content-Type': 'image/png' }).end(picture)
    r.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' })
    r.end('<head><title>x</title><meta property="og:title" content="Kinder Scout"><meta property="og:description" content="The Peak District’s highest point"><meta property="og:site_name" content="Hills"><meta property="og:image" content="/hike.png"></head>')
  })
  await new Promise<void>((r) => s.listen(0, '127.0.0.1', r))
  return { asked, base: `http://127.0.0.1:${(s.address() as AddressInfo).port}`, close: () => { s.closeAllConnections(); s.close() } }
}

// chat opens a chat of a kind between two new people.
async function chat(browser: Browser, info: TestInfo, baseURL: string, kind: 'Encrypted' | 'Standard') {
  const a = unique(info, 'tva'), b = unique(info, 'tvb')
  await makeUser(baseURL, a, { displayName: `Ada ${a}` })
  await makeUser(baseURL, b, { displayName: `Ben ${b}` })
  const ada = await person(browser, info, a), ben = await person(browser, info, b)
  await openTalk(ben.page)
  await openTalk(ada.page)
  await ada.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await ada.page.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = ada.page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Find people').fill(b)
  await dlg.getByRole('option').filter({ hasText: b }).getByRole('button').click()
  await dlg.getByRole('tab', { name: kind }).click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(ada.page.getByRole('heading', { name: `Ben ${b}`, level: 1 })).toBeVisible()
  await say(ada.page, info, 'Hi')
  await ben.page.getByRole('listitem').filter({ hasText: a }).click()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'Hi' })).toBeVisible()
  return { ada: ada.page, ben: ben.page, close: () => Promise.all([ada.ctx.close(), ben.ctx.close()]) }
}

// asks counts the page's requests for a card, each sent on with the test
// site's address, after hold.
async function asks(page: Page, base: string) {
  const out = { urls: [] as string[], hold: Promise.resolve() as Promise<void> }
  await page.route(/\/talk\/rooms\/\d+\/link-preview$/, async (r) => {
    const { url } = r.request().postDataJSON() as { url: string }
    out.urls.push(url)
    await out.hold
    await r.continue({ postData: JSON.stringify({ url: base + new URL(url).pathname }) }).catch(() => {})
  })
  return out
}

const field = (p: Page) => p.locator('.talk-room').getByRole('textbox', { name: 'Message' }).first()
const card = (p: Page) => p.getByRole('group', { name: 'Link preview' })

test('talk previews: a card over the field goes with the message (Standard)', async ({ browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const web = await site()
  const { ada, ben, close } = await chat(browser, info, baseURL!, 'Standard')
  const bad = watchPolicy(ben)
  const elsewhere: string[] = []
  ben.on('request', (r) => { if (/^https?:/.test(r.url()) && new URL(r.url()).origin !== new URL(baseURL!).origin) elsewhere.push(r.url()) })
  const asked = await asks(ada, web.base)

  await field(ada).click()
  await field(ada).pressSequentially(`Shall we go? ${HIKE}`)
  await expect(card(ada)).toContainText('Kinder Scout')
  await expect(card(ada)).toContainText('Hills')
  await expect.poll(() => card(ada).locator('img').evaluate((i: HTMLImageElement) => i.naturalWidth)).toBeGreaterThan(0)
  await expect(field(ada)).toBeFocused()
  await shot(ada, info, '130-talk-preview-card')
  if (info.project.name === 'phone' || info.project.name === 'iphone') expect(await audit(ada, info, '130-talk-preview-card')).toEqual([])
  expect(asked.urls).toEqual([HIKE])
  // More words change nothing: the page is read once.
  await field(ada).pressSequentially(' on Sunday')
  await ada.waitForTimeout(1000)
  expect(asked.urls).toHaveLength(1)
  const send = () => isPhone(info) ? ada.locator('.talk-room').getByRole('button', { name: 'Send', exact: true }).first().click() : field(ada).press('Enter')
  await send()
  await expect(card(ada)).toHaveCount(0)
  for (const p of [ada, ben]) {
    const got = p.locator('.talk-msg .talk-linkcard')
    await expect(got).toContainText('Kinder Scout', { timeout: 20_000 })
    await expect(got).toHaveAttribute('href', HIKE)
    await expect.poll(() => got.locator('img').evaluate((i: HTMLImageElement) => i.naturalWidth), { timeout: 20_000 }).toBeGreaterThan(0)
    expect(await got.locator('img').getAttribute('src')).toMatch(/^blob:/)
  }
  await shot(ben, info, '131-talk-preview-sent')

  // Closed: the words go alone, and it does not come back.
  await field(ada).pressSequentially(`Again ${HIKE}`)
  await card(ada).getByRole('button', { name: 'Close link preview' }).click()
  await expect(card(ada)).toHaveCount(0)
  await field(ada).pressSequentially(' then')
  await ada.waitForTimeout(1000)
  await expect(card(ada)).toHaveCount(0)
  await send()
  const again = ben.locator('.talk-msg').filter({ hasText: 'Again' })
  await expect(again).toBeVisible()
  await expect(again.locator('.talk-linkcard')).toHaveCount(0)

  // Sent before the page answered: at once, and without a card.
  let go = () => {}
  asked.hold = new Promise((r) => { go = r })
  const n = asked.urls.length
  await field(ada).pressSequentially(`Quick ${HIKE}`)
  await expect.poll(() => asked.urls.length).toBe(n + 1)
  await send()
  const quick = ben.locator('.talk-msg').filter({ hasText: 'Quick' })
  await expect(quick).toBeVisible()
  go()
  await ada.waitForTimeout(1500)
  await expect(card(ada)).toHaveCount(0)
  await expect(quick.locator('.talk-linkcard')).toHaveCount(0)

  // Off in Settings: nothing is asked.
  await ada.goto('/settings/talk')
  await ada.getByRole('switch', { name: 'Link previews' }).click()
  await shot(ada, info, '132-talk-preview-setting')
  await ada.goBack()
  await field(ada).click()
  const off = asked.urls.length
  await field(ada).pressSequentially(HIKE)
  await ada.waitForTimeout(1500)
  expect(asked.urls).toHaveLength(off)

  expect(elsewhere).toEqual([])
  expect(bad).toEqual([])
  web.close()
  await close()
})

test('talk previews: in an Encrypted chat Hearth is never told the link', async ({ browser, baseURL }, info) => {
  test.setTimeout(120_000)
  const web = await site()
  const { ada, ben, close } = await chat(browser, info, baseURL!, 'Encrypted')
  const told: string[] = []
  ada.on('request', (r) => { if ((r.url() + (r.postData() ?? '')).includes('hills.example')) told.push(r.url()) })
  const asked = await asks(ada, web.base)
  await field(ada).click()
  await field(ada).pressSequentially(`Secret walk ${HIKE}`)
  await ada.waitForTimeout(1500)
  await expect(card(ada)).toHaveCount(0)
  if (isPhone(info)) await ada.locator('.talk-room').getByRole('button', { name: 'Send', exact: true }).first().click()
  else await field(ada).press('Enter')
  await expect(ben.locator('.talk-msg').filter({ hasText: 'Secret walk' })).toBeVisible()
  await expect(ben.locator('.talk-linkcard')).toHaveCount(0)
  expect([...asked.urls, ...told, ...web.asked]).toEqual([])
  web.close()
  await close()
})
