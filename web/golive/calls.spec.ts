// A call's quality on a running Hearth (the go-live check's way: two
// temporary accounts, run from the test machine, never from the server;
// scripts/golive-dell.sh). Written after Maintainer's call of 2026-12-13
// ("Reconnecting" kept showing, the pictures poor, the other side told he
// could come back after he left). Each test is a direct call between the
// two accounts with the browsers' stand-in camera and microphone; both
// pages are sampled every second for what the person sees and what
// really arrives:
//   - the status line: every time it turns to Reconnecting is counted,
//     and its seconds;
//   - the other's sound and picture: subscribed, bytes and bitrate, the
//     picture's size and frames a second, lost packets;
//   - how the media travels (the selected candidate pair: host, srflx or
//     relay; UDP or TCP).
// Then one hangs up and the other must say "Call ended", never "Waiting
// for ... to come back".
//
// The tests: two Chromium pages for CALLQ_SECONDS (default 300); one
// Chromium and one Firefox page; and one through TURN alone (the second
// page's connections forced to relay candidates, as a network that lets
// nothing but port 443 through), each for CALLQ_SHORT seconds (default
// 90). The figures are printed as one JSON line per page ("callq ...")
// and the test fails on any Reconnecting, a direction without sound or
// picture, or the wrong ending.
//
// Run: scripts/golive-dell.sh https://HOST accounts.env calls.spec.ts --project desktop
// (the accounts' display names start with "Callq": "Callq Ada", "Callq Ben").
import { chromium, expect, firefox, test, type Browser, type BrowserContext, type Page } from '@playwright/test'
import { signIn, signedIn } from '../e2e/helpers'
import { sample, summary, type Sum } from './callq'

const A = process.env.GOLIVE_A!
const B = process.env.GOLIVE_B!
const PW = process.env.GOLIVE_PASSWORD!
const LONG = Number(process.env.CALLQ_SECONDS || 300)
const SHORT = Number(process.env.CALLQ_SHORT || 90)
const nameA = /Callq Ada/
const nameB = /Callq Ben/

const chromeArgs = ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream', '--autoplay-policy=no-user-gesture-required']
const firefoxPrefs = { 'media.navigator.streams.fake': true, 'media.navigator.permission.disabled': true, 'media.autoplay.default': 0 }

test.skip(({ browserName }) => browserName !== 'chromium', 'the calls run in browsers of their own; the desktop project only')

// relayOnly makes every RTCPeerConnection of the page take relay
// candidates alone (TURN), whatever the page asks.
const relayOnly = () => {
  const P = window.RTCPeerConnection
  const force = (c?: RTCConfiguration) => ({ ...(c ?? {}), iceTransportPolicy: 'relay' as RTCIceTransportPolicy })
  const Forced = function (this: unknown, c?: RTCConfiguration) {
    return new P(force(c))
  } as unknown as typeof RTCPeerConnection
  Forced.prototype = P.prototype
  Object.setPrototypeOf(Forced, P)
  const set = P.prototype.setConfiguration
  P.prototype.setConfiguration = function (c?: RTCConfiguration) {
    return set.call(this, force(c))
  }
  window.RTCPeerConnection = Forced
}

type Who = { ctx: BrowserContext; page: Page; label: string }

async function person(browser: Browser, login: string, label: string, relay = false): Promise<Who> {
  const ctx = await browser.newContext({ baseURL: process.env.E2E_BASE_URL, viewport: { width: 1280, height: 800 }, permissions: browser.browserType().name() === 'chromium' ? ['camera', 'microphone'] : [] })
  if (relay) await ctx.addInitScript(relayOnly)
  const page = await ctx.newPage()
  page.on('pageerror', (e) => console.log(`[${label}] pageerror: ${e.message}`))
  await signIn(page, login, PW)
  await signedIn(page)
  return { ctx, page, label }
}

async function openChat(page: Page, login: string, name: RegExp) {
  await page.goto('/talk')
  await expect(page.getByRole('list', { name: 'Chats' }).or(page.getByText('No chats yet'))).toBeVisible({ timeout: 30_000 })
  const row = page.getByRole('listitem').filter({ hasText: name })
  if (await row.count()) {
    await row.first().click()
  } else {
    await page.getByRole('button', { name: 'New', exact: true }).first().click()
    await page.getByRole('menuitem', { name: 'New chat' }).click()
    const dlg = page.getByRole('dialog', { name: 'New chat' })
    await dlg.getByLabel('Find people').fill(login)
    await dlg.getByRole('option').filter({ hasText: name }).getByRole('button').click()
    await dlg.getByRole('button', { name: 'Start' }).click()
  }
  await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible({ timeout: 30_000 })
}

// callFor rings from a, answers on b, keeps the call for `seconds`, then a
// hangs up; it gives both pages' figures and what b said at the end.
async function callFor(a: Who, b: Who, seconds: number) {
  await b.page.goto('/talk')
  await openChat(a.page, B, nameB)
  await a.page.getByRole('button', { name: 'Video call', exact: true }).click()
  const ring = b.page.getByRole('alertdialog', { name: /^(Video call|Call) from Callq Ada/ })
  await expect(ring).toBeVisible({ timeout: 30_000 })
  await ring.getByRole('button', { name: 'Answer' }).click()
  const callA = a.page.getByRole('dialog', { name: /^Call: Callq Ben/ })
  const callB = b.page.getByRole('dialog', { name: /^Call: Callq Ada/ })
  await expect(callA.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 30_000 })
  await expect(callB.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 30_000 })
  // A video call starts with both cameras on (never pressed here: a press
  // while the camera was still starting turned it off, and the other side
  // then had no picture to measure).
  for (const c of [callA, callB]) await expect(c.getByRole('button', { name: 'Turn camera off' })).toBeVisible({ timeout: 30_000 })
  await sample(a.page)
  await sample(b.page)
  // The first seconds are the connection settling (the picture's layers
  // ramp up): counted from five seconds in.
  await a.page.waitForTimeout(5000)
  const from = Date.now()
  await a.page.waitForTimeout(seconds * 1000)
  const sa = await summary(a.page, a.label, from)
  const sb = await summary(b.page, b.label, from)
  // a hangs up: b must say the call ended, and never that a may come back.
  const said: string[] = []
  const watch = b.page.evaluate(() => new Promise<string[]>((done) => {
    const seen: string[] = []
    const t = setInterval(() => {
      const s = document.querySelector('.call-status')?.textContent ?? ''
      if (s && seen[seen.length - 1] !== s) seen.push(s)
      if (!document.querySelector('.call-full')) {
        clearInterval(t)
        done(seen)
      }
    }, 50)
    setTimeout(() => done(seen), 20_000)
  }))
  await callA.getByRole('button', { name: 'Leave' }).click()
  said.push(...(await watch))
  await expect(callB).toHaveCount(0, { timeout: 20_000 })
  return { sa, sb, said }
}

function report(name: string, r: { sa: Sum; sb: Sum; said: string[] }) {
  for (const s of [r.sa, r.sb]) console.log(`callq ${name} ${JSON.stringify(s)}`)
  console.log(`callq ${name} ending ${JSON.stringify(r.said)}`)
}

function check(r: { sa: Sum; sb: Sum; said: string[] }) {
  for (const s of [r.sa, r.sb]) {
    expect.soft(s.reconnectingTimes, `${s.who}: Reconnecting shown`).toBe(0)
    expect.soft(s.audioOk, `${s.who}: the other's sound all along`).toBe(true)
    expect.soft(s.videoOk, `${s.who}: the other's picture all along`).toBe(true)
  }
  expect.soft(r.said.some((x) => /come back/.test(x)), `ending said: ${r.said.join(' | ')}`).toBe(false)
  expect.soft(r.said, 'the other side says the call ended').toContain('Call ended')
}

let chrome: Browser
let fox: Browser
test.beforeAll(async () => {
  chrome = await chromium.launch({ args: chromeArgs })
})
test.afterAll(async () => {
  await chrome?.close()
  await fox?.close()
})

test('two Chromium pages', async () => {
  test.setTimeout((LONG + 180) * 1000)
  const a = await person(chrome, A, 'chromium-a')
  const b = await person(chrome, B, 'chromium-b')
  const r = await callFor(a, b, LONG)
  report('chromium-chromium', r)
  check(r)
  await a.ctx.close()
  await b.ctx.close()
})

test('Chromium and Firefox', async () => {
  test.setTimeout((SHORT + 180) * 1000)
  fox = await firefox.launch({ firefoxUserPrefs: firefoxPrefs })
  const a = await person(chrome, A, 'chromium-a')
  const b = await person(fox, B, 'firefox-b')
  const r = await callFor(a, b, SHORT)
  report('chromium-firefox', r)
  check(r)
  await a.ctx.close()
  await b.ctx.close()
})

test('through TURN alone', async () => {
  test.setTimeout((SHORT + 180) * 1000)
  const a = await person(chrome, A, 'chromium-a')
  const b = await person(chrome, B, 'chromium-b-relay', true)
  const r = await callFor(a, b, SHORT)
  report('relay', r)
  check(r)
  expect(r.sb.paths.every((p) => p.startsWith('relay')), `b's path: ${r.sb.paths}`).toBe(true)
  await a.ctx.close()
  await b.ctx.close()
})

// Three in an Encrypted group's video call (GOLIVE_D the third): the
// first starts it, the others answer its ring; everyone hears and sees
// the other two; the first shares their screen for a while and both
// others get it; then the first ends the call for everyone and both say
// Call ended. Runs only with GOLIVE_D.
test('three in a group, a shared screen, ended for everyone', async () => {
  test.skip(!process.env.GOLIVE_D, 'needs a third account (GOLIVE_D)')
  test.setTimeout((SHORT + 300) * 1000)
  const chromeShare = await chromium.launch({ args: [...chromeArgs, '--auto-select-desktop-capture-source=Entire screen'] })
  const a = await person(chromeShare, A, 'chromium-a')
  const b = await person(chrome, B, 'chromium-b')
  const c = await person(chrome, process.env.GOLIVE_D!, 'chromium-d')
  const group = `Callq web three ${Date.now().toString(36)}`
  // The group, Encrypted, made by a.
  await a.page.goto('/talk')
  await a.page.getByRole('button', { name: 'New', exact: true }).first().click()
  await a.page.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = a.page.getByRole('dialog', { name: 'New chat' })
  for (const [login, name] of [[B, nameB], [process.env.GOLIVE_D!, /Callq Dee/]] as const) {
    await dlg.getByLabel('Find people').fill(login)
    await dlg.getByRole('option').filter({ hasText: name }).getByRole('button').click()
  }
  await dlg.getByLabel('Group name').fill(group)
  await dlg.getByRole('tab', { name: 'Encrypted' }).click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(a.page.getByRole('heading', { name: group, level: 1 })).toBeVisible({ timeout: 30_000 })
  for (const x of [b, c]) await x.page.goto('/talk')
  const started = Date.now()
  await a.page.getByRole('button', { name: 'Video call', exact: true }).first().click()
  await a.page.waitForTimeout(4000)
  await a.page.screenshot({ path: 'screenshots/desktop/golive-group-started.png' })
  for (const x of [b, c]) {
    const ring = x.page.getByRole('alertdialog', { name: /^(Video call|Call) from / })
    await expect(ring).toBeVisible({ timeout: 30_000 })
    await ring.getByRole('button', { name: 'Answer' }).click()
  }
  const calls = [a, b, c].map((x) => x.page.locator('.call-full'))
  for (const call of calls) await expect(call.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 30_000 })
  const joinedMs = Date.now() - started
  for (const x of [a, b, c]) await sample(x.page)
  await a.page.waitForTimeout(5000)
  const from = Date.now()
  await a.page.waitForTimeout(SHORT * 500)
  // a shares the screen: both others subscribe to it.
  await calls[0].getByRole('button', { name: 'Share screen' }).click()
  await expect(calls[0].getByRole('button', { name: 'Stop sharing' })).toBeVisible({ timeout: 15_000 })
  const screenSeen = async (x: Who) => x.page.evaluate(() => {
    const room = (window as unknown as { hearthCall?: any }).hearthCall
    for (const p of room?.remoteParticipants.values() ?? []) {
      for (const pub of p.trackPublications.values()) if (pub.source === 'screen_share' && pub.isSubscribed) return true
    }
    return false
  })
  await expect.poll(() => screenSeen(b), { timeout: 20_000 }).toBe(true)
  await expect.poll(() => screenSeen(c), { timeout: 20_000 }).toBe(true)
  await a.page.waitForTimeout(SHORT * 500)
  await calls[0].getByRole('button', { name: 'Stop sharing' }).click()
  const sums = await Promise.all([a, b, c].map((x) => summary(x.page, x.label, from)))
  // a ends it for everyone: both others say Call ended.
  const ending = [b, c].map((x) => x.page.evaluate(() => new Promise<string[]>((done) => {
    const seen: string[] = []
    const t = setInterval(() => {
      const s = document.querySelector('.call-status')?.textContent ?? ''
      if (s && seen[seen.length - 1] !== s) seen.push(s)
      if (!document.querySelector('.call-full')) {
        clearInterval(t)
        done(seen)
      }
    }, 50)
    setTimeout(() => done(seen), 30_000)
  })))
  const endAt = Date.now()
  await calls[0].getByRole('button', { name: 'End for everyone' }).click()
  const said = await Promise.all(ending)
  console.log(`callq group-three ${JSON.stringify({ joinedMs, endMs: Date.now() - endAt, said, sums })}`)
  for (const s of sums) {
    expect.soft(s.reconnectingTimes, `${s.who}: Reconnecting shown`).toBe(0)
    expect.soft(s.audioOk, `${s.who}: the others' sound all along`).toBe(true)
    expect.soft(s.videoOk, `${s.who}: the others' pictures all along`).toBe(true)
  }
  for (const s of said) expect.soft(s, 'the call ended for everyone').toContain('Call ended')
  for (const x of [a, b, c]) await x.ctx.close()
  await chromeShare.close()
})

// Messages both ways in the Encrypted direct chat between two pages: a
// text, a reply with its quote, a GIF, a voice note, and the read ticks;
// each arrival timed.
test('messages both ways', async () => {
  test.setTimeout(300_000)
  const a = await person(chrome, A, 'chromium-a')
  const b = await person(chrome, B, 'chromium-b')
  await openChat(a.page, B, nameB)
  await openChat(b.page, A, nameA)
  const log = (p: Page) => p.getByRole('log', { name: 'Messages' })
  const msg = (p: Page, text: string) => log(p).locator('.talk-msg').filter({ hasText: text }).last()
  const arrival: Record<string, number> = {}
  const send = async (p: Page, text: string) => {
    const box = p.getByRole('textbox', { name: 'Message' })
    await box.fill(text)
    await box.press('Enter')
  }
  const tag = Date.now().toString(36)
  let t = Date.now()
  await send(a.page, `w1 hello ${tag}`)
  await expect(msg(b.page, `w1 hello ${tag}`)).toBeVisible({ timeout: 30_000 })
  arrival.text = Date.now() - t
  // b replies to it: the quote shows on a's side.
  await msg(b.page, `w1 hello ${tag}`).hover()
  await msg(b.page, `w1 hello ${tag}`).getByRole('button', { name: 'Reply', exact: true }).click()
  t = Date.now()
  await send(b.page, `w2 reply ${tag}`)
  await expect(msg(a.page, `w2 reply ${tag}`).locator('.talk-quote-text')).toContainText('w1 hello', { timeout: 30_000 })
  arrival.reply = Date.now() - t
  // a's first message is read on a's side once b saw it.
  // (a's own bubble: b's reply quotes the same words.)
  await expect(log(a.page).locator('.talk-msg.mine').filter({ hasText: `w1 hello ${tag}` }).first().getByLabel('Read', { exact: true }))
    .toBeVisible({ timeout: 30_000 })
  // A GIF from a, where this Hearth has GIPHY's key (its picker has a GIFs
  // tab); without it the step is reported as not run.
  const picker = a.page.getByRole('dialog', { name: 'GIFs and stickers' })
  await a.page.getByRole('button', { name: 'GIFs and stickers' }).click()
  await expect(picker).toBeVisible()
  if (await picker.getByRole('tab', { name: 'GIFs' }).count()) {
    const pics = await log(b.page).locator('.talk-msg img').count()
    const gif = picker.getByRole('list', { name: 'GIFs' }).getByRole('listitem').first()
    await expect(gif).toBeVisible({ timeout: 30_000 })
    t = Date.now()
    await gif.click()
    await expect.poll(() => log(b.page).locator('.talk-msg img').count(), { timeout: 30_000 }).toBeGreaterThan(pics)
    arrival.gif = Date.now() - t
  } else {
    console.log('callq web-messages: no GIFs tab (no GIPHY key on this Hearth): GIF not sent')
    await a.page.keyboard.press('Escape')
  }
  // A voice note from b.
  const voices = await log(a.page).locator('.talk-voice').count()
  await b.page.getByRole('button', { name: 'Record voice message' }).click()
  await b.page.waitForTimeout(3000)
  t = Date.now()
  await b.page.getByRole('button', { name: 'Send voice message' }).click()
  await expect.poll(() => log(a.page).locator('.talk-voice').count(), { timeout: 30_000 }).toBeGreaterThan(voices)
  arrival.voice = Date.now() - t
  console.log(`callq web-messages ${JSON.stringify(arrival)}`)
  await a.ctx.close()
  await b.ctx.close()
})
